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

func (s *Server) handleRPC(role string) fiber.Handler {
	return func(c fiber.Ctx) error {
		// Copy values backed by Fiber's pooled request buffer: the upgrade closure outlives
		// the handler.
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
			// Whoever holds a server's RPC session is that server, and exporters of every owner
			// attach to it, so only an admin may connect as one.
			if role == "server" && !principal.Admin {
				return fiber.ErrForbidden
			}
			// A non-admin must own the agent id. Store errors deny.
			if !principal.Admin {
				owned, err := s.agentOwnedBy(c.Context(), role, agentID, principal.OwnerID)
				if err != nil || !owned {
					return fiber.ErrForbidden
				}
			}
			identity = rpcIdentity{userID: principal.UserID, admin: principal.Admin}
		}

		if role == "server" {
			// Tickets are never issued to servers. Re-checked here so a later ticket path cannot
			// widen this.
			if !identity.admin {
				return fiber.ErrForbidden
			}
			// An unregistered id would be a server nobody can see or remove.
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

// An ephemeral client with a zero-duration lease has no expiry and stays active.
func (s *Server) clientLeaseActive(ctx context.Context, clientID string, now time.Time) bool {
	var client model.Client
	if err := s.db.WithContext(ctx).Select("id", "ephemeral", "expires_at").
		Where("id = ?", clientID).First(&client).Error; err != nil {
		return false
	}
	return !client.Ephemeral || client.ExpiresAt == nil || client.ExpiresAt.After(now)
}

// serveRPC's context lives as long as the socket, so a disconnect cancels in-flight
// ownership lookups.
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
	// Closing a hijacked connection does not end the read on its own; see
	// rpcConn.disconnect.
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
		// Only a server has an address. The tower stores endpoints and never interprets them.
		conn.setEndpoints(h.Endpoints)
		conn.transports = h.Transports
		conn.peerToPeer = h.PeerToPeer
		conn.datagrams = h.Datagrams
		s.hub.add(conn)
		if s.cluster != nil {
			// Later changes to what the agent advertises reach the other towers.
			conn.changed = s.cluster.announce
			s.cluster.announce(conn)
		}
		ack, _ := json.Marshal(protocol.HelloAckPayload{ProtocolVersion: protocol.ProtocolVersion})
		_ = conn.send(protocol.Envelope{Type: protocol.MsgHelloAck, ID: env.ID, Payload: ack})
		if conn.role == protocol.RoleClient {
			// A tunnel added between registering and this hello was pushed to nobody.
			s.pushAssignment(ctx, conn.id)
		}
	case protocol.MsgPing:
		_ = conn.send(protocol.Envelope{Type: protocol.MsgPong, ID: env.ID})
	case protocol.MsgRenew:
		s.handleRenew(ctx, conn, env)
	case protocol.MsgBrokerRequest:
		// Brokering waits for the peer's offer ack. A server consuming a tunnel it also
		// exports gets that ack on this read loop, so the request runs off it.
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
		// Waits for the server's ack, so it runs off the read loop like MsgBrokerRequest.
		s.spawnRequest(workers, conn, env, func() { s.handleAttachRequest(ctx, conn, env) })
	case protocol.MsgAttach:
		if s.rejectEphemeralMutation(ctx, conn, env, "ephemeral clients cannot attach to servers") {
			return
		}
		// An exporting client has no address; the server it holds a session to is the only
		// way to reach it.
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
		// A server reports what it relayed and a client what it served peer to peer.
		// Attribution reads the database, so it is kept off the read loop.
		s.spawnRequest(workers, conn, env, func() { s.handleTrafficReport(ctx, conn, env) })
	case protocol.MsgSignal:
		s.relaySignal(conn, env)
	}
}

// handleDrainRequest takes a shutting-down server out of selection and tells its
// clients to move. Its endpoints stay, so consumers still reach exporters that have
// not re-attached yet and open streams keep flowing.
func (s *Server) handleDrainRequest(server *rpcConn, env protocol.Envelope) {
	server.setDraining()
	evicted := s.evictClientsAttachedTo(server.id)
	response, _ := json.Marshal(protocol.DrainResponsePayload{EvictedClients: evicted})
	_ = server.send(protocol.Envelope{Type: protocol.MsgDrainResponse, ID: env.ID, Payload: response})
}

func (s *Server) recordAttachment(client *rpcConn, serverID string) {
	client.setAttachedTo(serverID)
	// The attachment may have raced the eviction, so the client is told to move at once.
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

// The row predicate is the authorization: ordinary, missing and expired identities
// cannot be renewed.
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

// rejectEphemeralMutation keeps ephemeral clients consume-only. One-way messages
// carry no id to reply to and are dropped.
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

// relaySignal forwards a transport's setup message to the agent it names. Data passes
// through unread, so a transport defines its own handshake.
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

	// From is set here, never taken from the sender: it is the recipient's only
	// assurance of who is on the other end.
	sig.From = from.id
	sig.FromRole = from.role
	sig.To = ""
	payload, err := json.Marshal(sig)
	if err != nil {
		return
	}
	_ = peer.send(protocol.Envelope{Type: protocol.MsgSignal, ID: env.ID, Payload: payload})
}

// handleBrokerRequest brokers a tunnel session for a consumer. An agent reaches
// tunnels its owner owns; an admin credential reaches all of them. The consumer is
// never given an exporting client's address, because a client does not listen.
func (s *Server) handleBrokerRequest(ctx context.Context, req *rpcConn, env protocol.Envelope) {
	var body protocol.BrokerRequestPayload
	if err := json.Unmarshal(env.Payload, &body); err != nil {
		s.sendError(req, env.ID, "invalid broker request")
		return
	}

	var tunnel model.Tunnel
	if err := s.db.Where("id = ?", body.TunnelID).First(&tunnel).Error; err != nil {
		s.sendError(req, env.ID, "tunnel not found")
		return
	}

	if !s.canReachTunnel(ctx, req, tunnel.ID) {
		s.sendError(req, env.ID, "not authorized for tunnel")
		return
	}

	// An agent from before UDP tunnels would open one as TCP, so neither end may be one.
	if tunnel.Protocol == protocol.ProtocolUDP {
		if !req.datagrams {
			s.sendError(req, env.ID, "this is a UDP tunnel, and this version of mole cannot open one: update it")
			return
		}
		if exporter, ok := s.hub.client(tunnel.ClientID); ok && !exporter.datagrams {
			s.sendError(req, env.ID, "this is a UDP tunnel, and the client serving it runs a version of mole that cannot: update it there")
			return
		}
	}

	// Peer-to-peer is an optimization over relayed, so it is tried first and falls back.
	// ForceRelay comes from a consumer whose ICE failed; the tower cannot observe that
	// and takes its word.
	if tunnel.Mode == protocol.ModeDirect && !body.ForceRelay &&
		s.brokerPeerToPeer(ctx, req, env, tunnel) {
		return
	}
	// The tunnel's owner chose no path over the relayed one.
	if tunnel.Mode == protocol.ModeDirect && tunnel.DirectOnly {
		s.sendError(req, env.ID, directOnlyReason)
		return
	}
	// With relay disabled there is no fallback. A relayed tunnel is never promoted to
	// peer-to-peer: ICE would disclose each end's address to the other. See
	// config.TowerConfig.DisableRelay.
	if s.cfg.DisableRelay {
		s.sendError(req, env.ID, relayDisabledReason(tunnel.Mode))
		return
	}
	s.brokerRelayed(ctx, req, env, tunnel)
}

const directOnlyReason = "peer-to-peer could not be negotiated and this tunnel does " +
	"not fall back to relayed"

// A relayed tunnel has no path at all; a direct one only lost its fallback.
func relayDisabledReason(mode protocol.TunnelMode) string {
	if mode == protocol.ModeDirect {
		return "peer-to-peer could not be negotiated and the relayed path is " +
			"administratively disabled on this tower"
	}
	return "the relayed path is administratively disabled on this tower, and a " +
		"relayed tunnel is not moved to peer-to-peer: that would disclose each end's " +
		"address to the other"
}

// handleAttachRequest authorizes an exporting client to attach to a server. The
// server takes the client's id from the tower's offer, matched by a one-time token,
// so nothing that reaches its public address can pose as an exporter.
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
	// The server must record the token before the client is released to use it.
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

// brokerPeerToPeer tries the direct path and reports whether the session was
// brokered. False means unavailable right now, and the caller falls back to relayed.
func (s *Server) brokerPeerToPeer(ctx context.Context, req *rpcConn, env protocol.Envelope, tunnel model.Tunnel) bool {
	clientConn, ok := s.hub.client(tunnel.ClientID)
	if !ok {
		return false
	}
	// Checked up front so the consumer does not wait out a full ICE timeout against an
	// exporter that would never answer. WebRTC is the only transport that needs neither
	// side to listen.
	if !clientConn.peerToPeer || !req.canDial(transport.NameWebRTC) {
		return false
	}

	sessionID := id.NewSessionID()
	ticket := id.NewTicket()

	// The exporter's endpoint is its agent id: the consumer reaches it by signaling
	// through the tower.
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
	// The exporter must record the ticket before the consumer is released.
	if err := clientConn.sendOfferAndWait(ctx, sessionID, offerPayload, protocol.MsgBrokerOffer); err != nil {
		// Relayed does not need the exporter to answer signaling, so it may still work.
		return false
	}

	// No server: that is what marks the session peer-to-peer when its exporter reports it.
	s.recordRelayedSession(sessionID, req, tunnel, "", "", false)

	resp := protocol.BrokerResponsePayload{
		SessionID: sessionID,
		TunnelID:  tunnel.ID,
		Mode:      protocol.ModeDirect,
		Endpoint:  endpoint,
		Ticket:    ticket,
		Protocol:  tunnel.Protocol,
	}
	respPayload, _ := json.Marshal(resp)
	return req.send(protocol.Envelope{Type: protocol.MsgBrokerResponse, ID: env.ID, Payload: respPayload}) == nil
}

// brokerRelayed sends the bytes through a server. Only the server holding the
// exporting client's session can open a stream down to it, so the attachment decides
// the path.
func (s *Server) brokerRelayed(ctx context.Context, req *rpcConn, env protocol.Envelope, tunnel model.Tunnel) {
	entry, exporterSrv, reason, ok := s.hub.entryServerFor(req, tunnel.ClientID)
	if !ok {
		// The reason is included because each cause has a different fix. It reveals a little
		// about another owner's agents, but only to a caller already allowed to reach this
		// tunnel.
		s.sendError(req, env.ID, "no server available for the exporting client: "+reason)
		return
	}

	// The tunnel's owner pays for the relayed path, whoever consumes it, unless an admin
	// zero-rated someone on it. Which servers carry it is known only here.
	zeroRated := s.zeroRated(ctx, req, tunnel.ClientID, entry.id, exporterSrv.id)
	if !zeroRated {
		if err := s.allowRelay(ctx, tunnel.ClientID); err != nil {
			s.sendError(req, env.ID, err.Error())
			return
		}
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
		ZeroRated:   zeroRated,
	}

	// A mesh hop is authorized before the entry server gets the offer: it may dial at
	// once, and the receiving server must be able to validate the forward.
	if entry.id != exporterSrv.id {
		fwd, err := s.authorizeForward(ctx, entry, exporterSrv, tunnel, zeroRated)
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
	s.recordRelayedSession(sessionID, req, tunnel, entry.id, peerID, zeroRated)

	resp := protocol.BrokerResponsePayload{
		SessionID: sessionID,
		TunnelID:  tunnel.ID,
		Mode:      protocol.ModeRelayed,
		Endpoint:  endpoint,
		Fallbacks: endpoints[1:],
		Ticket:    ticket,
		Protocol:  tunnel.Protocol,
	}
	respPayload, _ := json.Marshal(resp)
	_ = req.send(protocol.Envelope{Type: protocol.MsgBrokerResponse, ID: env.ID, Payload: respPayload})
}

// authorizeForward sets up the server-to-server hop of a meshed session. A server's
// address is public, so the receiving server takes the peer's id and the exporter it
// may reach from the tower's offer, matched by token. The token is scoped to one
// tunnel and one exporting client.
func (s *Server) authorizeForward(ctx context.Context, from, to *rpcConn, tunnel model.Tunnel, zeroRated bool) (*protocol.ForwardInstruction, error) {
	// entryServerFor only returns a distinct peer; this guards other callers against a
	// self-hop cycle.
	if from.id == to.id {
		return nil, fmt.Errorf("no server available for the exporting client")
	}
	// The tower picks the transport: only it knows both servers' capabilities.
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
		ZeroRated:    zeroRated,
	})
	// The receiving server must record the token before the forwarding server is released.
	if err := to.sendOfferAndWait(ctx, token, offerPayload, protocol.MsgForwardOffer); err != nil {
		return nil, fmt.Errorf("failed to reach the server holding the exporting client")
	}

	return &protocol.ForwardInstruction{
		ServerID: to.id,
		Endpoint: endpoint,
		Token:    token,
	}, nil
}

// Global reach comes from the admin credential that opened the socket, not from the
// role. Ownership backend errors deny.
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
