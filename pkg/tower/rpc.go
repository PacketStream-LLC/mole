package tower

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/PacketStream-LLC/mole/internal/id"
	"github.com/PacketStream-LLC/mole/internal/model"
	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/transport"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/ownership"
	"github.com/fasthttp/websocket"
	"github.com/gofiber/fiber/v3"
)

// handleRPC returns a fiber handler that upgrades the request to a websocket
// and runs the per-agent RPC loop for the given role.
func (s *Server) handleRPC(role string) fiber.Handler {
	return func(c fiber.Ctx) error {
		// Copy values backed by Fiber's pooled request buffer before the upgrade closure
		// outlives the handler.
		agentID := strings.Clone(c.Params("id"))
		ticketSecret := strings.Clone(c.Query("ticket"))

		var identity rpcIdentity
		if ticketSecret != "" {
			var accepted bool
			identity, accepted = s.rpcTickets.consume(ticketSecret, role, agentID)
			if !accepted {
				return fiber.ErrUnauthorized
			}
		} else {
			principal, err := s.resolvePrincipal(c)
			if err != nil {
				if errors.Is(err, auth.ErrForbidden) {
					return fiber.ErrForbidden
				}
				return fiber.ErrUnauthorized
			}
			// A server connection is ADMIN only. Whoever holds a server's RPC session
			// is that server: exporters of every owner attach to it and serve their
			// tunnels through it, so letting a non-admin in -- even one whose scope
			// owns the server -- would let it impersonate the relay.
			if role == "server" && !principal.Admin {
				return fiber.ErrForbidden
			}
			// Authorize: the agent id must be owned by the caller. Admin principals
			// have global reach and are exempt. Fail closed on store errors.
			if !principal.Admin {
				owned, err := s.agentOwnedBy(c.Context(), role, agentID, principal.OwnerID)
				if err != nil || !owned {
					return fiber.ErrForbidden
				}
			}
			identity = rpcIdentity{userID: principal.UserID, admin: principal.Admin}
		}

		if role == "server" {
			// Only an admin reaches here, and tickets are never issued to servers;
			// both are re-checked so a future ticket or bypass cannot widen this.
			if !identity.admin {
				return fiber.ErrForbidden
			}
			// The server must be registered: an admin connecting under an id the tower
			// never issued would be a server nobody can see or remove.
			var count int64
			if err := s.db.WithContext(c.Context()).Model(&model.Server{}).Where("id = ?", agentID).Count(&count).Error; err != nil || count == 0 {
				return fiber.ErrNotFound
			}
		}
		if role == "client" && !s.clientLeaseActive(c.Context(), agentID, time.Now().UTC()) {
			return fiber.ErrForbidden
		}
		return fastWSUpgrader.Upgrade(c.RequestCtx(), func(ws *websocket.Conn) {
			s.serveRPC(role, agentID, identity, transport.NewRPCConn(ws))
		})
	}
}

// agentOwnedBy verifies the client/server id exists and is owned by ownerID.
func (s *Server) agentOwnedBy(ctx context.Context, role, id, ownerID string) (bool, error) {
	var kind ownership.Kind
	switch role {
	case "client":
		kind = ownership.KindClient
	case "server":
		kind = ownership.KindServer
	default:
		return false, fmt.Errorf("tower: unknown agent role %q", role)
	}
	return s.own.IsOwnedBy(ctx, ownerID, kind, id)
}

// clientLeaseActive reports whether a client identity may use RPC now. Ordinary
// clients have no deadline; zero-duration ephemeral clients deliberately have none.
func (s *Server) clientLeaseActive(ctx context.Context, clientID string, now time.Time) bool {
	var client model.Client
	if err := s.db.WithContext(ctx).Select("id", "ephemeral", "expires_at").
		Where("id = ?", clientID).First(&client).Error; err != nil {
		return false
	}
	return !client.Ephemeral || client.ExpiresAt == nil || client.ExpiresAt.After(now)
}

// serveRPC runs the read loop for a connected agent until the socket closes. The
// ctx it derives is scoped to the socket's lifetime, so a disconnect cancels any
// in-flight ownership lookups made while handling that agent's messages.
func (s *Server) serveRPC(role, id string, identity rpcIdentity, nc *transport.RPCConn) {
	conn := &rpcConn{
		id:      id,
		role:    protocol.Role(role),
		userID:  identity.userID,
		admin:   identity.admin,
		connID:  newConnID(),
		nc:      nc,
		waiters: make(map[string]chan protocol.Envelope),
	}
	// Recorded so disconnect can end this socket from another goroutine. Closing a
	// hijacked connection does not, on its own; see rpcConn.disconnect.
	if d, ok := nc.ReadDeadliner(); ok {
		conn.deadline = d
	}
	defer nc.Close()
	defer conn.release()
	defer conn.exited()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	workers := newRPCWorkers()
	if conn.role == protocol.RoleServer {
		conn.setMaintenance(s.serverInMaintenance(ctx, id))
		s.touchServers(context.Background(), id)
	}

	for {
		data, err := nc.ReadMessage()
		if err != nil {
			s.hub.remove(conn)
			if s.cluster != nil {
				s.cluster.withdraw(conn)
			}
			if conn.role == protocol.RoleServer {
				// The grace for a server that does not come back counts from here.
				s.touchServers(context.Background(), id)
			}
			return
		}
		var env protocol.Envelope
		if err := json.Unmarshal(data, &env); err != nil {
			continue
		}
		s.dispatch(ctx, conn, env, workers)
	}
}

const maxConcurrentRPCPerConn = 32

type rpcWorkers chan struct{}

func newRPCWorkers() rpcWorkers { return make(rpcWorkers, maxConcurrentRPCPerConn) }

func (w rpcWorkers) tryGo(work func()) bool {
	select {
	case w <- struct{}{}:
		go func() {
			defer func() { <-w }()
			work()
		}()
		return true
	default:
		return false
	}
}

func (s *Server) spawnRequest(workers rpcWorkers, conn *rpcConn, env protocol.Envelope, work func()) {
	if !workers.tryGo(work) {
		s.sendError(conn, env.ID, "too many requests in flight on this connection; retry shortly")
	}
}

// dispatch routes an inbound RPC envelope.
func (s *Server) dispatch(ctx context.Context, conn *rpcConn, env protocol.Envelope, workers rpcWorkers) {
	// Replies to tower-initiated requests are delivered to waiters first.
	if conn.resolve(env) {
		return
	}
	switch env.Type {
	case protocol.MsgHello:
		var h protocol.HelloPayload
		_ = json.Unmarshal(env.Payload, &h)
		if h.ProtocolVersion < protocol.MinProtocolVersion || h.ProtocolVersion > protocol.ProtocolVersion {
			s.sendError(conn, env.ID, fmt.Sprintf(
				"unsupported protocol version %d: this tower speaks %d through %d",
				h.ProtocolVersion, protocol.MinProtocolVersion, protocol.ProtocolVersion))
			conn.disconnect()
			return
		}
		// Service discovery: record where this agent can be reached (servers
		// only -- a client has no address) and what it can dial. The tower keeps both
		// and never interprets an endpoint address.
		conn.setEndpoints(h.Endpoints)
		conn.transports = h.Transports
		conn.peerToPeer = h.PeerToPeer
		s.hub.add(conn)
		if s.cluster != nil {
			// From here on every change to what the agent advertises reaches the
			// other towers.
			conn.changed = s.cluster.announce
			s.cluster.announce(conn)
		}
		ack, _ := json.Marshal(protocol.HelloAckPayload{ProtocolVersion: protocol.ProtocolVersion})
		_ = conn.send(protocol.Envelope{Type: protocol.MsgHelloAck, ID: env.ID, Payload: ack})
	case protocol.MsgPing:
		_ = conn.send(protocol.Envelope{Type: protocol.MsgPong, ID: env.ID})
	case protocol.MsgRenew:
		s.handleRenew(ctx, conn, env)
	case protocol.MsgBrokerRequest:
		// Brokering waits for the peer's offer acknowledgement, so it must not run on
		// the read loop: a server consuming a tunnel it also exports would be waiting
		// for an ack that only this same loop could deliver, deadlocking itself until
		// the timeout. Handling it concurrently also keeps one slow peer from stalling
		// every other request on this socket.
		s.spawnRequest(workers, conn, env, func() { s.handleBrokerRequest(ctx, conn, env) })
	case protocol.MsgAnnounce:
		if s.rejectEphemeralMutation(ctx, conn, env, "ephemeral clients cannot announce endpoints") {
			return
		}
		var a protocol.AnnouncePayload
		if err := json.Unmarshal(env.Payload, &a); err != nil {
			return
		}
		conn.setEndpoints(a.Endpoints)
		if conn.role == protocol.RoleServer {
			conn.setPeerURL(a.PeerURL)
			conn.setIngress(a.AllowIngress == nil || *a.AllowIngress)
		}
	case protocol.MsgAttachRequest:
		if s.rejectEphemeralMutation(ctx, conn, env, "ephemeral clients cannot attach to servers") {
			return
		}
		// Authorizing an attach means waiting for the server to acknowledge, so it must
		// not run on the read loop -- same reasoning as MsgBrokerRequest.
		s.spawnRequest(workers, conn, env, func() { s.handleAttachRequest(ctx, conn, env) })
	case protocol.MsgAttach:
		if s.rejectEphemeralMutation(ctx, conn, env, "ephemeral clients cannot attach to servers") {
			return
		}
		// An exporting client reporting which server it holds an open outbound session
		// to. That pairing is the only way to reach it, since it has no address.
		var a protocol.AttachPayload
		if err := json.Unmarshal(env.Payload, &a); err != nil {
			return
		}
		s.recordAttachment(conn, a.ServerID)
	case protocol.MsgDrainRequest:
		if conn.role != protocol.RoleServer {
			s.sendError(conn, env.ID, "only a server may drain")
			return
		}
		s.handleDrainRequest(conn, env)
	case protocol.MsgTrafficReport:
		if conn.role != protocol.RoleServer {
			s.sendError(conn, env.ID, "only a server may report traffic")
			return
		}
		// Attribution reads the database, so it is kept off the read loop.
		s.spawnRequest(workers, conn, env, func() { s.handleTrafficReport(ctx, conn, env) })
	case protocol.MsgSignal:
		s.relaySignal(conn, env)
	}
}

// handleDrainRequest takes a shutting-down server out of selection and tells every
// client attached to it to move.
//
// The server is NOT cut off: its endpoints stay, so a consumer brokered to an exporter
// that has not re-attached yet still reaches it through this server, and streams
// already flowing keep flowing. Clients re-attach elsewhere before letting go of it
// (make-before-break), and the server itself decides when its remaining streams are
// done. Clearing the endpoints instead would fail every broker in the gap between the
// eviction and the re-attachment.
func (s *Server) handleDrainRequest(server *rpcConn, env protocol.Envelope) {
	server.setDraining()
	evicted := s.evictClientsAttachedTo(server.id)
	response, _ := json.Marshal(protocol.DrainResponsePayload{EvictedClients: evicted})
	_ = server.send(protocol.Envelope{Type: protocol.MsgDrainResponse, ID: env.ID, Payload: response})
}

func (s *Server) recordAttachment(client *rpcConn, serverID string) {
	client.setAttachedTo(serverID)
	// A client that attaches to a server just as it is taken out of service -- the
	// attachment raced the eviction -- is told to move straight away.
	if srv, ok := s.hub.server(serverID); ok && (srv.inMaintenance() || srv.isDraining()) {
		payload, _ := json.Marshal(protocol.ServerEvictPayload{ServerID: serverID})
		_ = client.send(protocol.Envelope{Type: protocol.MsgServerEvict, Payload: payload})
	}
}

func (s *Server) serverInMaintenance(ctx context.Context, serverID string) bool {
	var srv model.Server
	err := s.db.WithContext(ctx).Select("id", "maintenance").Where("id = ?", serverID).First(&srv).Error
	return err == nil && srv.Maintenance
}

// handleRenew extends a live ephemeral client's lease. The row predicate is the
// authorization: ordinary, missing and already-expired identities cannot be renewed.
func (s *Server) handleRenew(ctx context.Context, conn *rpcConn, env protocol.Envelope) {
	if conn.role != protocol.RoleClient {
		s.sendError(conn, env.ID, "only an ephemeral client may renew a lease")
		return
	}

	now := time.Now().UTC()
	expiresAt, lease := s.newEphemeralLease(now)
	query := s.db.WithContext(ctx).Model(&model.Client{}).
		Where("id = ? AND ephemeral = ?", conn.id, true)
	if expiresAt == nil {
		var count int64
		if err := query.Where("expires_at IS NULL").Count(&count).Error; err != nil || count != 1 {
			s.sendError(conn, env.ID, "lease is missing, expired, or not ephemeral")
			return
		}
	} else {
		result := query.Where("expires_at > ?", now).Update("expires_at", expiresAt)
		if result.Error != nil || result.RowsAffected != 1 {
			s.sendError(conn, env.ID, "lease is missing, expired, or not ephemeral")
			return
		}
	}

	payload, err := json.Marshal(protocol.RenewedPayload{Lease: lease})
	if err != nil {
		s.sendError(conn, env.ID, "failed to encode renewed lease")
		return
	}
	_ = conn.send(protocol.Envelope{Type: protocol.MsgRenewed, ID: env.ID, Payload: payload})
}

// rejectEphemeralMutation enforces consume-only behavior on exporter-side RPC
// mutations. Correlated requests receive a useful rejection; one-way messages are
// simply ignored so they cannot change tower state.
func (s *Server) rejectEphemeralMutation(ctx context.Context, conn *rpcConn, env protocol.Envelope, message string) bool {
	if conn.role != protocol.RoleClient {
		return false
	}
	var client model.Client
	if err := s.db.WithContext(ctx).Select("id", "ephemeral").
		Where("id = ?", conn.id).First(&client).Error; err != nil {
		if env.ID != "" {
			s.sendError(conn, env.ID, "client identity is unavailable")
		}
		return true
	}
	if !client.Ephemeral {
		return false
	}
	if env.ID != "" {
		s.sendError(conn, env.ID, message)
	}
	return true
}

// relaySignal forwards a transport's setup message to the agent it names.
//
// The tower only forwards here, it is not a participant: it authenticates the sender, rewrites
// From so the recipient learns who it is really talking to, and passes Data through
// without reading it. That is what lets a transport define its own handshake (WebRTC's
// SDP and ICE) without the tower knowing anything about it.
func (s *Server) relaySignal(from *rpcConn, env protocol.Envelope) {
	var sig protocol.SignalPayload
	if err := json.Unmarshal(env.Payload, &sig); err != nil {
		return
	}
	if sig.To == "" {
		s.sendError(from, env.ID, "signal is missing a destination agent")
		return
	}

	peer, ok := s.hub.agent(sig.To)
	if !ok {
		s.sendError(from, env.ID, "signal destination is not connected")
		return
	}

	// From is set by the TOWER, never trusted from the sender: it is the recipient's
	// only assurance about who is on the other end of the handshake.
	sig.From = from.id
	sig.FromRole = from.role
	sig.To = ""
	payload, err := json.Marshal(sig)
	if err != nil {
		return
	}
	_ = peer.send(protocol.Envelope{Type: protocol.MsgSignal, ID: env.ID, Payload: payload})
}

// handleBrokerRequest brokers a tunnel session for a consumer (client or server).
//
// The tower validates reach, instructs the SERVING side to expect the session, and
// returns an endpoint plus a one-time ticket to the consumer. It never hands over an
// exporting client's address, because a client has none: it does not listen. What an
// exporting client has is a session it dialed to a server and is holding open, and
// that server is what a consumer is pointed at.
//
// Reach rules: an agent reaches tunnels its owner OWNS; an ADMIN credential reaches
// all tunnels across every owner. The tower carries no bytes in either mode.
func (s *Server) handleBrokerRequest(ctx context.Context, req *rpcConn, env protocol.Envelope) {
	var body protocol.BrokerRequestPayload
	if err := json.Unmarshal(env.Payload, &body); err != nil {
		s.sendError(req, env.ID, "invalid broker request")
		return
	}

	// Resolve the tunnel and its exporting client.
	var tunnel model.Tunnel
	if err := s.db.Where("id = ?", body.TunnelID).First(&tunnel).Error; err != nil {
		s.sendError(req, env.ID, "tunnel not found")
		return
	}

	// Authorize reach based on the requesting role.
	if !s.canReachTunnel(ctx, req, tunnel.ID) {
		s.sendError(req, env.ID, "not authorized for tunnel")
		return
	}

	// A peer-to-peer tunnel is an OPTIMIZATION over the relayed path, so it is tried
	// first and falls back rather than failing. Both ends must be able to speak
	// WebRTC and the exporter must be connected to answer; when any of that does not
	// hold, the relayed path still carries the tunnel.
	//
	// ForceRelay is a consumer that already tried and watched ICE fail. The tower is
	// out of the byte path by then and cannot observe it, so it takes the consumer's
	// word and skips straight to the server.
	if tunnel.Mode == protocol.ModeDirect && !body.ForceRelay &&
		s.brokerPeerToPeer(ctx, req, env, tunnel) {
		return
	}
	// With the relayed path administratively disabled there is nothing behind the
	// direct one, so the session ends here rather than falling back.
	//
	// A relayed TUNNEL is refused outright and never promoted to peer-to-peer: that
	// mode is chosen so neither end learns the other's address, and negotiating ICE
	// between them would disclose it. See config.TowerConfig.DisableRelay.
	if s.cfg.DisableRelay {
		s.sendError(req, env.ID, relayDisabledReason(tunnel.Mode))
		return
	}
	s.brokerRelayed(ctx, req, env, tunnel)
}

// relayDisabledReason explains a refusal under the relay kill switch, in the terms of
// the mode that was asked for: a relayed tunnel has no path at all, while a direct one
// merely lost the fallback it would otherwise have taken.
func relayDisabledReason(mode protocol.TunnelMode) string {
	if mode == protocol.ModeDirect {
		return "peer-to-peer could not be negotiated and the relayed path is " +
			"administratively disabled on this tower"
	}
	return "the relayed path is administratively disabled on this tower, and a " +
		"relayed tunnel is not moved to peer-to-peer: that would disclose each end's " +
		"address to the other"
}

// handleAttachRequest authorizes an exporting client to attach to a server.
//
// The tower is the only party with an authenticated channel to both ends, so it is what
// vouches for the client's identity: it mints a one-time token, pushes the
// token->client_id pairing to the server, and returns the token to the client. The server
// then takes the attaching client's id from the TOWER's message rather than the
// client's, which is what stops anything that can reach the server's public address from
// claiming to be an exporter and collecting its consumers.
//
// This is the CLIENT attach path: it registers an exporter's held session on a server.
// Server-to-server sessions, which carry a consumer on one server to a tunnel exported
// through another, are a separate mechanism and are not authorized here.
func (s *Server) handleAttachRequest(ctx context.Context, req *rpcConn, env protocol.Envelope) {
	if req.role != protocol.RoleClient {
		s.sendError(req, env.ID, "only a client may attach to a server")
		return
	}
	var body protocol.AttachRequestPayload
	if err := json.Unmarshal(env.Payload, &body); err != nil {
		s.sendError(req, env.ID, "invalid attach request")
		return
	}
	srv, ok := s.hub.server(body.ServerID)
	if !ok || !srv.takesIngress() {
		s.sendError(req, env.ID, "server is not available")
		return
	}

	token := id.NewTicket()
	offerPayload, _ := json.Marshal(protocol.AttachOfferPayload{
		ClientID: req.id,
		Token:    token,
	})
	// Wait for the server to record the token before releasing the client, so the client
	// cannot arrive with a token the server has not stored yet -- the same ordering the
	// broker offer uses, and for the same reason.
	if err := srv.sendOfferAndWait(ctx, token, offerPayload, protocol.MsgAttachOffer); err != nil {
		s.sendError(req, env.ID, "failed to reach server")
		return
	}

	respPayload, _ := json.Marshal(protocol.AttachResponsePayload{
		ServerID: body.ServerID,
		Token:    token,
	})
	_ = req.send(protocol.Envelope{Type: protocol.MsgAttachResponse, ID: env.ID, Payload: respPayload})
}

// brokerPeerToPeer attempts the direct path: consumer and exporting client both dial
// out to the tower's signaling channel, ICE negotiates a path between them, and no
// server sits in the byte path.
//
// It reports whether the session was brokered. False means "not available right now"
// rather than "failed", and the caller falls back to relayed -- a tunnel that connects
// beats one that would have been faster.
func (s *Server) brokerPeerToPeer(ctx context.Context, req *rpcConn, env protocol.Envelope, tunnel model.Tunnel) bool {
	clientConn, ok := s.hub.client(tunnel.ClientID)
	if !ok {
		return false
	}
	// The exporter must actually be ANSWERING peer-to-peer offers, and the consumer must
	// be able to dial WebRTC. WebRTC is the only transport that reaches a peer without
	// either side listening, so it is the only peer-to-peer path there is.
	//
	// Checking the exporter's capability here rather than brokering optimistically is
	// what keeps the fallback cheap: otherwise the consumer would dial, wait out the
	// full ICE timeout against a peer that was never going to answer, and only then ask
	// for the server.
	if !clientConn.peerToPeer || !req.canDial(transport.NameWebRTC) {
		return false
	}

	sessionID := id.NewSessionID()
	ticket := id.NewTicket()

	// The exporting client's "address" is its own agent id: the consumer reaches it by
	// signaling through the tower, not by connecting to anything.
	endpoint := clientConn.p2pEndpoint()

	offer := protocol.BrokerOfferPayload{
		SessionID: sessionID,
		TunnelID:  tunnel.ID,
		Transport: endpoint.Transport,
		Mode:      protocol.ModeDirect,
		Ticket:    ticket,

		TrustOrigin: req.admin,
	}
	offerPayload, _ := json.Marshal(offer)
	// Wait for the exporting client to record the ticket before releasing the
	// consumer, so the consumer cannot arrive before the offer is answerable.
	if err := clientConn.sendOfferAndWait(ctx, sessionID, offerPayload, protocol.MsgBrokerOffer); err != nil {
		// The exporter is wedged or gone. Relayed does not depend on it answering
		// signaling, so it may well still work.
		return false
	}

	resp := protocol.BrokerResponsePayload{
		SessionID: sessionID,
		TunnelID:  tunnel.ID,
		Mode:      protocol.ModeDirect,
		Endpoint:  endpoint,
		Ticket:    ticket,
	}
	respPayload, _ := json.Marshal(resp)
	return req.send(protocol.Envelope{Type: protocol.MsgBrokerResponse, ID: env.ID, Payload: respPayload}) == nil
}

// brokerRelayed brokers the always-available path: the bytes go through the server
// the exporting client is holding a session to.
//
// The server is chosen by the exporter's ATTACHMENT, not freely: only the server holding
// that client's session can open a stream back down to it. The tower tells the server
// to expect the consumer (so it can validate the ticket and match it to the held
// session) and returns the server's listener address to the consumer. Bytes flow
// consumer->server->exporting-client, and the tower carries none of them.
func (s *Server) brokerRelayed(ctx context.Context, req *rpcConn, env protocol.Envelope, tunnel model.Tunnel) {
	entry, exporterSrv, reason, ok := s.hub.entryServerFor(req, tunnel.ClientID)
	if !ok {
		// The consumer is told there is no path, and WHY. The causes are different
		// problems with different fixes -- the exporting client is offline, it attached
		// to nothing, its server went away, or no transport is shared -- and an operator
		// left to guess between them has to check all four.
		//
		// This discloses something about another owner's agents, which the listing
		// endpoints deliberately do not. It is the right trade here: the caller already
		// knows this tunnel exists and may reach it, so the only new information is why
		// the deployment cannot serve it right now, which is what they need to act on.
		s.sendError(req, env.ID, "no server available for the exporting client: "+reason)
		return
	}

	endpoints := entry.dialableEndpoints(req)
	if len(endpoints) == 0 {
		s.sendError(req, env.ID, "no tunnel transport supported by both the consumer and the server")
		return
	}
	endpoint := endpoints[0]

	sessionID := id.NewSessionID()
	ticket := id.NewTicket()

	offer := protocol.BrokerOfferPayload{
		SessionID: sessionID,
		TunnelID:  tunnel.ID,
		Transport: endpoint.Transport,
		Mode:      protocol.ModeRelayed,
		Ticket:    ticket,
		// Which held session the server should open a stream on.
		ClientID: tunnel.ClientID,

		TrustOrigin: req.admin,
	}

	// The consumer's entry server is not the one holding the exporter's session, so a
	// mesh hop is needed. Authorize it BEFORE offering the session to the entry server:
	// the entry server may dial the moment it is told to, and the receiving server has
	// to be able to validate that forward when it arrives. Same ordering, and the same
	// reason, as holding the consumer until the entry server has the ticket.
	if entry.id != exporterSrv.id {
		fwd, err := s.authorizeForward(ctx, entry, exporterSrv, tunnel)
		if err != nil {
			s.sendError(req, env.ID, err.Error())
			return
		}
		offer.Forward = fwd
	}

	offerPayload, _ := json.Marshal(offer)
	// The server must have the ticket recorded before the consumer is told to dial it.
	if err := entry.sendOfferAndWait(ctx, sessionID, offerPayload, protocol.MsgBrokerOffer); err != nil {
		s.sendError(req, env.ID, "failed to reach server")
		return
	}
	// Remember the path before the consumer can use it, so the first traffic report
	// for the session finds it.
	peerID := ""
	if offer.Forward != nil {
		peerID = offer.Forward.ServerID
	}
	s.recordRelayedSession(sessionID, req, tunnel, entry.id, peerID)

	resp := protocol.BrokerResponsePayload{
		SessionID: sessionID,
		TunnelID:  tunnel.ID,
		Mode:      protocol.ModeRelayed,
		Endpoint:  endpoint,
		Fallbacks: endpoints[1:],
		Ticket:    ticket,
	}
	respPayload, _ := json.Marshal(resp)
	_ = req.send(protocol.Envelope{Type: protocol.MsgBrokerResponse, ID: env.ID, Payload: respPayload})
}

// authorizeForward sets up the server-to-server hop of a meshed session: it mints a
// one-time token, pushes the pairing to the server that HOLDS the exporter's session,
// and returns what the forwarding server needs to perform the hop.
//
// The tower is what vouches for identity here, exactly as it does for a client attach.
// A server's address is public -- it is the one component with a routable one -- so if
// the receiving server took the forwarder's identity from the wire, anything that could
// reach it could claim to be a peer server and open streams to any exporter attached to
// it. Instead the receiving server matches on the token and takes both the peer's id and
// the exporting client it may reach from THIS message.
//
// The token is scoped to one tunnel and one exporting client, so a server legitimately
// authorized to forward one session cannot use the same credential to reach a different
// exporter on the same peer.
func (s *Server) authorizeForward(ctx context.Context, from, to *rpcConn, tunnel model.Tunnel) (*protocol.ForwardInstruction, error) {
	// Refuse a hop to the same server. It cannot arise from entryServerFor, which only
	// returns a distinct peer, so this guards a future caller rather than this one: a
	// self-hop is the shortest possible cycle.
	if from.id == to.id {
		return nil, fmt.Errorf("no server available for the exporting client")
	}
	// Pick a transport the FORWARDING server can dial on the receiving one. The tower
	// chooses it for the same reason it chooses the consumer's: it is the only party
	// that knows both sides' capabilities, and neither server discovers the other.
	endpoint, ok := to.pickEndpoint(from)
	if !ok {
		return nil, fmt.Errorf("no tunnel transport supported by both servers")
	}

	token := id.NewTicket()
	offerPayload, _ := json.Marshal(protocol.ForwardOfferPayload{
		FromServerID: from.id,
		TunnelID:     tunnel.ID,
		ClientID:     tunnel.ClientID,
		Token:        token,
	})
	// Wait for the receiving server to record the token before the forwarding server is
	// released, so the forward cannot arrive at a peer that has not stored it yet.
	if err := to.sendOfferAndWait(ctx, token, offerPayload, protocol.MsgForwardOffer); err != nil {
		return nil, fmt.Errorf("failed to reach the server holding the exporting client")
	}

	return &protocol.ForwardInstruction{
		ServerID: to.id,
		Endpoint: endpoint,
		Token:    token,
	}, nil
}

// canReachTunnel applies the reach rules for a broker request. Global reach comes
// from the ADMIN credential that opened the socket, not from the role; otherwise an
// agent reaches only tunnels its owner owns. An ownership backend error denies the
// request (fail closed).
func (s *Server) canReachTunnel(ctx context.Context, req *rpcConn, tunnelID string) bool {
	if req.admin {
		return true
	}
	switch req.role {
	case protocol.RoleServer:
		var serverRow model.Server
		if err := s.db.WithContext(ctx).Where("id = ?", req.id).First(&serverRow).Error; err != nil {
			return false
		}
		owned, err := s.own.IsOwnedBy(ctx, serverRow.OwnerID, ownership.KindTunnel, tunnelID)
		return err == nil && owned
	case protocol.RoleClient:
		var clientRow model.Client
		if err := s.db.WithContext(ctx).Where("id = ?", req.id).First(&clientRow).Error; err != nil {
			return false
		}
		if clientRow.Ephemeral && clientRow.ExpiresAt != nil && !clientRow.ExpiresAt.After(time.Now()) {
			return false
		}
		owned, err := s.own.IsOwnedBy(ctx, clientRow.OwnerID, ownership.KindTunnel, tunnelID)
		return err == nil && owned
	default:
		return false
	}
}

func (s *Server) sendError(conn *rpcConn, id, msg string) {
	payload, _ := json.Marshal(protocol.ErrorPayload{Message: msg})
	_ = conn.send(protocol.Envelope{Type: protocol.MsgError, ID: id, Payload: payload})
}
