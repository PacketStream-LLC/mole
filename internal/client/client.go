// Package client implements the mole client agent: the single edge role. A client
// signs in to the tower, MAY export local services as tunnels, and can connect to
// tunnels it owns (consumption is provided by pkg/molesdk).
//
// A client NEVER LISTENS. It has no listen address and no configuration that would
// give it one, because an edge agent -- behind NAT, in a container, on a laptop -- has
// no port anyone could reach. Everything is a dial OUT:
//
//   - to the tower, for its RPC/signaling channel;
//   - to a server, holding that session open so the server can open streams back
//     down it whenever a consumer arrives (the always-available path);
//   - and, for a tunnel in "direct" mode, out to the tower's signaling channel so ICE
//     can negotiate a peer-to-peer path with the consumer, leaving the server out of
//     the byte path.
//
// The tower never carries tunnel bytes in either case.
package client

import (
	"context"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/PacketStream-LLC/mole/internal/agent"
	"github.com/PacketStream-LLC/mole/internal/logs"
	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/towerclient"
	"github.com/PacketStream-LLC/mole/internal/transport"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
)

// Client is a running client agent that exports tunnels.
type Client struct {
	cfg       config.ClientConfig
	authorize auth.AuthorizeHook

	agent *agent.Agent
	rest  *towerclient.REST
	id    string

	// tunnelTargets maps tunnel_id -> local target address. It is the client's view of
	// the assignment the TOWER holds, replaced wholesale when that changes.
	//
	// Guarded by targetMu because the tower may push a new assignment at any time
	// while inbound streams are being authorized against it.
	targetMu      sync.RWMutex
	tunnelTargets map[string]string
	// tunnelProxyProtocol maps tunnel_id -> the PROXY protocol version its target is
	// sent, for the tunnels that have one. Replaced with tunnelTargets.
	tunnelProxyProtocol map[string]protocol.ProxyProtocolVersion
	// attached is the server id this client currently holds a session to, or empty.
	// Guarded by targetMu alongside the targets, since a pushed assignment reads both.
	attached        string
	attachedSession transport.Session
	// attachedDetach is closed when the tower evicts this client from the server it is
	// attached to, telling the attach loop to move without dropping the session.
	attachedDetach chan struct{}
	// moveTo is the server the tower asked this client to move to when it evicted it,
	// taken by the next attach. Empty lets the client pick for itself.
	moveTo string
	// attachSeq advances each time the tower confirms an attachment, which is what an
	// evicted session waits on before letting go: until then the tower may still be
	// brokering this client's tunnels to the old server.
	attachSeq atomic.Uint64

	// tickets guards brokered sessions awaiting an inbound stream.
	ticketMu sync.Mutex
	tickets  map[string]ticket // ticket -> session info

	// exportNudge asks the export directory to reconcile now rather than at its next
	// tick, so a tunnel this client just learned about gets a socket immediately.
	//
	// Buffered and dropped when full: it carries no information beyond "something
	// changed", so a pending nudge already says everything a second one would.
	exportNudge chan struct{}
	// exportInterval overrides the export directory's reconcile interval. Tests set it
	// to observe a reconcile without waiting out the production interval.
	exportInterval time.Duration

	// p2p answers peer-to-peer (WebRTC) offers for "direct" tunnels. It binds no
	// port and holds no address: it watches the signaling channel. Nil when WebRTC
	// is disabled or could not open, in which case those tunnels fall back to the
	// server.
	p2p transport.Listener
}

type ticket struct {
	sessionID string
	tunnelID  string
	expires   time.Time
	// trustOrigin lets the consumer's hello name the end user; see
	// protocol.BrokerOfferPayload.TrustOrigin.
	trustOrigin bool
}

// attachAuthTimeout bounds waiting for the tower to authorize an attachment. The tower
// itself waits for the server to acknowledge, so this has to exceed that; exceeding it
// means the tower or the server is wedged, and retrying is the right answer.
const attachAuthTimeout = 30 * time.Second

// New creates an exporting client from config, authorizing tower requests with a
// static bearer token. Use NewWithAuthorizer to supply deployment-specific auth.
func New(cfg config.ClientConfig) *Client {
	return NewWithAuthorizer(cfg, auth.BearerAuthorizer(cfg.Token))
}

// NewWithAuthorizer creates an exporting client that authorizes every tower
// request via the given hook.
func NewWithAuthorizer(cfg config.ClientConfig, authorize auth.AuthorizeHook) *Client {
	return &Client{
		cfg:           cfg,
		authorize:     authorize,
		rest:          towerclient.NewREST(cfg.TowerURL, authorize),
		tunnelTargets: make(map[string]string),
		tickets:       make(map[string]ticket),
		exportNudge:   make(chan struct{}, 1),
	}
}

// Run registers the client, connects its RPC channel, attaches to a server and blocks
// until ctx is cancelled.
//
// Note what is absent: nothing binds a port. Every step here is an outbound dial.
func (c *Client) Run(ctx context.Context) error {
	// 1. Register to obtain this agent's id. Signaling addresses this client BY that
	// id, so it has to exist before anything can negotiate.
	if err := c.register(ctx); err != nil {
		return err
	}
	defer c.agent.Close()
	// A clean shutdown is the only kind that can announce anything, and it can arrive
	// at any step from here on -- including while the RPC is still opening. An
	// ephemeral client removes its own row then. A dropped RPC with ctx still live is
	// most likely the tower deleting this client, so asking again would only 404.
	defer func() {
		if ctx.Err() != nil {
			c.deleteIfEphemeral()
		}
	}()

	// 2. Start answering peer-to-peer offers, if enabled. This happens BEFORE the hello
	// so the capability can be reported in it: the tower needs to know whether a
	// "direct" session can be brokered here at all, and brokering one to a client that
	// will not answer costs the consumer a full ICE timeout before it falls back.
	//
	// It binds nothing. Failure only costs the optimization, so it is not fatal --
	// those tunnels are still served over the server.
	peerToPeer := false
	if !c.cfg.DisableWebRTC {
		peerToPeer = c.serveP2P(ctx) == nil
	}

	// 3. Open the RPC channel. A client reports no endpoints -- it has no address --
	// but does report what it can dial and whether it answers peer-to-peer offers.
	// Signaling rides this socket, so it only starts carrying messages once Open
	// returns. The listener above is already watching its subscription and picks up
	// offers as soon as they can arrive.
	if err := c.agent.Open(ctx, towerclient.HelloInfo{PeerToPeer: peerToPeer}, c.pushHandlers()); err != nil {
		return err
	}

	// 4. Dial a server and hold that session open, serving the streams it opens back
	// down. This is what makes the tunnel reachable at all, so it runs for the
	// client's whole lifetime and reconnects on its own.
	go c.serveServer(ctx)

	// 5. If configured, maintain the export directory: one Unix socket per tunnel this
	// client can REACH, which is how other tunnels are consumed from this machine. It
	// is the daemon's job because the socket has to outlive any single command; see
	// export.go.
	if c.cfg.ExportsEnabled() {
		go c.runAutoExport(ctx)
	}

	// 6. Run until the context ends, reconnecting whenever the RPC drops.
	//
	// A tower restarting for a deploy drops every client at once, and the session to
	// the server, the tunnels and the export directory all outlive that, so only the
	// channel is reopened. A deleted client is told apart by the tower refusing its id
	// on the way back in: then the run ends, so an operator's delete still stops it
	// rather than leaving it to carry on against an identity that no longer exists.
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-c.agent.Closed():
		}
		if ctx.Err() != nil {
			return nil
		}
		logs.Warnf("lost the tower; reconnecting as %s", c.id)
		if err := c.agent.Reconnect(ctx); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("rpc connection closed: %w", err)
		}
		// The registration brought back the current assignment, and a restarted tower
		// has lost which server holds this client's session until it is told again.
		c.replaceTargets(c.agent.Assignment())
		if srv := c.attachedServer(); srv != "" {
			if err := c.attach(srv); err != nil {
				logs.Warnf("could not report the attachment to server %s again: %v", srv, err)
			}
		}
		logs.Warnf("reconnected to the tower as %s", c.id)
	}
}

// deleteIfEphemeral removes this client's own identity, for a client that is not coming
// back.
//
// It runs on a fresh context: the one that ended is cancelled, and a cancelled context
// cannot carry the request that does the cleaning up.
//
// Failure is reported and not returned. The process is stopping either way, and a row
// left behind is untidy rather than broken -- whereas a non-zero exit for it would make
// a container that shut down correctly look like it had failed.
func (c *Client) deleteIfEphemeral() {
	if !c.cfg.Ephemeral || c.id == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), ephemeralDeleteTimeout)
	defer cancel()

	if err := c.rest.DeleteClient(ctx, c.id); err != nil {
		logs.Errorf("could not remove this ephemeral client (%s) from the tower, so its "+
			"row will remain: %v", c.id, err)
		return
	}
	logs.Debugf("removed this ephemeral client (%s) from the tower", c.id)
}

// ephemeralDeleteTimeout bounds the shutdown attempt to remove this client's own row.
// Short on purpose: a slow or unreachable tower must not hold up an exit, and the row
// being left behind is the lesser problem.
const ephemeralDeleteTimeout = 5 * time.Second

// register signs in through the shared agent core, which recovers from a stored id
// the tower no longer honours by asking for a fresh one. The tunnels assigned to the
// OLD id are not inherited: an operator deleted that client, and silently adopting
// another identity's assignment would be worse.
//
// The targets come from the TOWER's answer. It is the single source of truth for
// which tunnels this client serves and where each points.
func (c *Client) register(ctx context.Context) error {
	a, err := agent.Register(ctx, agent.Config{
		TowerURL:   c.cfg.TowerURL,
		Authorize:  c.authorize,
		Role:       protocol.RoleClient,
		Name:       c.cfg.Name,
		StateFile:  c.cfg.StateFile,
		Ephemeral:  c.cfg.Ephemeral,
		ICEServers: c.cfg.ICEServers,
	})
	if err != nil {
		return err
	}
	c.agent = a
	c.id = a.ID()
	c.replaceTargets(a.Assignment())
	return nil
}

func (c *Client) replaceTargets(tunnels []protocol.TunnelAssignment) {
	targets := make(map[string]string, len(tunnels))
	proxy := make(map[string]protocol.ProxyProtocolVersion)
	for _, t := range tunnels {
		targets[t.ID] = t.Target
		if t.ProxyProtocol != protocol.ProxyProtocolNone {
			proxy[t.ID] = t.ProxyProtocol
		}
	}
	c.targetMu.Lock()
	c.tunnelTargets = targets
	c.tunnelProxyProtocol = proxy
	c.targetMu.Unlock()
}

// requestAttach asks the tower to authorize attaching to a server, returning the
// one-time token to present on the attach handshake.
func (c *Client) requestAttach(ctx context.Context, serverID string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, attachAuthTimeout)
	defer cancel()

	resp, err := agent.Request[protocol.AttachResponsePayload](ctx, c.agent, protocol.MsgAttachRequest,
		protocol.AttachRequestPayload{ServerID: serverID})
	if err != nil {
		return "", fmt.Errorf("tower denied the attachment: %w", err)
	}
	if resp.Token == "" {
		return "", fmt.Errorf("tower returned no attach token")
	}
	return resp.Token, nil
}

// attach tells the tower which server this client is holding an open session to, so
// consumers can be brokered to that server. An empty serverID withdraws it.
//
// This replaces advertising an endpoint. There is no address to advertise: what makes
// the client reachable is the session it dialed and is holding, and the server on the
// far end of it.
func (c *Client) attach(serverID string) error {
	return c.agent.Send(protocol.MsgAttach, protocol.AttachPayload{
		ServerID: serverID,
		Tunnels:  c.tunnelIDs(),
	})
}

// tunnelIDs lists the tunnels this client serves.
func (c *Client) tunnelIDs() []string {
	c.targetMu.RLock()
	defer c.targetMu.RUnlock()
	out := make([]string, 0, len(c.tunnelTargets))
	for id := range c.tunnelTargets {
		out = append(out, id)
	}
	return out
}

// targetFor returns the local address a tunnel points at.
func (c *Client) targetFor(tunnelID string) (string, bool) {
	c.targetMu.RLock()
	defer c.targetMu.RUnlock()
	target, ok := c.tunnelTargets[tunnelID]
	return target, ok
}

// proxyProtocolFor returns the PROXY protocol version a tunnel's target is sent, or
// empty for none.
func (c *Client) proxyProtocolFor(tunnelID string) protocol.ProxyProtocolVersion {
	c.targetMu.RLock()
	defer c.targetMu.RUnlock()
	return c.tunnelProxyProtocol[tunnelID]
}

// attachedServer returns the server holding this client's session, or empty.
func (c *Client) attachedServer() string {
	c.targetMu.RLock()
	defer c.targetMu.RUnlock()
	return c.attached
}

// pushHandlers routes tower-pushed RPC messages.
//
// A broker offer reaches this client only for a peer-to-peer session, where it is the
// side that answers. Relayed sessions are offered to the SERVER instead, and arrive
// here as a plain stream on the held session -- which is why recording the ticket is
// all this has to do in either case. The RPC layer acknowledges the offer once the
// handler returns, so the ticket is recorded before the tower releases the consumer.
func (c *Client) pushHandlers() towerclient.Handlers {
	h := towerclient.Handlers{}
	towerclient.On(h, protocol.MsgBrokerOffer, c.recordTicket)
	towerclient.On(h, protocol.MsgAssignment, func(a protocol.AssignmentPayload) { c.applyAssignment(a.Tunnels) })
	towerclient.On(h, protocol.MsgServerEvict, func(e protocol.ServerEvictPayload) { c.evictServer(e.ServerID, e.Target) })
	return h
}

func (c *Client) recordTicket(offer protocol.BrokerOfferPayload) {
	c.ticketMu.Lock()
	c.tickets[offer.Ticket] = ticket{
		sessionID: offer.SessionID,
		tunnelID:  offer.TunnelID,
		expires:   time.Now().Add(60 * time.Second),

		trustOrigin: offer.TrustOrigin,
	}
	c.ticketMu.Unlock()
}

func (c *Client) setAttachedSession(serverID string, session transport.Session, detach chan struct{}) {
	c.targetMu.Lock()
	c.attached = serverID
	c.attachedSession = session
	c.attachedDetach = detach
	c.targetMu.Unlock()
}

func (c *Client) clearAttachedSession(session transport.Session) {
	c.targetMu.Lock()
	if c.attachedSession == session {
		c.attached = ""
		c.attachedSession = nil
		c.attachedDetach = nil
	}
	c.targetMu.Unlock()
}

// evictServer moves this client off a server: one being taken out of service, or one
// carrying more than its share while target, a less loaded server, carries less.
//
// It does not close the session. The attach loop re-attaches elsewhere first and only
// then lets the old session go, and even then leaves it open: streams already flowing
// through it finish, and the server closes it once it has drained. Closing here would
// cut those streams and leave the tunnel unbrokerable until the new attachment landed.
func (c *Client) evictServer(serverID, target string) {
	c.targetMu.Lock()
	defer c.targetMu.Unlock()
	if c.attached != serverID || c.attachedDetach == nil {
		return
	}
	c.moveTo = target
	if target != "" {
		logs.Debugf("the tower moves this client from server %s to %s", serverID, target)
	} else {
		logs.Debugf("the tower moves this client off server %s", serverID)
	}
	close(c.attachedDetach)
	c.attachedDetach = nil
}

// takeMoveTo returns and clears the server the tower last asked this client to move to.
func (c *Client) takeMoveTo() string {
	c.targetMu.Lock()
	defer c.targetMu.Unlock()
	target := c.moveTo
	c.moveTo = ""
	return target
}

// applyAssignment replaces this client's served tunnels with the tower's.
//
// Wholesale, not merged: the tower is the single source of truth, so the set it sends
// IS the set to serve. Merging would let a tunnel the tower no longer holds keep
// serving here, which is the divergence this design exists to avoid.
//
// The client re-attaches afterwards so the server it holds a session to learns the new
// tunnel list; without that a freshly defined tunnel exists everywhere except in the
// path that could carry it.
func (c *Client) applyAssignment(tunnels []protocol.TunnelAssignment) {
	c.replaceTargets(tunnels)

	// Re-announce to whichever server is holding this client's session. An error is
	// not actionable here: the attach loop reconnects on its own, and the next
	// registration carries the same assignment.
	if serverID := c.attachedServer(); serverID != "" {
		_ = c.attach(serverID)
	}

	// The set of tunnels changed, which is the one thing the export directory is
	// reconciling against, so act on it now instead of at the next tick.
	c.nudgeExport()
}

// nudgeExport asks the export directory to reconcile, without blocking if one is
// already pending.
func (c *Client) nudgeExport() {
	select {
	case c.exportNudge <- struct{}{}:
	default:
	}
}

// authorizeStream decides whether to serve an inbound stream, returning the local
// target.
//
// Who checked the ticket depends on which path the stream arrived over, so this cannot
// be one rule:
//
//   - relayed: the tower pushed its offer to the SERVER, which validated the ticket
//     before opening this stream. The exporting client never received that offer, so it
//     has no ticket to compare against and requiring one would reject every relayed
//     stream. What it authorizes instead is the tunnel: the stream arrived on a session
//     this client dialed and holds to a server the tower named, and it will only ever
//     serve a tunnel it actually exports.
//   - peer-to-peer: the tower pushed the offer to THIS client, so it holds the ticket
//     and checks it. There is no server in between to have done it.
func (c *Client) authorizeStream(hello protocol.StreamHello, relayed bool) (string, bool) {
	if !relayed {
		return c.validateTicket(hello.Ticket, hello.TunnelID)
	}
	return c.targetFor(hello.TunnelID)
}

// ticketTrustsOrigin reports whether a ticket lets its consumer name the end user.
func (c *Client) ticketTrustsOrigin(t string) bool {
	c.ticketMu.Lock()
	defer c.ticketMu.Unlock()
	return c.tickets[t].trustOrigin
}

// validateTicket consumes a ticket for a tunnel, returning the local target.
func (c *Client) validateTicket(t, tunnelID string) (string, bool) {
	c.ticketMu.Lock()
	defer c.ticketMu.Unlock()
	tk, ok := c.tickets[t]
	if !ok || tk.tunnelID != tunnelID || time.Now().After(tk.expires) {
		return "", false
	}
	// Tickets are single-use across sessions but a session may open multiple
	// streams, so we keep it until expiry rather than deleting on first use.
	return c.targetFor(tunnelID)
}

// dialLocal connects to the client-local service for a tunnel.
func dialLocal(target string) (net.Conn, error) {
	return net.DialTimeout("tcp", target, 10*time.Second)
}
