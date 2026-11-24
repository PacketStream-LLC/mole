package transport

import (
	"fmt"
	"net"
	"strings"
)

// advertisedHostPort resolves the "host:port" that peers should be told to reach a
// listener bound at bound.
//
// Shared by the address-based transports (websocket, tcp) because the reasoning is
// identical for both; WebRTC does not use it, since ICE/STUN discovers reachability
// instead of being told.
//
// The port always comes from the bind, which resolves an ephemeral :0 to the real
// port the OS assigned. It is not configurable: each transport has its own listen
// address, so publishing on a different port means binding that port.
//
// The host is where the undiscoverable part lives. A wildcard bind (":7100",
// "0.0.0.0:7100", "[::]:7100") is reachable on every interface but names none of
// them, and behind NAT or inside a container the routable address is not on any
// local interface at all -- so it cannot be inferred, only stated. Rather than
// guessing (advertising loopback, which fails for every remote peer, and only at
// data time) this refuses to start.
func advertisedHostPort(bound net.Addr, cfg ListenConfig) (string, error) {
	boundHost, boundPort, err := net.SplitHostPort(bound.String())
	if err != nil {
		return "", fmt.Errorf("parse bound address %q: %w", bound, err)
	}

	host := strings.TrimSpace(cfg.PublicIP)
	if host == "" {
		if isWildcard(boundHost) {
			return "", fmt.Errorf("bound to the wildcard address %q, so the address peers "+
				"should dial cannot be determined: behind NAT or in a container the routable "+
				"address is not visible from inside this process. Set it explicitly with "+
				"--public-ip-override, MOLE_SERVER_PUBLIC_IP_OVERRIDE or public_ip_override "+
				"in the config file (a bare host or IP, no port)", bound)
		}
		host = boundHost
	}

	// A bare host is the contract. Anything else means a caller is trying to supply
	// a wire detail the transport already owns.
	if strings.ContainsAny(host, "/:") && net.ParseIP(host) == nil {
		return "", fmt.Errorf("public IP %q must be a bare host or IP, without a port, "+
			"scheme or path", cfg.PublicIP)
	}
	if isWildcard(host) {
		return "", fmt.Errorf("public IP %q does not name a routable host", cfg.PublicIP)
	}

	return net.JoinHostPort(host, boundPort), nil
}

// isWildcard reports whether host is an any-address bind, which names no specific
// interface and so cannot be advertised.
func isWildcard(host string) bool {
	switch strings.Trim(host, "[]") {
	case "", "0.0.0.0", "::":
		return true
	}
	return false
}
