package transport

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"time"

	"github.com/gorilla/websocket"
)

func init() { Register(&wsTransport{}) }

// dataPath is the HTTP path this transport speaks over.
//
// It is unexported and not configurable. The listener puts it into the URL it
// advertises and the dialer gets that URL back verbatim, so the two agree because
// one type owns both. Exposing it would let a listener change a value the dialer
// could only guess at.
//
// It also has no equivalent in the other transports -- raw TCP has no path, WebRTC
// has no URL -- which is exactly why it belongs here and not in any shared type.
const dataPath = "/data"

// upgrader accepts inbound tunnel websockets. Origin checks are skipped: this is
// a machine-to-machine endpoint authorized by the per-session ticket in the
// StreamHello, not a browser endpoint relying on same-origin.
var upgrader = websocket.Upgrader{
	CheckOrigin:      func(r *http.Request) bool { return true },
	HandshakeTimeout: 10 * time.Second,
}

const maxFrame = 1 << 20

// wsTransport carries a yamux session over a websocket.
//
// The universal baseline: it works anywhere plain HTTP does, so it survives reverse
// proxies, PaaS ingress and restrictive egress filtering. That reach is its whole
// value, and it costs an HTTP upgrade plus per-frame headers and client->server
// masking -- so it is ranked last, after the transports that need less of the network.
type wsTransport struct{}

func (t *wsTransport) Name() string { return NameWebSocket }

func (t *wsTransport) Listen(cfg ListenConfig) (Listener, error) {
	bind := cfg.Bind
	if bind == "" {
		bind = "127.0.0.1:0"
	}
	tcp, err := net.Listen("tcp", bind)
	if err != nil {
		return nil, err
	}
	hostPort, err := advertisedHostPort(tcp.Addr(), cfg)
	if err != nil && cfg.AdvertiseAddress == "" {
		tcp.Close()
		return nil, err
	}
	address := cfg.AdvertiseAddress
	if address == "" {
		address = "ws://" + hostPort + dataPath
	} else if err := validateWebSocketAddress(address); err != nil {
		tcp.Close()
		return nil, err
	}

	l := &wsListener{
		tcp:      tcp,
		sessions: make(chan Session, 16),
		done:     make(chan struct{}),
		// The transport composes its own address: scheme and path included, because
		// only it knows they are needed.
		endpoint: Endpoint{Transport: NameWebSocket, Address: address},
		router:   cfg.DataRouter,
		trusted:  cfg.TrustedProxies,
		header:   cfg.ProxyHeader,
	}
	mux := http.NewServeMux()
	mux.HandleFunc(dataPath, l.handle)
	for path, handler := range cfg.HTTPHandlers {
		if path == dataPath {
			continue
		}
		mux.Handle(path, handler)
	}
	l.srv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	served := tcp
	if cfg.ProxyProtocol {
		served = RequireProxyHeaders(tcp)
	}
	go func() { _ = l.srv.Serve(served) }()
	return l, nil
}

func validateWebSocketAddress(address string) error {
	parsed, err := url.Parse(address)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "ws" && parsed.Scheme != "wss") {
		return fmt.Errorf("websocket advertise URL %q must be an absolute ws:// or wss:// URL", address)
	}
	return nil
}

// Dial takes the URL a wsListener advertised and uses it as-is. No signaling is
// involved: the address is enough to connect.
func (t *wsTransport) Dial(ctx context.Context, cfg DialConfig) (Session, error) {
	ws, _, err := websocket.DefaultDialer.DialContext(ctx, cfg.Address, nil)
	if err != nil {
		return nil, err
	}
	ws.SetReadLimit(maxFrame)
	return ClientSession(NewWSNetConn(ws))
}

// wsListener adapts the HTTP server's callback model to the Accept model every
// transport presents, so callers treat them alike.
type wsListener struct {
	tcp      net.Listener
	srv      *http.Server
	sessions chan Session
	done     chan struct{}
	endpoint Endpoint
	router   func(http.ResponseWriter, *http.Request) bool
	trusted  []netip.Prefix
	header   string
}

func (l *wsListener) handle(w http.ResponseWriter, r *http.Request) {
	if l.router != nil && l.router(w, r) {
		return
	}
	ws, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	ws.SetReadLimit(maxFrame)
	sess, err := ServerSession(withClient(NewWSNetConn(ws), forwardedClient(r, l.trusted, l.header)))
	if err != nil {
		_ = ws.Close()
		return
	}
	// Never block the HTTP handler indefinitely: if the owner stopped accepting,
	// drop the session rather than leaking this goroutine.
	select {
	case l.sessions <- sess:
	case <-l.done:
		_ = sess.Close()
	}
}

func (l *wsListener) Accept() (Session, error) {
	select {
	case sess := <-l.sessions:
		return sess, nil
	case <-l.done:
		return nil, fmt.Errorf("transport: websocket listener closed")
	}
}

func (l *wsListener) Endpoint() Endpoint { return l.endpoint }

func (l *wsListener) Close() error {
	select {
	case <-l.done:
		return nil
	default:
		close(l.done)
	}
	return l.srv.Shutdown(context.Background())
}

var (
	_ Transport = (*wsTransport)(nil)
	_ Listener  = (*wsListener)(nil)
)
