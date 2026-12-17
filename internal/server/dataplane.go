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

	"github.com/PacketStream-LLC/mole/internal/logs"
	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/transport"
	"github.com/PacketStream-LLC/mole/internal/tunnelnet"
)

// ticketTTL is how long a brokered session may wait for the consumer to connect.
const ticketTTL = 60 * time.Second

// A held session that does not answer within openStreamTimeout is treated as wedged.
const openStreamTimeout = 10 * time.Second

// dialPeerTimeout is short so a consumer hears quickly about a peer server it never chose.
const dialPeerTimeout = 10 * time.Second

// maxForwardHops is one because the tower names the server holding the exporter's
// session directly. A stream that already spent a hop is at its destination, and
// forwarding it again could loop.
const maxForwardHops = 1

// dataPlane is the only listener in the system. Exporting clients, consumers and peer
// servers all dial in. An exporter holds its session open and the server opens streams
// back down it, so nobody behind NAT accepts a connection.
type dataPlane struct {
	tunnelnet *tunnelnet.Listeners

	// active counts consumer streams currently being routed or bridged.
	active atomic.Int64
	// traffic meters every bridged stream for the reports sent to the tower.
	traffic *trafficMeter

	// signaler is used to dial a peer that advertises only WebRTC.
	signaler transport.Signaler
	// iceServers are STUN/TURN URLs and peerICEBind the local IPs for dialing such a peer.
	iceServers  []string
	peerICEBind []string
	// peerWebRTC is whether this server may meet another server over WebRTC.
	peerWebRTC bool

	// serverID is the tower-issued id, set once registered. Forwarding refuses to target it.
	idMu     sync.RWMutex
	serverID string

	tickets *ttlStore[sessionTicket] // ticket -> brokered session
	// attachTokens maps a tower-issued token to the client id the tower assigned, so a
	// client cannot attach as somebody else.
	attachTokens *ttlStore[string] // token -> authorized client id
	// forwardTokens does the same for a peer server forwarding a consumer's session in.
	forwardTokens *ttlStore[forwardToken] // token -> authorized forward

	mu sync.Mutex
	// exports holds the sessions exporting clients keep open, keyed by client id. An entry
	// is the only way to reach that client.
	exports map[string]transport.Session
	// peers caches sessions dialed to peer servers, keyed by transport|address.
	peers map[string]transport.Session
	// live holds the relayed streams being bridged, so the tower can have an exporting
	// client's streams cut.
	live map[*liveStream]struct{}
}

// liveStream is one bridged stream: both ends, and the exporting client it reaches.
type liveStream struct {
	clientID        string
	zeroRated       bool
	inbound, remote net.Conn
}

// forwardToken is a tower-authorized hop: which peer may forward, for which tunnel and
// exporting client.
type forwardToken struct {
	fromServerID string
	tunnelID     string
	clientID     string
	zeroRated    bool
}

type sessionTicket struct {
	sessionID string
	tunnelID  string
	// clientID is the exporting client to bridge onto, supplied by the tower.
	clientID string
	// forward, when set, names the peer server that holds the exporter's session.
	forward *protocol.ForwardInstruction
	// trustOrigin lets the consumer's hello name the end user; see
	// protocol.BrokerOfferPayload.TrustOrigin.
	trustOrigin bool
	// zeroRated keeps the session out of relay cuts.
	zeroRated bool
}

func newDataPlane() *dataPlane {
	return &dataPlane{
		tickets:       newTTLStore[sessionTicket](ticketTTL),
		attachTokens:  newTTLStore[string](ticketTTL),
		forwardTokens: newTTLStore[forwardToken](ticketTTL),
		exports:       make(map[string]transport.Session),
		peers:         make(map[string]transport.Session),
		live:          make(map[*liveStream]struct{}),
		traffic:       newTrafficMeter(),
	}
}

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

func (r *dataPlane) recordAttachOffer(offer protocol.AttachOfferPayload) {
	r.attachTokens.put(offer.Token, offer.ClientID)
}

// validateAttach consumes the token: a replayed one would let a second party displace
// the exporter's session.
func (r *dataPlane) validateAttach(token string) (string, bool) {
	if token == "" {
		return "", false
	}
	return r.attachTokens.take(token)
}

func (r *dataPlane) recordForwardOffer(offer protocol.ForwardOfferPayload) {
	r.forwardTokens.put(offer.Token, forwardToken{
		fromServerID: offer.FromServerID,
		tunnelID:     offer.TunnelID,
		clientID:     offer.ClientID,
		zeroRated:    offer.ZeroRated,
	})
}

// validateForward checks the tunnel against the token, so a peer holding a token for
// one tunnel cannot reach another. The token is kept until expiry because one forwarded
// session may carry several streams.
func (r *dataPlane) validateForward(token, tunnelID string) (forwardToken, bool) {
	if token == "" {
		return forwardToken{}, false
	}
	tk, ok := r.forwardTokens.get(token)
	if !ok || tk.tunnelID != tunnelID {
		return forwardToken{}, false
	}
	return tk, true
}

// start opens the tunnel listeners and returns the endpoints to advertise.
func (r *dataPlane) start(cfg tunnelnet.Config) (*tunnelnet.Listeners, error) {
	// Forwarding dials peers with this set even when the WebRTC listener is closed.
	if err := transport.ValidateICEBind(cfg.WebRTCPeerBind); err != nil {
		return nil, fmt.Errorf("webrtc peer bind: %w", err)
	}
	lns, err := tunnelnet.Open(cfg)
	if err != nil {
		return nil, err
	}
	r.tunnelnet = lns
	// Forwarding dials peers with the listeners' signaling channel and ICE configuration.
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

// activeStreams is what a draining server waits on.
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

func (r *dataPlane) acceptSessions(ln transport.Listener) {
	for {
		sess, err := ln.Accept()
		if err != nil {
			return
		}
		go r.serveSession(sess)
	}
}

// serveSession dispatches on the session's first stream. An attaching exporter's
// session stays open after that stream ends, for the server to open streams down it.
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

	// A forwarded session is a consumer's session that crossed one server, so both share
	// this loop.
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

// serveAttach blocks for the session's lifetime, so the registration is removed as soon
// as the exporter goes away.
func (r *dataPlane) serveAttach(sess transport.Session, stream net.Conn, hello protocol.StreamHello) {
	// The client id comes from the tower via the token, never from the hello. The server's
	// address is public, so a self-asserted id would let anyone receive an exporter's
	// consumers.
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
	// A reconnecting exporter replaces its previous session.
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

	// The exporter opens no further streams, so this blocks until the session drops.
	for {
		held, err := sess.Accept()
		if err != nil {
			return
		}
		// Close unexpected streams so a protocol mistake is visible to the exporter.
		_ = held.Close()
	}
}

func (r *dataPlane) recordOffer(offer protocol.BrokerOfferPayload) {
	r.tickets.put(offer.Ticket, sessionTicket{
		sessionID: offer.SessionID,
		tunnelID:  offer.TunnelID,
		clientID:  offer.ClientID,
		forward:   offer.Forward,

		trustOrigin: offer.TrustOrigin,
		zeroRated:   offer.ZeroRated,
	})
}

func (r *dataPlane) validate(ticket, tunnelID string) (sessionTicket, bool) {
	tk, ok := r.tickets.get(ticket)
	if !ok || tk.tunnelID != tunnelID {
		return sessionTicket{}, false
	}
	// The ticket is kept until expiry so one brokered session may carry several streams.
	return tk, true
}

func (r *dataPlane) heldSession(clientID string) (transport.Session, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	sess, ok := r.exports[clientID]
	return sess, ok
}

func (r *dataPlane) serveInboundStream(ctx context.Context, stream net.Conn) {
	hello, err := transport.ReadStreamHello(stream)
	if err != nil {
		_ = stream.Close()
		return
	}
	r.serveInbound(ctx, stream, hello)
}

func (r *dataPlane) serveInbound(ctx context.Context, stream net.Conn, hello protocol.StreamHello) {
	defer stream.Close()
	r.active.Add(1)
	defer r.active.Add(-1)

	// A consumer's addresses are taken from its connection here and carried onward. A
	// forwarded stream already carries them from the server the consumer dialed.
	var origin streamOrigin
	if hello.Kind != protocol.StreamKindForward {
		origin = r.consumerOrigin(stream, hello)
		// Traffic is billed by session, so the session is the ticket's, not the consumer's word.
		if tk, ok := r.validate(hello.Ticket, hello.TunnelID); ok {
			hello.SessionID = tk.sessionID
		}
		hello.SrcAddr, hello.DstAddr = addrString(origin.src), addrString(origin.dst)
	}

	remote, leg, ls, err := r.route(ctx, hello)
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
	// A refused stream carried no tunnel bytes, so metering starts after the ack.
	meter := r.traffic.open(hello, leg, origin, ls.zeroRated)
	defer meter.close()
	ls.inbound, ls.remote = stream, remote
	r.mu.Lock()
	r.live[&ls] = struct{}{}
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.live, &ls)
		r.mu.Unlock()
	}()
	bridge(stream, remote, meter)
}

// cutRelay ends the relayed path for the named exporting clients: their tickets and
// forward tokens are forgotten, so a consumer must ask the tower again, and their
// streams are closed. Zero-rated ones are left alone: the owner is not billed for them,
// so running out of budget does not end them. The exporters stay attached. A stream being set up as this runs
// can survive it; the tower cuts again while such a stream reports traffic.
func (r *dataPlane) cutRelay(cut protocol.RelayCutPayload) {
	ids := make(map[string]bool, len(cut.ClientIDs))
	for _, id := range cut.ClientIDs {
		ids[id] = true
	}
	r.tickets.deleteIf(func(t sessionTicket) bool { return ids[t.clientID] && !t.zeroRated })
	r.forwardTokens.deleteIf(func(t forwardToken) bool { return ids[t.clientID] && !t.zeroRated })

	r.mu.Lock()
	var closing []*liveStream
	for ls := range r.live {
		if ids[ls.clientID] && !ls.zeroRated {
			closing = append(closing, ls)
		}
	}
	r.mu.Unlock()
	// Off the tower connection's read loop: closing a stream whose peer has stalled
	// can wait out the transport's write timeout.
	for _, ls := range closing {
		go func() {
			_ = ls.inbound.Close()
			_ = ls.remote.Close()
		}()
	}
	if len(closing) > 0 {
		logs.Warnf("cut %d relayed stream(s): the tower ended the relayed path for their exporting client", len(closing))
	}
}

// consumerOrigin is the connection's own addresses, unless the tower trusted this
// consumer (a front proxy) to name the end user it connects for.
func (r *dataPlane) consumerOrigin(stream net.Conn, hello protocol.StreamHello) streamOrigin {
	origin := originOf(stream)
	tk, ok := r.validate(hello.Ticket, hello.TunnelID)
	if !ok || !tk.trustOrigin {
		return origin
	}
	if src, err := netip.ParseAddrPort(hello.SrcAddr); err == nil {
		origin.src = src
		// The proxy's own address is not where the user connected, so take its word or nothing.
		origin.dst = netip.AddrPort{}
		if dst, err := netip.ParseAddrPort(hello.DstAddr); err == nil {
			origin.dst = dst
		}
	}
	return origin
}

// route authorizes an inbound stream and returns the far end plus the client leg this
// server carries, for traffic accounting. A consumer presents its tower-minted ticket. A
// peer server presents a forward token, because it cannot check the ticket it carries.
// The liveStream returned names the exporting client and the rating, for cutRelay.
func (r *dataPlane) route(ctx context.Context, hello protocol.StreamHello) (net.Conn, protocol.TrafficLeg, liveStream, error) {
	if hello.Kind == protocol.StreamKindForward {
		remote, tk, err := r.routeForwarded(ctx, hello)
		return remote, protocol.TrafficLegExporter, liveStream{clientID: tk.clientID, zeroRated: tk.zeroRated}, err
	}

	tk, ok := r.validate(hello.Ticket, hello.TunnelID)
	if !ok {
		return nil, "", liveStream{}, fmt.Errorf("invalid ticket")
	}
	ls := liveStream{clientID: tk.clientID, zeroRated: tk.zeroRated}
	// The exporter holds its session on another server.
	if tk.forward != nil {
		remote, err := r.forwardToPeer(ctx, hello, *tk.forward)
		return remote, protocol.TrafficLegConsumer, ls, err
	}
	remote, err := r.openToExporter(ctx, hello, tk.clientID)
	return remote, protocol.TrafficLegBoth, ls, err
}

// routeForwarded never forwards again; see maxForwardHops.
func (r *dataPlane) routeForwarded(ctx context.Context, hello protocol.StreamHello) (net.Conn, forwardToken, error) {
	if hello.Hops > maxForwardHops {
		return nil, forwardToken{}, fmt.Errorf("forwarded stream exceeded the %d-hop limit", maxForwardHops)
	}
	tk, ok := r.validateForward(hello.ForwardToken, hello.TunnelID)
	if !ok {
		return nil, forwardToken{}, fmt.Errorf("invalid forward token")
	}
	remote, err := r.openToExporter(ctx, hello, tk.clientID)
	return remote, tk, err
}

// openToExporter re-presents the consumer's ticket, because the exporter validates
// against the offer the tower pushed it.
func (r *dataPlane) openToExporter(ctx context.Context, hello protocol.StreamHello, clientID string) (net.Conn, error) {
	sess, ok := r.heldSession(clientID)
	if !ok {
		return nil, fmt.Errorf("exporting client is not attached to this server")
	}

	ctx, cancel := context.WithTimeout(ctx, openStreamTimeout)
	defer cancel()

	// The stream goes down the session the exporter dialed; nothing dials the exporter.
	remote, err := sess.Open(ctx)
	if err != nil {
		return nil, fmt.Errorf("open stream to the exporting client: %w", err)
	}
	// The exporter authorizes by tunnel, so the forward kind and token stop here.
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

// forwardToPeer performs the route the tower resolved: the tower named the peer, chose
// the transport and minted the token. A server's public address alone is therefore not
// enough to insert it into another server's tunnels.
func (r *dataPlane) forwardToPeer(ctx context.Context, hello protocol.StreamHello, fwd protocol.ForwardInstruction) (net.Conn, error) {
	// The tower only sets Forward when the exporter is elsewhere, so this guards against a
	// stale or wrong instruction.
	if own := r.ownID(); own != "" && fwd.ServerID == own {
		return nil, fmt.Errorf("refusing to forward a session to this same server")
	}
	if hello.Hops >= maxForwardHops {
		return nil, fmt.Errorf("session already took %d server hops, at the limit of %d",
			hello.Hops, maxForwardHops)
	}

	sess, err := r.peerSession(ctx, fwd.Endpoint)
	if err != nil {
		// Name the peer: the consumer was brokered to this server and knows nothing about it.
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

	// The consumer's ticket travels unchanged to the exporter. The forward token and hop
	// count are for the peer.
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

// peerSession caches the session so forwarded streams share one connection instead of
// each paying a transport handshake.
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
	// The signaler is passed because a WebRTC peer is reached by signaling, not by address.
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
	// Another forward may have raced this dial; share the existing session.
	if existing, ok := r.peers[key]; ok {
		r.mu.Unlock()
		_ = sess.Close()
		return existing, nil
	}
	r.peers[key] = sess
	r.mu.Unlock()
	return sess, nil
}

func (r *dataPlane) dropPeer(ep protocol.Endpoint) {
	key := ep.Transport + "|" + ep.Address
	r.mu.Lock()
	if sess, ok := r.peers[key]; ok {
		delete(r.peers, key)
		_ = sess.Close()
	}
	r.mu.Unlock()
}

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
