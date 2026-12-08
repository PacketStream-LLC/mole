package transport

import (
	"fmt"
	"net"
	"slices"
	"strings"

	"github.com/pion/webrtc/v4"
)

// iceBind is a validated set of local IPs ICE may gather candidates on. The
// zero value gathers on every address.
type iceBind struct {
	ips []net.IP
	// key identifies the set, so peers with the same set share one pion API.
	key string
}

// parseICEBind validates a configured bind list. An address this host lacks is
// refused here, since ICE would otherwise gather nothing and the peer would
// only see a timeout.
func parseICEBind(raw []string) (iceBind, error) {
	if len(raw) == 0 {
		return iceBind{}, nil
	}
	local, err := localIPs()
	if err != nil {
		return iceBind{}, fmt.Errorf("transport: list local addresses: %w", err)
	}
	var b iceBind
	keys := make([]string, 0, len(raw))
	for _, entry := range raw {
		entry = strings.TrimSpace(entry)
		ip := net.ParseIP(strings.Trim(entry, "[]"))
		switch {
		case ip == nil:
			return iceBind{}, fmt.Errorf("transport: ICE bind %q is not an IP address", entry)
		case ip.IsUnspecified():
			return iceBind{}, fmt.Errorf("transport: ICE bind %q names no address; leave the "+
				"list empty to gather on every address", entry)
		case !slices.ContainsFunc(local, ip.Equal):
			return iceBind{}, fmt.Errorf("transport: ICE bind %s is not an address of this host", ip)
		}
		if slices.ContainsFunc(b.ips, ip.Equal) {
			continue
		}
		b.ips = append(b.ips, ip)
		keys = append(keys, ip.String())
	}
	slices.Sort(keys)
	b.key = strings.Join(keys, ",")
	return b, nil
}

// ValidateICEBind reports whether every entry is an IP assigned to this host,
// so a dial-only agent can refuse a bad bind set at startup.
func ValidateICEBind(raw []string) error {
	_, err := parseICEBind(raw)
	return err
}

func localIPs() ([]net.IP, error) {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	ips := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok {
			ips = append(ips, n.IP)
		}
	}
	return ips, nil
}

func (b iceBind) keep(ip net.IP) bool { return slices.ContainsFunc(b.ips, ip.Equal) }

// apply makes a SettingEngine gather only on the bound IPs, for STUN and TURN
// as well as host candidates. pion skips loopback unless told, so a bound
// loopback address opts it in.
func (b iceBind) apply(se *webrtc.SettingEngine) {
	if len(b.ips) == 0 {
		return
	}
	se.SetIPFilter(b.keep)
	if slices.ContainsFunc(b.ips, net.IP.IsLoopback) {
		se.SetIncludeLoopbackCandidate(true)
	}
}
