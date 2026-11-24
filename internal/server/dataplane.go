package server

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/transport"
	"github.com/PacketStream-LLC/mole/internal/tunnelnet"
)

// ticketTTL bounds how long a brokered session may wait for the consumer to connect
// before its ticket is rejected.
const ticketTTL = 60 * time.Second

// openStreamTimeout bounds opening a stream back down an exporter's held session. A
// held session that does not answer promptly is wedged rather than slow.
const openStreamTimeout = 10 * time.Second

// dialPeerTimeout bounds dialing a peer server for a forwarded session. It is the one
// step in the mesh path that crosses the network to a party the consumer never chose,
// so failing fast and reporting it beats leaving the consumer waiting on a server it
// does not know exists.
const dialPeerTimeout = 10 * time.Second

// maxForwardHops is the maximum number of SERVER-TO-SERVER hops a single consumer
// session may take. One.
//
// The reason it is one rather than a larger number is that no path needs a second:
// the tower knows exactly which server holds the exporting client's session, so it
// names that server directly. A stream arriving with a hop already spent is therefore
// already at its destination -- if that server cannot reach the exporter, forwarding
// on would be guessing, and guessing in a mesh is how a stream ends up in a cycle.
// Refusing at one hop makes an unreachable exporter an immediate error instead.
const maxForwardHops = 1

// dataPlane is the server's tunnel data plane, and the ONLY listener in the system.
//
// Every party dials in here, because none of them can accept a connection:
//
//   - An exporting CLIENT dials in and sends an attach hello, then holds the session
//     open. The server keeps it and opens streams back DOWN it whenever a consumer
//     arrives -- yamux is symmetric, so the side that accepted a session can open
//     streams on it just as well as the side that dialed.
//   - A CONSUMER dials in, presents the one-time ticket the tower issued, and the
//     server bridges its stream onto a stream to the exporter.
//   - A PEER SERVER dials in with a forward hello when the exporting client holds its
//     session here rather than there. Servers mesh, so the server a consumer reached
//     is not necessarily the one that can reach the exporter.
//
// So bytes flow consumer -> server [-> server] -> exporting client with nobody behind
// NAT ever accepting an inbound connection, and the tower carrying nothing.
type dataPlane struct {
	tunnelnet *tunnelnet.Listeners

	// active counts consumer streams currently being routed or bridged.
	active atomic.Int64
	// traffic meters the bytes every bridged stream carries, for the relayed traffic
	// reports this server sends the tower.
	traffic *trafficMeter

	// signaler lets this server DIAL a peer over a transport that must negotiate
	// before a direct path exists (WebRTC). It is the same channel the listener side
	// already uses, so a peer advertising only WebRTC is still forwardable to.
	signaler transport.Signaler
	// iceServers are the STUN/TURN URLs to use when dialing such a peer, and
	// peerICEBind the local IPs to gather on for it.
	iceServers  []string
	peerICEBind []string
	// peerWebRTC is whether this server may meet another server over WebRTC.
	peerWebRTC bool

	// serverID is this server's own tower-issued id, known once it has registered.
	// The forward path needs it to refuse forwarding to itself.
	idMu     sync.RWMutex
	serverID string

	// tickets authorizes brokered consumer sessions.
	tickets *ttlStore[sessionTicket] // ticket -> brokered session
	// attachTokens authorizes exporting clients attaching, mapping a tower-issued
	// token to the client id the TOWER says it belongs to.
	//
	// The mapping direction matters: the server looks up who is attaching rather than
	// checking a claim, so a client cannot attach as somebody else.
	attachTokens *ttlStore[string] // token -> authorized client id
	// forwardTokens authorizes a peer SERVER forwarding a consumer's session in,
	// mapping a tower-issued token to the peer and exporter the TOWER named.
	//
	// Same direction and same reason as attachTokens: a server's address is as public
	// to another server as it is to a client, so the identity of the forwarder and the
	// exporter it may reach both come from the tower rather than from the wire.
	forwardTokens *ttlStore[forwardToken] // token -> authorized forward

	mu sync.Mutex
	// exports holds the sessions exporting clients dialed and are holding open, keyed
	// by client id. This is the reverse-direction path: an entry here is the only way
	// to reach that client at all.
	exports map[string]transport.Session
	// peers caches the sessions this server dialed to peer servers, keyed by
	// transport|address, so consecutive forwarded consumers share one connection
	// instead of paying a fresh handshake each.
	peers map[string]transport.Session
}

// forwardToken is a tower-authorized server-to-server hop: which peer may forward,
// and which tunnel and exporting client it may forward for.
type forwardToken struct {
	fromServerID string
	tunnelID     string
	clientID     string
}

type sessionTicket struct {
	tunnelID string
	// clientID names the exporting client whose held session this consumer should be
	// bridged onto. The tower supplies it, so the server never has to guess which
	// exporter a tunnel belongs to.
	clientID string
	// forward, when set, says the exporting client does NOT hold its session here and
	// this session must be handed to the named peer server instead. The tower resolved
	// that before either server heard about the session.
	forward *protocol.ForwardInstruction
	// trustOrigin lets the consumer's hello name the end user; see
	// protocol.BrokerOfferPayload.TrustOrigin.
	trustOrigin bool
}

func newDataPlane() *dataPlane {
	return &dataPlane{
		tickets:       newTTLStore[sessionTicket](ticketTTL),
		attachTokens:  newTTLStore[string](ticketTTL),
		forwardTokens: newTTLStore[forwardToken](ticketTTL),
		exports:       make(map[string]transport.Session),
		peers:         make(map[string]transport.Session),
		traffic:       newTrafficMeter(),
	}
}

// setServerID records this server's tower-issued identity.
func (r *dataPlane) setServerID(id string) {
	r.idMu.Lock()
	r.serverID = id
	r.idMu.Unlock()
}

func (r *dataPlane) ownID() string {
	r.idMu.RLock()
	defer r.idMu.RUnlock()
	return r.serverID
}

// recordAttachOffer stores a tower-authorized attach, so an exporting client
// presenting the matching token is identified by the id the TOWER supplied.
func (r *dataPlane) recordAttachOffer(offer protocol.AttachOfferPayload) {
	r.attachTokens.put(offer.Token, offer.ClientID)
}

// validateAttach consumes an attach token, returning the client id it authorizes.
//
// The token is single-use: an attach establishes one held session, and letting a
// leaked token be replayed would let a second party displace the exporter's session.
func (r *dataPlane) validateAttach(token string) (string, bool) {
	if token == "" {
		return "", false
	}
	return r.attachTokens.take(token)
}

// recordForwardOffer stores a tower-authorized server-to-server forward, so a peer
// server presenting the matching token is identified, and bound to the exporter, by
// what the TOWER supplied.
func (r *dataPlane) recordForwardOffer(offer protocol.ForwardOfferPayload) {
	r.forwardTokens.put(offer.Token, forwardToken{
		fromServerID: offer.FromServerID,
		tunnelID:     offer.TunnelID,
		clientID:     offer.ClientID,
	})
}

// validateForward resolves a forward token to the exporting client it authorizes
// reaching, for the tunnel named on the stream.
//
// The tunnel is checked against the token rather than taken from the wire: the token
// says which tunnel the tower authorized this peer to forward, so a peer that
// legitimately holds a token for one tunnel cannot use it to reach another.
//
// It is kept until expiry rather than consumed on first use, mirroring the consumer
// ticket: one forwarded session may carry several streams.
func (r *dataPlane) validateForward(token, tunnelID string) (string, bool) {
	if token == "" {
		return "", false
	}
	tk, ok := r.forwardTokens.get(token)
	if !ok || tk.tunnelID != tunnelID {
		return "", false
	}
	return tk.clientID, true
}

// start opens the tunnel listener and returns the endpoints to advertise. Failing to
// open any is fatal: a server nobody can reach is useless, and finding that out at
// startup beats finding it out at the first connection.
func (r *dataPlane) start(cfg tunnelnet.Config) (*tunnelnet.Listeners, error) {
	// Forwarding dials peers with this set even when the WebRTC listener is closed,
	// so it is checked here rather than left to the first forward.
	if err := transport.ValidateICEBind(cfg.WebRTCPeerBind); err != nil {
		return nil, fmt.Errorf("webrtc peer bind: %w", err)
	}
	lns, err := tunnelnet.Open(cfg)
	if err != nil {
		return nil, err
	}
	r.tunnelnet = lns
	// Keep what dialing a PEER server needs. Forwarding dials out, so it needs the same
	// signaling channel and ICE configuration the listeners were opened with -- a peer
	// reachable only over WebRTC is reached by signaling, not by address.
	r.signaler = cfg.Signaler
	r.iceServers = cfg.ICEServers
	r.peerICEBind = cfg.WebRTCPeerBind
	r.peerWebRTC = cfg.WebRTCPeers
	for _, ln := range lns.Listeners {
		go r.acceptSessions(ln)
	}
	return lns, nil
}

func (r *dataPlane) stop() {
	if r.tunnelnet != nil {
		r.tunnelnet.Close()
	}
	r.mu.Lock()
	for id, sess := range r.exports {
		_ = sess.Close()
		delete(r.exports, id)
	}
	for key, sess := range r.peers {
		_ = sess.Close()
		delete(r.peers, key)
	}
	r.mu.Unlock()
}

// activeStreams reports how many consumer streams are being routed or bridged right
// now, which is what a draining server waits on.
func (r *dataPlane) activeStreams() int64 { return r.active.Load() }

func (r *dataPlane) evictExporters() int {
	r.mu.Lock()
	sessions := make([]transport.Session, 0, len(r.exports))
	for _, session := range r.exports {
		sessions = append(sessions, session)
	}
	r.mu.Unlock()
	for _, session := range sessions {
		_ = session.Close()
	}
	return len(sessions)
}

// acceptSessions serves inbound sessions on one listener, identically for every
// transport.
func (r *dataPlane) acceptSessions(ln transport.Listener) {
	for {
		sess, err := ln.Accept()
		if err != nil {
			return
		}
		go r.serveSession(sess)
	}
}

// serveSession serves the streams on one inbound session.
//
// The session's first stream declares what it is: an exporter attaching, a consumer
// asking to be bridged, or a peer server forwarding a consumer it cannot serve itself.
// An attaching exporter's session must NOT be closed when that first stream ends -- it
// is held for the server to open streams back down, which is the whole mechanism.
func (r *dataPlane) serveSession(sess transport.Session) {
	ctx := context.Background()

	stream, err := sess.Accept()
	if err != nil {
		_ = sess.Close()
		return
	}
	hello, err := transport.ReadStreamHello(stream)
	if err != nil {
		_ = stream.Close()
		_ = sess.Close()
		return
	}

	if hello.Kind == protocol.StreamKindAttach {
		r.serveAttach(sess, stream, hello)
		return
	}

	// A consumer or a forwarding peer: serve this stream and any further ones the
	// session opens. Both are handled by the same loop because a forwarded session is
	// a consumer's session -- it has simply crossed one server on the way.
	defer sess.Close()
	go r.serveInbound(ctx, stream, hello)
	for {
		next, err := sess.Accept()
		if err != nil {
			return
		}
		go r.serveInboundStream(ctx, next)
	}
}

// serveAttach registers an exporting client's held session and keeps it until the
// session drops.
//
// It blocks for the session's lifetime on purpose: this goroutine owning the
// registration is what guarantees the entry is removed the moment the exporter goes
// away, rather than leaving a dead session for a consumer to be bridged onto.
func (r *dataPlane) serveAttach(sess transport.Session, stream net.Conn, hello protocol.StreamHello) {
	// Who is attaching comes from the TOWER, via the token, never from the hello. The
	// server's address is public, so a self-asserted id would let anything that can
	// reach it claim to be an exporter and receive that exporter's consumers.
	clientID, ok := r.validateAttach(hello.AttachToken)
	if !ok {
		_ = transport.WriteStreamHelloAck(stream, protocol.StreamHelloAck{
			OK: false, Error: "attach token is missing, expired or already used",
		})
		_ = stream.Close()
		_ = sess.Close()
		return
	}
	if err := transport.WriteStreamHelloAck(stream, protocol.StreamHelloAck{OK: true}); err != nil {
		_ = stream.Close()
		_ = sess.Close()
		return
	}
	_ = stream.Close()

	r.mu.Lock()
	// A reconnecting exporter replaces its previous session; the old one is dead or
	// about to be, and keeping it would mean bridging consumers onto nothing.
	if prev, ok := r.exports[clientID]; ok {
		_ = prev.Close()
	}
	r.exports[clientID] = sess
	r.mu.Unlock()

	defer func() {
		r.mu.Lock()
		if cur, ok := r.exports[clientID]; ok && cur == sess {
			delete(r.exports, clientID)
		}
		r.mu.Unlock()
		_ = sess.Close()
	}()

	// Hold the session. The exporter opens no further streams, so this blocks until
	// the session drops, which is exactly the signal to deregister.
	for {
		held, err := sess.Accept()
		if err != nil {
			return
		}
		// An exporter is not expected to open streams to the server. Refuse rather than
		// silently ignoring, so a protocol mistake is visible.
		_ = held.Close()
	}
}

// recordOffer stores a tower-issued broker offer so an inbound consumer stream
// presenting the matching ticket can be authorized and matched to an exporter -- or,
// when the tower said the exporter is on another server, forwarded there.
func (r *dataPlane) recordOffer(offer protocol.BrokerOfferPayload) {
	r.tickets.put(offer.Ticket, sessionTicket{
		tunnelID: offer.TunnelID,
		clientID: offer.ClientID,
		forward:  offer.Forward,

		trustOrigin: offer.TrustOrigin,
	})
}

// validate resolves a ticket for a tunnel into how this server should route it: the
// exporting client to open a stream to, or the peer server to forward to.
func (r *dataPlane) validate(ticket, tunnelID string) (sessionTicket, bool) {
	tk, ok := r.tickets.get(ticket)
	if !ok || tk.tunnelID != tunnelID {
		return sessionTicket{}, false
	}
	// Keep the ticket until expiry so a single brokered session may carry multiple
	// streams, mirroring the exporting client's ticket semantics.
	return tk, true
}

// heldSession returns the session an exporting client is holding open, if any.
func (r *dataPlane) heldSession(clientID string) (transport.Session, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	sess, ok := r.exports[clientID]
	return sess, ok
}

// serveInboundStream reads the hello off a further stream on a consumer or forwarded
// session and routes it.
func (r *dataPlane) serveInboundStream(ctx context.Context, stream net.Conn) {
	hello, err := transport.ReadStreamHello(stream)
	if err != nil {
		_ = stream.Close()
		return
	}
	r.serveInbound(ctx, stream, hello)
}

// serveInbound routes one inbound stream to the exporting client and bridges the two,
// crossing a peer server first when the exporter is not attached here.
func (r *dataPlane) serveInbound(ctx context.Context, stream net.Conn, hello protocol.StreamHello) {
	defer stream.Close()
	r.active.Add(1)
	defer r.active.Add(-1)

	// A consumer's stream is where the end user meets the mesh, so its addresses are
	// taken from the connection here, over anything the consumer sent, and carried
	// onward. A forwarded stream already carries them from the server the consumer
	// dialed, and is the mesh's own hop, so it records no origin of its own.
	var origin streamOrigin
	if hello.Kind != protocol.StreamKindForward {
		origin = r.consumerOrigin(stream, hello)
		hello.SrcAddr, hello.DstAddr = addrString(origin.src), addrString(origin.dst)
	}

	remote, leg, err := r.route(ctx, hello)
	if err != nil {
		if hello.Kind != protocol.StreamKindForward {
			r.traffic.deny(hello, origin, err.Error())
		}
		_ = transport.WriteStreamHelloAck(stream, protocol.StreamHelloAck{OK: false, Error: err.Error()})
		return
	}
	defer remote.Close()

	if err := transport.WriteStreamHelloAck(stream, protocol.StreamHelloAck{OK: true}); err != nil {
		return
	}
	// Metered only once the stream is bridged: a refused stream carried no tunnel
	// bytes, and counting its handshake would bill a session that never existed.
	meter := r.traffic.open(hello, leg, origin)
	defer meter.close()
	bridge(stream, remote, meter)
}

// consumerOrigin is where a consumer's stream came from: the connection's own
// addresses, unless the tower trusted this consumer to name the end user it connects
// for -- a front proxy that accepted the user's connection itself.
func (r *dataPlane) consumerOrigin(stream net.Conn, hello protocol.StreamHello) streamOrigin {
	origin := originOf(stream)
	tk, ok := r.validate(hello.Ticket, hello.TunnelID)
	if !ok || !tk.trustOrigin {
		return origin
	}
	if src, err := netip.ParseAddrPort(hello.SrcAddr); err == nil {
		origin.src = src
		// The proxy's own address is no answer to where the user connected, so the
		// destination is the proxy's word too, or none.
		origin.dst = netip.AddrPort{}
		if dst, err := netip.ParseAddrPort(hello.DstAddr); err == nil {
			origin.dst = dst
		}
	}
	return origin
}

// route authorizes an inbound stream and returns the far end that will carry its bytes:
// the exporting client's held session, or a stream to the peer server that holds it.
// It also reports which client segment this server is carrying, for traffic accounting:
// the consumer's, the exporter's, or both when no peer server is involved.
//
// The two inbound kinds authorize against different credentials, because a different
// party vouched for each. A CONSUMER presents the ticket the tower minted for it and
// pushed here. A PEER SERVER presents a forward token the tower minted for that hop,
// and the exporter it may reach comes from the tower's offer rather than from the
// consumer ticket it is carrying -- this server never saw that ticket and cannot check
// it, exactly as an exporting client cannot check a relayed consumer's.
func (r *dataPlane) route(ctx context.Context, hello protocol.StreamHello) (net.Conn, protocol.TrafficLeg, error) {
	if hello.Kind == protocol.StreamKindForward {
		remote, err := r.routeForwarded(ctx, hello)
		return remote, protocol.TrafficLegExporter, err
	}

	tk, ok := r.validate(hello.Ticket, hello.TunnelID)
	if !ok {
		return nil, "", fmt.Errorf("invalid ticket")
	}
	// The tower said the exporter holds its session on another server, so hand this
	// session over rather than looking for a held session that was never here.
	if tk.forward != nil {
		remote, err := r.forwardToPeer(ctx, hello, *tk.forward)
		return remote, protocol.TrafficLegConsumer, err
	}
	remote, err := r.openToExporter(ctx, hello, tk.clientID)
	return remote, protocol.TrafficLegBoth, err
}

// routeForwarded authorizes a peer server's forwarded stream and opens the exporter's
// side of it.
//
// A forwarded stream is never forwarded again. The tower names the server holding the
// exporter's session directly, so a stream that has already crossed a server hop is at
// its destination by construction; forwarding on would be guessing at a route the tower
// did not give, which is precisely how a mesh routes a stream in a circle.
func (r *dataPlane) routeForwarded(ctx context.Context, hello protocol.StreamHello) (net.Conn, error) {
	if hello.Hops > maxForwardHops {
		return nil, fmt.Errorf("forwarded stream exceeded the %d-hop limit", maxForwardHops)
	}
	clientID, ok := r.validateForward(hello.ForwardToken, hello.TunnelID)
	if !ok {
		return nil, fmt.Errorf("invalid forward token")
	}
	return r.openToExporter(ctx, hello, clientID)
}

// openToExporter opens a stream down the exporter's held session and completes the
// tunnel handshake on it, returning the far end ready to carry bytes.
//
// The server re-presents the consumer's ticket to the exporter rather than inventing
// its own credential: the exporter validates against the offer the tower pushed it,
// so the same ticket has to travel the whole way.
func (r *dataPlane) openToExporter(ctx context.Context, hello protocol.StreamHello, clientID string) (net.Conn, error) {
	sess, ok := r.heldSession(clientID)
	if !ok {
		return nil, fmt.Errorf("exporting client is not attached to this server")
	}

	ctx, cancel := context.WithTimeout(ctx, openStreamTimeout)
	defer cancel()

	// Open a stream BACK DOWN the session the exporter dialed. This is the inversion:
	// no inbound connection to the exporter is ever made.
	remote, err := sess.Open(ctx)
	if err != nil {
		return nil, fmt.Errorf("open stream to the exporting client: %w", err)
	}
	// The exporter authorizes by tunnel on its held session, so it must not see a
	// forward hello: the kind and the server-to-server credential are a detail of the
	// hop between servers and end here.
	onward := protocol.StreamHello{
		SessionID: hello.SessionID,
		TunnelID:  hello.TunnelID,
		Ticket:    hello.Ticket,
		SrcAddr:   hello.SrcAddr,
		DstAddr:   hello.DstAddr,
	}
	if err := transport.WriteStreamHello(remote, onward); err != nil {
		_ = remote.Close()
		return nil, err
	}
	ack, err := transport.ReadStreamHelloAck(remote)
	if err != nil {
		_ = remote.Close()
		return nil, err
	}
	if !ack.OK {
		_ = remote.Close()
		return nil, fmt.Errorf("exporting client rejected the stream: %s", ack.Error)
	}
	return remote, nil
}

// forwardToPeer carries a consumer's stream to the peer server that holds the
// exporting client's session, and returns the far end.
//
// This is the mesh hop. The instruction is the tower's: it named the peer, chose a
// transport this server can dial, and minted the token the peer will check, all before
// this server saw the consumer. So nothing here discovers or decides a route -- it
// performs the one the tower resolved, which is what keeps a server's public address
// from being enough to insert itself into another server's tunnels.
func (r *dataPlane) forwardToPeer(ctx context.Context, hello protocol.StreamHello, fwd protocol.ForwardInstruction) (net.Conn, error) {
	// A forward to this very server would be a cycle of length one. It should never be
	// brokered -- the tower only sets Forward when the exporter is elsewhere -- so
	// refusing here is a guard against a stale or wrong instruction rather than a
	// routing decision.
	if own := r.ownID(); own != "" && fwd.ServerID == own {
		return nil, fmt.Errorf("refusing to forward a session to this same server")
	}
	if hello.Hops >= maxForwardHops {
		return nil, fmt.Errorf("session already took %d server hops, at the limit of %d",
			hello.Hops, maxForwardHops)
	}

	sess, err := r.peerSession(ctx, fwd.Endpoint)
	if err != nil {
		// Say which server could not be reached. A consumer was brokered to THIS
		// server and knows nothing about the peer, so an opaque failure here would be
		// unactionable for whoever has to fix the mesh.
		return nil, fmt.Errorf("forward to server %s over %s: %w",
			fwd.ServerID, fwd.Endpoint.Transport, err)
	}

	openCtx, cancel := context.WithTimeout(ctx, openStreamTimeout)
	defer cancel()
	remote, err := sess.Open(openCtx)
	if err != nil {
		// The cached session may be stale; drop it so the next forward redials.
		r.dropPeer(fwd.Endpoint)
		return nil, fmt.Errorf("open stream to server %s: %w", fwd.ServerID, err)
	}

	// Carry the consumer's own ticket through unchanged -- the exporting client
	// receives it at the far end -- and add the credential for THIS hop plus the hop
	// count, so the peer can both authorize the forward and see that a hop is spent.
	onward := hello
	onward.Kind = protocol.StreamKindForward
	onward.ForwardToken = fwd.Token
	onward.Hops = hello.Hops + 1
	if err := transport.WriteStreamHello(remote, onward); err != nil {
		_ = remote.Close()
		return nil, err
	}
	ack, err := transport.ReadStreamHelloAck(remote)
	if err != nil {
		_ = remote.Close()
		return nil, err
	}
	if !ack.OK {
		_ = remote.Close()
		return nil, fmt.Errorf("server %s rejected the forwarded stream: %s", fwd.ServerID, ack.Error)
	}
	return remote, nil
}

// peerSession returns a cached session to a peer server or dials one.
//
// Caching matters more here than on a consumer's dial: every forwarded stream for every
// consumer of every tunnel exported through that peer would otherwise pay a fresh
// transport handshake, when yamux already multiplexes them all over one connection.
func (r *dataPlane) peerSession(ctx context.Context, ep protocol.Endpoint) (transport.Session, error) {
	key := ep.Transport + "|" + ep.Address

	r.mu.Lock()
	if sess, ok := r.peers[key]; ok {
		r.mu.Unlock()
		return sess, nil
	}
	r.mu.Unlock()

	if ep.Transport == transport.NameWebRTC && !r.peerWebRTC {
		// The tower only brokers a transport this server reported it can dial, and
		// this one was left out.
		return nil, fmt.Errorf("tower brokered webrtc to a peer, which this server keeps off")
	}
	t, err := transport.Get(ep.Transport)
	if err != nil {
		// The tower only offers a transport this server reported it can dial, so this
		// means the two disagree about what is linked in.
		return nil, fmt.Errorf("tower brokered transport %q: %w", ep.Transport, err)
	}

	dialCtx, cancel := context.WithTimeout(ctx, dialPeerTimeout)
	defer cancel()
	// The address is passed through untouched: only its own transport knows its shape.
	// The signaler is supplied because a peer may advertise WebRTC, which is reached by
	// signaling rather than by address.
	sess, err := t.Dial(dialCtx, transport.DialConfig{
		Address:    ep.Address,
		Signaler:   r.signaler,
		ICEServers: r.iceServers,
		ICEBind:    r.peerICEBind,
	})
	if err != nil {
		return nil, err
	}

	r.mu.Lock()
	// Another forward may have raced us; prefer the existing session so both share one
	// connection.
	if existing, ok := r.peers[key]; ok {
		r.mu.Unlock()
		_ = sess.Close()
		return existing, nil
	}
	r.peers[key] = sess
	r.mu.Unlock()
	return sess, nil
}

// dropPeer forgets a peer session that failed, so the next forward redials.
func (r *dataPlane) dropPeer(ep protocol.Endpoint) {
	key := ep.Transport + "|" + ep.Address
	r.mu.Lock()
	if sess, ok := r.peers[key]; ok {
		delete(r.peers, key)
		_ = sess.Close()
	}
	r.mu.Unlock()
}

// bridge copies bytes bidirectionally between the inbound stream and the far end until
// either side closes, counting each direction into the meter as it is written.
func bridge(inbound, remote net.Conn, meter *streamMeter) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(meteredWriter{w: inbound, n: &meter.down}, remote)
		_ = inbound.SetDeadline(time.Now())
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(meteredWriter{w: remote, n: &meter.up}, inbound)
		_ = remote.SetDeadline(time.Now())
	}()
	wg.Wait()
}
