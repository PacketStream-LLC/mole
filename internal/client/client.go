// Package client implements the mole client agent, the edge role. A client signs in to
// the tower and may export local services as tunnels. It never listens: it dials the
// tower and a server, and answers peer-to-peer offers for tunnels in "direct" mode.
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

	// tunnelTargets maps tunnel_id -> local target address. It mirrors the assignment the
	// tower holds and is replaced wholesale when that changes. The tower may push a new
	// assignment while inbound streams are being authorized, hence targetMu.
	targetMu      sync.RWMutex
	tunnelTargets map[string]string
	// tunnelProxyProtocol maps tunnel_id -> the PROXY protocol version its target is sent,
	// for the tunnels that have one.
	tunnelProxyProtocol map[string]protocol.ProxyProtocolVersion
	// tunnelUDP holds the tunnels whose target takes datagrams.
	tunnelUDP map[string]bool
	// attached is the server id this client holds a session to, or empty.
	attached        string
	attachedSession transport.Session
	// attachedDetach is closed when the tower evicts this client from its server, telling
	// the attach loop to move without dropping the session.
	attachedDetach chan struct{}
	// moveTo is the server the tower asked this client to move to. Empty lets the client
	// pick for itself.
	moveTo string
	// attachSeq advances each time the tower confirms an attachment. An evicted session
	// waits on it before letting go, because until then the tower may still broker this
	// client's tunnels to the old server.
	attachSeq atomic.Uint64

	// ticketMu guards brokered sessions awaiting an inbound stream.
	ticketMu sync.Mutex
	tickets  map[string]ticket // ticket -> session info

	// exportNudge asks the export directory to reconcile now instead of at its next tick.
	// It is buffered and a send is dropped when full, since one pending nudge is enough.
	exportNudge chan struct{}
	// exportInterval overrides the export directory's reconcile interval, for tests.
	exportInterval time.Duration

	// relayed and direct count what was served through a server and peer to peer.
	relayed, direct pathCounters
	// p2pTraffic counts the peer-to-peer part per session, for the report to the tower.
	// Nil when the report is turned off.
	p2pTraffic *p2pMeter
	// trafficInterval overrides how often that report is sent, for tests.
	trafficInterval time.Duration
	// trafficRefused is set once the tower turned a report down as an older tower does.
	trafficRefused atomic.Bool

	// p2p answers peer-to-peer (WebRTC) offers for "direct" tunnels over the signaling
	// channel. Nil when WebRTC is disabled or could not open; those tunnels then use the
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

// attachAuthTimeout has to exceed the tower's own wait for the server to acknowledge
// an attachment.
const attachAuthTimeout = 30 * time.Second

// New creates an exporting client from config, authorizing tower requests with a
// static bearer token. Use NewWithAuthorizer to supply deployment-specific auth.
func New(cfg config.ClientConfig) *Client {
	return NewWithAuthorizer(cfg, auth.BearerAuthorizer(cfg.Token))
}

// NewWithAuthorizer creates an exporting client that authorizes every tower
// request via the given hook.
func NewWithAuthorizer(cfg config.ClientConfig, authorize auth.AuthorizeHook) *Client {
	c := &Client{
		cfg:           cfg,
		authorize:     authorize,
		rest:          towerclient.NewREST(cfg.TowerURL, authorize),
		tunnelTargets: make(map[string]string),
		tickets:       make(map[string]ticket),
		exportNudge:   make(chan struct{}, 1),
	}
	if !cfg.DisableTrafficReport {
		c.p2pTraffic = newP2PMeter()
	}
	return c
}

// Run registers the client, connects its RPC channel, attaches to a server and blocks
// until ctx is cancelled.
func (c *Client) Run(ctx context.Context) error {
	// Signaling addresses this client by its id, so register before anything negotiates.
	if err := c.register(ctx); err != nil {
		return err
	}
	defer c.agent.Close()
	// An ephemeral client removes its own row on a clean shutdown, which can arrive at any
	// step from here on. A dropped RPC with ctx still live most likely means the tower
	// deleted this client, so the delete is skipped then.
	defer func() {
		if ctx.Err() != nil {
			c.deleteIfEphemeral()
		}
	}()

	// Start the peer-to-peer listener before the hello so the capability is reported in
	// it. Brokering a "direct" session to a client that will not answer costs the consumer
	// a full ICE timeout. Failure is not fatal: those tunnels are served over the server.
	peerToPeer := false
	if !c.cfg.DisableWebRTC {
		peerToPeer = c.serveP2P(ctx) == nil
	}

	// A client reports no endpoints, only what it can dial and whether it answers
	// peer-to-peer offers. Signaling rides this socket.
	if err := c.agent.Open(ctx, towerclient.HelloInfo{PeerToPeer: peerToPeer}, c.pushHandlers()); err != nil {
		return err
	}

	if c.p2pTraffic != nil {
		reporter := agent.NewTrafficReporter(c.p2pTraffic.collect, c.sendTrafficReport)
		interval := time.Duration(config.DefaultTrafficReport)
		if c.trafficInterval > 0 {
			interval = c.trafficInterval
		}
		go reporter.Run(ctx, interval)
		// The last report goes out while the RPC channel is still open.
		defer func() {
			flushCtx, cancel := context.WithTimeout(context.Background(), ephemeralDeleteTimeout)
			defer cancel()
			reporter.Flush(flushCtx)
		}()
	}

	// Hold a session to a server for the client's whole lifetime. The server opens streams
	// back down it, which is what makes the tunnels reachable.
	go c.serveServer(ctx)

	// The export directory holds one Unix socket per tunnel this client can reach. The
	// daemon maintains it because a socket has to outlive any single command.
	if c.cfg.ExportsEnabled() {
		go c.runAutoExport(ctx)
	}

	// Reopen the RPC channel whenever it drops. The server session, the tunnels and the
	// export directory outlive a tower restart. A deleted client has its id refused on the
	// way back in, and the run ends.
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
		// It may be a newer tower than the one that refused the reports.
		c.trafficRefused.Store(false)
		// A restarted tower has lost which server holds this client's session.
		c.replaceTargets(c.agent.Assignment())
		if srv := c.attachedServer(); srv != "" {
			if err := c.attach(srv); err != nil {
				logs.Warnf("could not report the attachment to server %s again: %v", srv, err)
			}
		}
		logs.Warnf("reconnected to the tower as %s", c.id)
	}
}

// deleteIfEphemeral removes this client's own row on shutdown. It uses a fresh context
// because the run's is already cancelled. Failure is logged and not returned, so a
// leftover row does not turn a clean exit into a non-zero one.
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

// ephemeralDeleteTimeout is short so a slow or unreachable tower does not hold up an
// exit.
const ephemeralDeleteTimeout = 5 * time.Second

// register signs in through the shared agent core. When the tower no longer honours
// the stored id it issues a fresh one, and the tunnels of the old id are not inherited.
// The targets come from the tower's answer.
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
	udp := make(map[string]bool)
	c.targetMu.Lock()
	defer c.targetMu.Unlock()
	for _, t := range tunnels {
		targets[t.ID] = t.Target
		if t.ProxyProtocol != protocol.ProxyProtocolNone {
			proxy[t.ID] = t.ProxyProtocol
		}
		// It never changes, and an older tower of the same deployment does not send it.
		if t.Protocol == protocol.ProtocolUDP || c.tunnelUDP[t.ID] {
			udp[t.ID] = true
		}
	}
	c.tunnelTargets = targets
	c.tunnelProxyProtocol = proxy
	c.tunnelUDP = udp
}

// requestAttach asks the tower to authorize attaching to a server and returns the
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

// attach tells the tower which server this client holds a session to, so consumers
// can be brokered to that server. An empty serverID withdraws it.
func (c *Client) attach(serverID string) error {
	return c.agent.Send(protocol.MsgAttach, protocol.AttachPayload{
		ServerID: serverID,
		Tunnels:  c.tunnelIDs(),
	})
}

func (c *Client) tunnelIDs() []string {
	c.targetMu.RLock()
	defer c.targetMu.RUnlock()
	out := make([]string, 0, len(c.tunnelTargets))
	for id := range c.tunnelTargets {
		out = append(out, id)
	}
	return out
}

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

func (c *Client) isUDP(tunnelID string) bool {
	c.targetMu.RLock()
	defer c.targetMu.RUnlock()
	return c.tunnelUDP[tunnelID]
}

func (c *Client) attachedServer() string {
	c.targetMu.RLock()
	defer c.targetMu.RUnlock()
	return c.attached
}

// pushHandlers routes tower-pushed RPC messages. A broker offer arrives here only for
// a peer-to-peer session; relayed sessions are offered to the server. The RPC layer
// acknowledges the offer once the handler returns, so the ticket is recorded before
// the tower releases the consumer.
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

// evictServer moves this client off a server that is draining or overloaded, to target
// when one is named. It does not close the session: the attach loop re-attaches
// elsewhere first, streams already flowing finish, and the server closes the session
// once it has drained.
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

// takeMoveTo returns and clears moveTo.
func (c *Client) takeMoveTo() string {
	c.targetMu.Lock()
	defer c.targetMu.Unlock()
	target := c.moveTo
	c.moveTo = ""
	return target
}

// applyAssignment replaces this client's served tunnels with the tower's. It replaces
// and does not merge, so a tunnel the tower dropped stops being served. It then
// re-attaches so the server holding the session learns the new tunnel list.
func (c *Client) applyAssignment(tunnels []protocol.TunnelAssignment) {
	c.replaceTargets(tunnels)

	// An error is not actionable here: the attach loop reconnects on its own, and the next
	// registration carries the same assignment.
	if serverID := c.attachedServer(); serverID != "" {
		_ = c.attach(serverID)
	}

	c.nudgeExport()
}

func (c *Client) nudgeExport() {
	select {
	case c.exportNudge <- struct{}{}:
	default:
	}
}

// authorizeStream decides whether to serve an inbound stream and returns the local
// target. A relayed stream had its ticket checked by the server, which is the only
// party the tower sent that offer to, so only the tunnel is checked here. A
// peer-to-peer stream has no server in between, so this client checks the ticket.
func (c *Client) authorizeStream(hello protocol.StreamHello, relayed bool) (string, bool) {
	if !relayed {
		return c.validateTicket(hello.Ticket, hello.TunnelID)
	}
	return c.targetFor(hello.TunnelID)
}

func (c *Client) ticketTrustsOrigin(t string) bool {
	c.ticketMu.Lock()
	defer c.ticketMu.Unlock()
	return c.tickets[t].trustOrigin
}

func (c *Client) ticketSession(t string) string {
	c.ticketMu.Lock()
	defer c.ticketMu.Unlock()
	return c.tickets[t].sessionID
}

func (c *Client) validateTicket(t, tunnelID string) (string, bool) {
	c.ticketMu.Lock()
	defer c.ticketMu.Unlock()
	tk, ok := c.tickets[t]
	if !ok || tk.tunnelID != tunnelID || time.Now().After(tk.expires) {
		return "", false
	}
	// The ticket is kept until expiry because one session may open several streams.
	return c.targetFor(tunnelID)
}

func dialLocal(network, target string) (net.Conn, error) {
	return net.DialTimeout(network, target, 10*time.Second)
}
