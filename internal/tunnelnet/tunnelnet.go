// Package tunnelnet opens a server's tunnel listeners and reports the endpoints to
// advertise to the tower. Only the server listens.
package tunnelnet

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"

	"github.com/PacketStream-LLC/mole/internal/logs"
	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/transport"
)

// Config says which tunnel transports to open and where. Setting a transport's listen
// address enables it. WebRTC binds nothing, so it takes a flag.
type Config struct {
	// WSListen is the websocket bind ("host:port"). Empty leaves it closed.
	WSListen       string
	WSAdvertiseURL string
	// WSHandlers are extra HTTP paths served on the websocket listener, such as a health
	// check.
	WSHandlers map[string]http.Handler
	// WSDataRouter sees each websocket data request before it is upgraded; see
	// transport.ListenConfig.DataRouter.
	WSDataRouter func(http.ResponseWriter, *http.Request) bool
	// TCPListen is the raw TCP bind. Empty leaves it closed.
	TCPListen string
	// WebRTCClients and WebRTCPeers open the WebRTC transport to clients and to other
	// servers respectively; either opens it.
	WebRTCClients bool
	WebRTCPeers   bool
	// PublicIPOverride is the routable host or IP peers should reach this agent at, for
	// the port-binding transports. Behind NAT or in a container it is on no local
	// interface and cannot be discovered. WebRTC uses STUN for this.
	PublicIPOverride string
	// Signaler is required by transports that must negotiate before a direct path
	// exists. WebRTC declines to open without one.
	Signaler transport.Signaler
	// ICEServers are STUN/TURN URLs for NAT traversal.
	ICEServers []string
	// TCPProxyProtocol and WSProxyProtocol require a PROXY protocol header on the tcp
	// or websocket listener; TrustedProxies are the HTTP proxies whose X-Forwarded-For
	// the websocket listener believes. See transport.ListenConfig.
	TCPProxyProtocol bool
	WSProxyProtocol  bool
	TrustedProxies   []netip.Prefix
	ProxyHeader      string
	// WebRTCClientBind and WebRTCPeerBind are the local IPs WebRTC gathers on for a
	// client and for another server, respectively. Empty discovers on every address.
	WebRTCClientBind []string
	WebRTCPeerBind   []string
}

func (cfg Config) listenConfig(name, bind string) transport.ListenConfig {
	lc := transport.ListenConfig{
		Bind:       bind,
		PublicIP:   cfg.PublicIPOverride,
		Signaler:   cfg.Signaler,
		ICEServers: cfg.ICEServers,
	}
	switch name {
	case transport.NameWebRTC:
		// One listener answers both kinds of peer; the tower tells it which each offer
		// came from.
		lc.ICEBind = cfg.WebRTCClientBind
		lc.ICEBindByRole = map[string][]string{
			string(protocol.RoleServer): cfg.WebRTCPeerBind,
		}
		// The tower already keeps a closed side from being offered this endpoint. Refusing it
		// here too covers a stray offer.
		if role := cfg.audience(name); role != "" {
			lc.AcceptRoles = []string{string(role)}
		}
	case transport.NameTCP:
		lc.ProxyProtocol = cfg.TCPProxyProtocol
	case transport.NameWebSocket:
		lc.ProxyProtocol = cfg.WSProxyProtocol
		lc.TrustedProxies = cfg.TrustedProxies
		lc.ProxyHeader = cfg.ProxyHeader
		lc.AdvertiseAddress = cfg.WSAdvertiseURL
		lc.HTTPHandlers = cfg.WSHandlers
		lc.DataRouter = cfg.WSDataRouter
	}
	return lc
}

// audience is the only role that may use the named transport, or empty for everyone.
func (cfg Config) audience(name string) protocol.Role {
	if name != transport.NameWebRTC || cfg.WebRTCClients == cfg.WebRTCPeers {
		return ""
	}
	if cfg.WebRTCPeers {
		return protocol.RoleServer
	}
	return protocol.RoleClient
}

// Listeners is the result of opening the tunnel listeners.
type Listeners struct {
	Listeners []transport.Listener
	// Endpoints are what to advertise: one per open transport.
	Endpoints []protocol.Endpoint
	// Transports are the transports this agent may dial, in preference order. It is every
	// transport the binary has, since dialing needs no local port.
	Transports []string
}

func (l *Listeners) Close() {
	for _, ln := range l.Listeners {
		_ = ln.Close()
	}
	l.Listeners = nil
}

// Open binds the configured transports and returns the endpoints to advertise. A
// transport that fails to open is skipped as long as another opens. Opening none
// because none was configured is not an error.
func Open(cfg Config) (*Listeners, error) {
	out := &Listeners{Transports: transport.Available()}

	// Ordered by preference so the advertised list is too.
	wanted := []struct {
		name string
		open bool
		bind string
	}{
		{transport.NameWebRTC, cfg.WebRTCClients || cfg.WebRTCPeers, ""},
		{transport.NameTCP, cfg.TCPListen != "", cfg.TCPListen},
		{transport.NameWebSocket, cfg.WSListen != "", cfg.WSListen},
	}

	// Collect every failure, so one transport that cannot run does not mask a
	// misconfiguration in another.
	var failures []error

	for _, w := range wanted {
		if !w.open {
			continue
		}
		t, err := transport.Get(w.name)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		ln, err := t.Listen(cfg.listenConfig(w.name, w.bind))
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", w.name, err))
			continue
		}
		out.Listeners = append(out.Listeners, ln)
		ep := ln.Endpoint()
		out.Endpoints = append(out.Endpoints, protocol.Endpoint{
			Transport: ep.Transport,
			Address:   ep.Address,
			Audience:  cfg.audience(w.name),
		})
	}

	// Every requested transport failed, so the agent asked to be reachable and is not.
	if len(out.Endpoints) == 0 && len(failures) > 0 {
		out.Close()
		return nil, fmt.Errorf("no tunnel transport could listen: %w", errors.Join(failures...))
	}
	for _, ep := range exposedPlaintextEndpoints(out.Endpoints) {
		logs.Warnf("%s endpoint %s is unencrypted: anyone on the network path can read tunnel traffic and capture session tickets; %s",
			ep.Transport, ep.Address, plaintextRemedy[ep.Transport])
	}
	return out, nil
}

var plaintextRemedy = map[string]string{
	transport.NameWebSocket: "put it behind a TLS proxy and advertise a wss:// URL with --ws-advertise-url",
	transport.NameTCP:       "only expose it on a trusted network, or use websocket behind a TLS proxy instead",
}

func exposedPlaintextEndpoints(endpoints []protocol.Endpoint) []protocol.Endpoint {
	var exposed []protocol.Endpoint
	for _, ep := range endpoints {
		var host string
		switch ep.Transport {
		case transport.NameWebSocket:
			parsed, err := url.Parse(ep.Address)
			if err != nil || parsed.Scheme != "ws" {
				continue
			}
			host = parsed.Hostname()
		case transport.NameTCP:
			parsed, _, err := net.SplitHostPort(ep.Address)
			if err != nil {
				continue
			}
			host = parsed
		default:
			continue
		}
		if isLoopbackHost(host) {
			continue
		}
		exposed = append(exposed, ep)
	}
	return exposed
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
