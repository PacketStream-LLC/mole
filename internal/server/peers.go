package server

import (
	"context"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"sync"
	"time"

	"github.com/PacketStream-LLC/mole/internal/logs"
	"github.com/PacketStream-LLC/mole/internal/towerclient"
	"github.com/PacketStream-LLC/mole/internal/transport"
)

// Servers may share one public URL behind a load balancer. Each advertises that URL
// with its own id in the "server" query parameter, so the address a client is given
// still names exactly one server; the balancer just cannot route on it. Whichever
// server the connection lands on forwards it to the named one over its peer URL, so
// the tower keeps placing clients on the server it chose and nothing above the
// websocket changes.
const (
	serverParam = "server"
	// forwardedHeader marks a connection one server already forwarded. A second hop
	// would mean two servers disagree about who holds an id, so it is refused rather
	// than bounced around.
	forwardedHeader = "X-Mole-Forwarded-By"
	// peerRefreshEvery bounds how often an unknown server id sends this server back to
	// the tower, so a client retrying a stale address cannot turn into a request storm.
	peerRefreshEvery = time.Second
)

// withServerID returns the advertised URL with this server's id attached.
func withServerID(advertised, id string) (string, error) {
	u, err := url.Parse(advertised)
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set(serverParam, id)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// peerRouter forwards websocket data connections addressed to another server.
type peerRouter struct {
	self string
	rest *towerclient.REST
	// proxyProtocol says peers' websocket listeners require a PROXY protocol header,
	// so a forward must write one; transport is what does it.
	proxyProtocol bool
	transport     http.RoundTripper

	mu        sync.Mutex
	peers     map[string]*url.URL // server id -> peer URL, as http(s)
	refreshed time.Time
}

func newPeerRouter(self string, rest *towerclient.REST, proxyProtocol bool) *peerRouter {
	p := &peerRouter{self: self, rest: rest, peers: map[string]*url.URL{}, proxyProtocol: proxyProtocol}
	if proxyProtocol {
		p.transport = proxyHeaderTransport()
	}
	return p
}

// forwardOrigin is the client a forwarded request is for, carried to the dialer that
// writes the peer's PROXY header.
type forwardOrigin struct{ src, dst netip.AddrPort }

type forwardOriginKey struct{}

// proxyHeaderTransport dials a peer and writes a PROXY protocol header naming the
// client before the request, as the load balancer in front of every server would.
// Connections are never reused: each one's header names one client.
func proxyHeaderTransport() http.RoundTripper {
	var d net.Dialer
	return &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := d.DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			o, _ := ctx.Value(forwardOriginKey{}).(forwardOrigin)
			if err := transport.WriteProxyHeader(conn, 2, o.src, o.dst); err != nil {
				_ = conn.Close()
				return nil, err
			}
			return conn, nil
		},
	}
}

// route handles a data request addressed to another server and reports whether it
// did. A request for this server, or for no server in particular, is left to the
// local listener.
func (p *peerRouter) route(w http.ResponseWriter, r *http.Request) bool {
	target := r.URL.Query().Get(serverParam)
	if target == "" || target == p.self {
		return false
	}
	if r.Header.Get(forwardedHeader) != "" {
		http.Error(w, "server "+target+" is not here", http.StatusMisdirectedRequest)
		return true
	}
	peer, ok := p.lookup(r.Context(), target)
	if !ok {
		// Gone, most likely restarted under a new id. The client re-discovers and
		// tries a server that exists.
		http.Error(w, "unknown server "+target, http.StatusNotFound)
		return true
	}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = peer.Scheme
			pr.Out.URL.Host = peer.Host
			pr.Out.URL.Path = peer.Path
			pr.Out.URL.RawQuery = r.URL.RawQuery
			pr.Out.Host = peer.Host
			pr.Out.Header.Set(forwardedHeader, p.self)
			// Keep the client: the peer sees this server, not whoever reached it.
			// Through X-Forwarded-For, for a peer that trusts this server as a proxy...
			pr.Out.Header["X-Forwarded-For"] = pr.In.Header["X-Forwarded-For"]
			pr.SetXForwarded()
			// ...and through a PROXY header, for one whose listener requires it.
			if p.proxyProtocol {
				src, _ := netip.ParseAddrPort(pr.In.RemoteAddr)
				var dst netip.AddrPort
				if local, ok := pr.In.Context().Value(http.LocalAddrContextKey).(net.Addr); ok {
					dst = transport.AddrPort(local)
				}
				pr.Out = pr.Out.WithContext(context.WithValue(pr.Out.Context(), forwardOriginKey{},
					forwardOrigin{src: src, dst: dst}))
			}
		},
		Transport: p.transport,
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			logs.Warnf("forward to server %s failed: %v", target, err)
			p.forget(target)
			http.Error(w, "server "+target+" is unreachable", http.StatusBadGateway)
		},
	}
	proxy.ServeHTTP(w, r)
	return true
}

// lookup returns a peer's URL, asking the tower when it is not known yet.
func (p *peerRouter) lookup(ctx context.Context, id string) (*url.URL, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if u, ok := p.peers[id]; ok {
		return u, true
	}
	if time.Since(p.refreshed) < peerRefreshEvery {
		return nil, false
	}
	p.refreshed = time.Now()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	list, err := p.rest.ListServers(ctx)
	if err != nil {
		logs.Warnf("could not refresh peer servers: %v", err)
		return nil, false
	}
	peers := map[string]*url.URL{}
	for _, s := range list.Servers {
		if u, ok := peerHTTPURL(s.PeerURL); ok && s.ID != p.self {
			peers[s.ID] = u
		}
	}
	p.peers = peers
	u, ok := peers[id]
	return u, ok
}

func (p *peerRouter) forget(id string) {
	p.mu.Lock()
	delete(p.peers, id)
	p.mu.Unlock()
}

// peerHTTPURL turns an announced ws(s):// peer URL into the http(s):// URL a reverse
// proxy dials; the upgrade itself is forwarded as a header.
func peerHTTPURL(raw string) (*url.URL, bool) {
	if raw == "" {
		return nil, false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, false
	}
	switch u.Scheme {
	case "ws":
		u.Scheme = "http"
	case "wss":
		u.Scheme = "https"
	case "http", "https":
	default:
		return nil, false
	}
	return u, true
}
