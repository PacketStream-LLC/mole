// Package tunnelnet opens a SERVER's tunnel listeners and reports the endpoints
// to advertise to the tower.
//
// Only the server uses this, because only the server listens. A client -- exporting or
// consuming -- has no reachable port and never binds one: it dials the server and holds
// that session open instead. So there is exactly one caller here by design, not by
// accident.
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

// Config says which tunnel transports to open and where.
//
// Configuring a transport is what enables it: each has its own listen address, so
// there is no separate enable/disable list to keep consistent with it, and no way to
// ask two transports to share one port. WebRTC is the exception -- it binds nothing,
// so it takes a plain flag.
type Config struct {
	// WSListen is the websocket bind ("host:port"). Empty leaves it closed.
	WSListen       string
	WSAdvertiseURL string
	// WSHandlers are extra HTTP paths served on the websocket listener, such as a
	// health check, so a deployment probes the port it already exposes.
	WSHandlers map[string]http.Handler
	// WSDataRouter sees each websocket data request before it is upgraded; see
	// transport.ListenConfig.DataRouter.
	WSDataRouter func(http.ResponseWriter, *http.Request) bool
	// TCPListen is the raw TCP bind. Empty leaves it closed.
	TCPListen string
	// WebRTCClients and WebRTCPeers open the WebRTC transport to clients and to other
	// servers respectively; either opens it. It binds no port: ICE allocates its own
	// sockets and peers reach it by signaling, so there is nothing to address here.
	WebRTCClients bool
	WebRTCPeers   bool
	// PublicIPOverride is the routable host or IP peers should reach this agent at,
	// for the port-binding transports.
	//
	// It exists because it is the only part that cannot be discovered from inside the
	// process: behind NAT or in a container the routable address is not on any local
	// interface. WebRTC does not need it; STUN discovers the equivalent.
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

// listenConfig is what the named transport is opened with.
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
		// The tower already keeps a closed side from being offered this endpoint; the
		// listener refusing it too means a stray offer cannot open it anyway.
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
	// Listeners are the open listeners, to be closed on shutdown.
	Listeners []transport.Listener
	// Endpoints are what to advertise: one per open transport.
	Endpoints []protocol.Endpoint
	// Transports are the transports this agent may DIAL, in preference order.
	//
	// This is every transport the binary has, not just the ones opened above:
	// dialing needs no local port, which is why an agent that listens on nothing can
	// still consume tunnels -- and why a client can export one.
	Transports []string
}

// Close shuts every listener down.
func (l *Listeners) Close() {
	for _, ln := range l.Listeners {
		_ = ln.Close()
	}
	l.Listeners = nil
}

// Open binds the configured transports and returns the endpoints to advertise.
//
// A transport that fails to open is skipped rather than fatal: offering fewer
// transports still works, whereas refusing to start does not. Opening none is not an
// error either -- a server configured with nothing listens on nothing, and can still
// dial as a consumer.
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

	// Collect EVERY failure rather than the first, so a transport that simply cannot
	// run does not mask a real misconfiguration in another.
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

	// Every requested transport failed: the agent asked to be reachable and is not,
	// so this is a startup error rather than a silent degradation.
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
