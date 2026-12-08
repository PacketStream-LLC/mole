package transport

import (
	"fmt"
	"net"
	"strings"
)

// advertisedHostPort returns the "host:port" peers are told to dial for a
// listener bound at bound. The port comes from the bind. A wildcard bind names
// no routable host, so without cfg.PublicIP it is an error rather than a guess.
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

	// The host must be bare: the transport owns the port, scheme and path.
	if strings.ContainsAny(host, "/:") && net.ParseIP(host) == nil {
		return "", fmt.Errorf("public IP %q must be a bare host or IP, without a port, "+
			"scheme or path", cfg.PublicIP)
	}
	if isWildcard(host) {
		return "", fmt.Errorf("public IP %q does not name a routable host", cfg.PublicIP)
	}

	return net.JoinHostPort(host, boundPort), nil
}

// isWildcard reports whether host is an any-address bind.
func isWildcard(host string) bool {
	switch strings.Trim(host, "[]") {
	case "", "0.0.0.0", "::":
		return true
	}
	return false
}
