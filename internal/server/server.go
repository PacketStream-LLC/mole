// Package server implements the mole server agent: the only role that listens. Clients
// and consumers dial in and the server bridges their streams, so neither end needs a
// routable address. It registers with an admin token, which lets it reach every owner's
// tunnels, and can auto-export them into a directory as Unix sockets.
package server

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/PacketStream-LLC/mole/internal/agent"
	"github.com/PacketStream-LLC/mole/internal/exportdir"
	"github.com/PacketStream-LLC/mole/internal/logs"
	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/towerclient"
	"github.com/PacketStream-LLC/mole/internal/transport"
	"github.com/PacketStream-LLC/mole/internal/tunnelnet"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
)

// Server is a running server agent.
type Server struct {
	cfg config.ServerConfig
	// authorize, when set, authorizes every tower request instead of the static token.
	authorize auth.AuthorizeHook

	client  *agent.Agent
	data    *dataPlane
	health  health
	traffic *agent.TrafficReporter
}

// New creates a server agent that authorizes tower requests with the configured static
// bearer token.
func New(cfg config.ServerConfig) *Server {
	return &Server{
		cfg:  cfg,
		data: newDataPlane(),
	}
}

// NewWithAuthorizer creates a server agent that authorizes every tower request via the
// given hook, for deployments whose credentials are not a static token.
func NewWithAuthorizer(cfg config.ServerConfig, authorize auth.AuthorizeHook) *Server {
	n := New(cfg)
	n.authorize = authorize
	return n
}

// hello lists what the server can dial. The tower picks the transport one server
// forwards to another over from it, so a server keeping WebRTC away from peers omits it.
func (n *Server) hello() towerclient.HelloInfo {
	dialable := transport.Available()
	if !n.cfg.WebRTCPeerEnabled() {
		dialable = slices.DeleteFunc(dialable, func(name string) bool { return name == transport.NameWebRTC })
	}
	return towerclient.HelloInfo{Transports: dialable}
}

// Run connects the server to the tower and serves the tunnel listener until ctx is
// cancelled. With auto-export enabled it also maintains a directory of UDS exports for
// every reachable tunnel. Registration requires an admin token.
func (n *Server) Run(ctx context.Context) error {
	// Connect before opening listeners: a signaling-based transport advertises this
	// agent's id as its address, and only the tower can issue that id.
	authorize := n.authorize
	if authorize == nil {
		authorize = auth.BearerAuthorizer(n.cfg.Token)
	}
	client, err := agent.Register(ctx, agent.Config{
		TowerURL:   n.cfg.TowerURL,
		Authorize:  authorize,
		Role:       protocol.RoleServer,
		Name:       n.cfg.Name,
		StateFile:  n.cfg.StateFile,
		Ephemeral:  n.cfg.Ephemeral,
		ICEServers: n.cfg.ICEServers,
	})
	if err != nil {
		return fmt.Errorf("connect server: %w", err)
	}
	handlers := towerclient.Handlers{}
	towerclient.On(handlers, protocol.MsgBrokerOffer, n.data.recordOffer)
	towerclient.On(handlers, protocol.MsgAttachOffer, n.data.recordAttachOffer)
	towerclient.On(handlers, protocol.MsgForwardOffer, n.data.recordForwardOffer)
	towerclient.On(handlers, protocol.MsgRelayCut, n.data.cutRelay)
	if err := client.Open(ctx, n.hello(), handlers); err != nil {
		return fmt.Errorf("connect server: %w", err)
	}
	// The data plane needs this server's id to refuse forwarding a session to itself.
	n.data.setServerID(client.ID())

	// The advertised URL names this server, so it reaches this server even when several
	// share the URL behind a load balancer: the one it lands on forwards it.
	advertise := n.cfg.WSAdvertiseURL
	if advertise != "" {
		if advertise, err = withServerID(advertise, client.ID()); err != nil {
			_ = client.Close()
			return fmt.Errorf("websocket advertise URL: %w", err)
		}
	}
	trusted, err := transport.ParseTrustedProxies(n.cfg.TrustedProxies)
	if err != nil {
		_ = client.Close()
		return err
	}
	peers := newPeerRouter(client.ID(), client.REST(), n.cfg.WSProxyProtocol)
	lns, err := n.data.start(tunnelnet.Config{
		WSListen:         n.cfg.WSListen,
		WSAdvertiseURL:   advertise,
		WSHandlers:       map[string]http.Handler{healthPath: &n.health},
		WSDataRouter:     peers.route,
		TCPListen:        n.cfg.TCPListen,
		TCPProxyProtocol: n.cfg.TCPProxyProtocol,
		WSProxyProtocol:  n.cfg.WSProxyProtocol,
		TrustedProxies:   trusted,
		ProxyHeader:      n.cfg.ProxyHeader,
		WebRTCClients:    n.cfg.WebRTCClientEnabled() && n.cfg.IngressAllowed(),
		WebRTCPeers:      n.cfg.WebRTCPeerEnabled(),
		PublicIPOverride: n.cfg.PublicIPOverride,
		Signaler:         client.Signaler(),
		ICEServers:       n.cfg.ICEServers,
		WebRTCClientBind: n.cfg.WebRTC.Client.Bind,
		WebRTCPeerBind:   n.cfg.WebRTC.Peer.Bind,
	})
	if err != nil {
		_ = client.Close()
		return fmt.Errorf("start tunnel listeners: %w", err)
	}
	defer n.data.stop()

	// Until the announce lands the server is connected but not selectable.
	allowIngress := n.cfg.IngressAllowed()
	announce := protocol.AnnouncePayload{
		Endpoints:    ingressEndpoints(lns.Endpoints, allowIngress),
		PeerURL:      n.cfg.PeerURL,
		AllowIngress: &allowIngress,
	}
	if err := client.Send(protocol.MsgAnnounce, announce); err != nil {
		_ = client.Close()
		return fmt.Errorf("announce server endpoints: %w", err)
	}
	n.client = client
	defer client.Close()
	// The tower can now send this server new work.
	n.health.ready.Store(true)

	n.traffic = agent.NewTrafficReporter(n.data.traffic.collect, func(ctx context.Context, report protocol.TrafficReportPayload) error {
		_, err := agent.Request[protocol.TrafficReportAckPayload](ctx, client, protocol.MsgTrafficReport, report)
		return err
	})

	// Rejoin if the tower drops the RPC channel. Exporter sessions and listeners survive a
	// drop, so the server reconnects under the same identity and re-announces. It exits
	// when the tower no longer lists it or the reconnect window ran out, so the supervisor
	// starts a fresh one.
	runCtx, stop := context.WithCancel(context.Background())
	defer stop()
	interval := time.Duration(n.cfg.TrafficReport)
	if interval <= 0 {
		interval = time.Duration(config.DefaultTrafficReport)
	}
	go n.traffic.Run(runCtx, interval)
	go func() {
		for {
			select {
			case <-client.Closed():
			case <-runCtx.Done():
				return
			}
			// A server stopping on purpose is draining; it does not come back.
			if ctx.Err() != nil || runCtx.Err() != nil {
				return
			}
			if !n.rejoin(runCtx, client, handlers, announce) {
				logs.Errorf("lost the tower and could not rejoin it; stopping")
				stop()
				return
			}
		}
	}()
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		select {
		case <-ctx.Done():
			n.drain(client)
			// Stop before deregistering: deleting the row closes this server's RPC socket, and
			// that must not be taken for the tower dropping it.
			stop()
			if n.cfg.Ephemeral {
				n.deregister(client)
			}
		case <-runCtx.Done():
		}
	}()
	defer func() {
		stop()
		<-drained
	}()

	if !n.cfg.ExportsEnabled() {
		// Without auto-export the server stays connected to keep serving consumers.
		<-runCtx.Done()
		return nil
	}

	return exportdir.New(client, n.exportDir()).Run(runCtx)
}

// drainSettle is the least time a draining server waits before it may close, so the
// exporters it evicted have time to attach elsewhere.
const drainSettle = 2 * time.Second

// drain asks the tower to stop selecting this server and to move its clients, which
// re-attach elsewhere before letting go. Streams already flowing are waited on up to
// DrainTimeout, and only then are the exporter sessions closed.
func (n *Server) drain(client *agent.Agent) {
	n.health.ready.Store(false)

	requestContext, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp, err := agent.Request[protocol.DrainResponsePayload](requestContext, client, protocol.MsgDrainRequest, struct{}{})
	if err != nil {
		logs.Errorf("could not announce server drain: %v", err)
	}

	timeout := time.Duration(n.cfg.DrainTimeout)
	if timeout <= 0 {
		timeout = time.Duration(config.DefaultDrainTimeout)
	}
	n.awaitStreams(timeout)

	closed := n.data.evictExporters()
	// The last report goes out while the RPC channel is still open.
	flushCtx, cancelFlush := context.WithTimeout(context.Background(), agent.TrafficReportTimeout)
	n.traffic.Flush(flushCtx)
	cancelFlush()
	logs.Warnf("server drained: %d clients moved, %d exporter sessions closed, %d streams cut at the deadline",
		resp.EvictedClients, closed, n.data.activeStreams())
}

// rejoin reopens the RPC channel after a drop and re-announces, reporting whether it
// managed to. The server is not ready while it is away.
func (n *Server) rejoin(ctx context.Context, client *agent.Agent, handlers towerclient.Handlers, announce protocol.AnnouncePayload) bool {
	n.health.ready.Store(false)
	window := time.Duration(n.cfg.Reconnect)
	if window <= 0 {
		window = time.Duration(config.DefaultReconnect)
	}
	deadline := time.Now().Add(window)
	backoff := 500 * time.Millisecond
	for time.Now().Before(deadline) {
		logs.Warnf("the tower dropped this server's connection; rejoining as %s", client.ID())
		err := client.Open(ctx, n.hello(), handlers)
		if err == nil {
			err = client.Send(protocol.MsgAnnounce, announce)
		}
		if err == nil {
			n.health.ready.Store(true)
			logs.Warnf("rejoined the tower as %s", client.ID())
			return true
		}
		if n.forgotten(ctx, client) {
			logs.Errorf("the tower no longer knows server %s", client.ID())
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 5*time.Second)
	}
	return false
}

// forgotten reports whether the tower answered and does not list this server. An
// unreachable tower is not an answer, so it reports false.
func (n *Server) forgotten(ctx context.Context, client *agent.Agent) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	list, err := client.REST().ListServers(ctx)
	if err != nil {
		return false
	}
	for _, s := range list.Servers {
		if s.ID == client.ID() {
			return false
		}
	}
	return true
}

// deregister deletes an ephemeral server's own row once it has drained. Failing is not
// fatal: the tower reaps the row when its lease lapses.
func (n *Server) deregister(client *agent.Agent) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := client.REST().DeleteServer(ctx, client.ID()); err != nil {
		logs.Warnf("could not deregister ephemeral server %s, the tower reaps it later: %v", client.ID(), err)
	}
}

func (n *Server) awaitStreams(timeout time.Duration) {
	start := time.Now()
	deadline := start.Add(timeout)
	settleUntil := start.Add(min(drainSettle, timeout))
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for now := range ticker.C {
		if now.After(deadline) {
			return
		}
		if now.After(settleUntil) && n.data.activeStreams() == 0 {
			return
		}
	}
}

func (n *Server) exportDir() string {
	if n.cfg.ExportDir != "" {
		return n.cfg.ExportDir
	}
	return config.DefaultServerExportDir()
}

// ingressEndpoints marks every endpoint as servers-only when ingress is off, so no
// client is handed one even by a tower that predates AnnouncePayload.AllowIngress.
func ingressEndpoints(eps []protocol.Endpoint, allowIngress bool) []protocol.Endpoint {
	if allowIngress {
		return eps
	}
	out := make([]protocol.Endpoint, len(eps))
	for i, ep := range eps {
		ep.Audience = protocol.RoleServer
		out[i] = ep
	}
	return out
}
