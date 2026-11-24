package transport

import (
	"net"
	"strings"
	"testing"
)

// addr is a net.Addr stand-in so cases can be written without binding a port.
type addr string

func (a addr) Network() string { return "tcp" }
func (a addr) String() string  { return string(a) }

func TestAdvertisedHostPortDerivesFromConcreteBind(t *testing.T) {
	cases := []struct {
		bound string
		want  string
	}{
		{"127.0.0.1:7100", "127.0.0.1:7100"},
		{"10.0.0.5:7100", "10.0.0.5:7100"},
		{"[fd00::1]:7100", "[fd00::1]:7100"},
	}
	for _, c := range cases {
		got, err := advertisedHostPort(addr(c.bound), ListenConfig{})
		if err != nil {
			t.Fatalf("bound %q: unexpected error: %v", c.bound, err)
		}
		if got != c.want {
			t.Errorf("bound %q: got %q, want %q", c.bound, got, c.want)
		}
	}
}

// A wildcard bind names no interface, and behind NAT or in a container the routable
// address is not on any local interface, so it cannot be inferred. Substituting
// loopback would advertise an address only this host can reach, failing for every
// remote peer and only at data time -- so this must fail at startup instead.
func TestAdvertisedHostPortWildcardWithoutPublicIPFails(t *testing.T) {
	for _, bound := range []string{"0.0.0.0:7100", ":7100", "[::]:7100"} {
		got, err := advertisedHostPort(addr(bound), ListenConfig{})
		if err == nil {
			t.Fatalf("bound %q: expected an error, got %q", bound, got)
		}
		if !strings.Contains(err.Error(), "wildcard") {
			t.Errorf("bound %q: error should name the wildcard problem, got: %v", bound, err)
		}
		if strings.Contains(got, "127.0.0.1") {
			t.Errorf("bound %q: must never fall back to loopback, got %q", bound, got)
		}
	}
}

func TestAdvertisedHostPortWithPublicIP(t *testing.T) {
	cases := []struct {
		name  string
		bound string
		cfg   ListenConfig
		want  string
	}{
		{"public ip inherits bound port", "0.0.0.0:7100",
			ListenConfig{PublicIP: "203.0.113.9"}, "203.0.113.9:7100"},
		{"hostname", ":7100",
			ListenConfig{PublicIP: "relay.example.com"}, "relay.example.com:7100"},
		{"ipv6 literal", ":7100",
			ListenConfig{PublicIP: "2001:db8::1"}, "[2001:db8::1]:7100"},
		// A container binding a private address but reachable on a public one: the
		// public value wins over a perfectly concrete bind.
		{"overrides concrete bind", "172.17.0.3:7100",
			ListenConfig{PublicIP: "203.0.113.9"}, "203.0.113.9:7100"},
		// The port is never overridden: it always comes from the bind, so publishing on
		// a different port means binding that port.
		{"port always comes from the bind", "127.0.0.1:7100",
			ListenConfig{PublicIP: "203.0.113.9"}, "203.0.113.9:7100"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := advertisedHostPort(addr(c.bound), c.cfg)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

// PublicIP is a BARE host. A port, scheme or path here would be a caller trying to
// supply a wire detail the transport already owns -- and for a path in particular
// the dialing peer has no way to learn the override, so it would keep using the
// transport's own and every connection would fail.
func TestAdvertisedHostPortRejectsNonBareHost(t *testing.T) {
	cases := []string{
		"203.0.113.9:7100",
		"ws://relay.example.com",
		"wss://relay.example.com/data",
		"relay.example.com/data",
		"relay.example.com:7100",
	}
	for _, publicIP := range cases {
		got, err := advertisedHostPort(addr("0.0.0.0:7100"), ListenConfig{PublicIP: publicIP})
		if err == nil {
			t.Errorf("public ip %q: expected rejection, got %q", publicIP, got)
		}
	}
}

func TestAdvertisedHostPortRejectsWildcardPublicIP(t *testing.T) {
	for _, publicIP := range []string{"0.0.0.0", "::"} {
		if got, err := advertisedHostPort(addr("0.0.0.0:7100"), ListenConfig{PublicIP: publicIP}); err == nil {
			t.Errorf("public ip %q: expected an error, got %q", publicIP, got)
		}
	}
}

func TestValidateWebSocketAddress(t *testing.T) {
	for _, address := range []string{"ws://relay.example.com:7100/data", "wss://relay.example.com/data"} {
		if err := validateWebSocketAddress(address); err != nil {
			t.Errorf("valid address %q rejected: %v", address, err)
		}
	}
	for _, address := range []string{"relay.example.com/data", "https://relay.example.com/data", "/data"} {
		if err := validateWebSocketAddress(address); err == nil {
			t.Errorf("invalid address %q accepted", address)
		}
	}
}

// An ephemeral bind (:0) must advertise the port the OS actually assigned.
func TestAdvertisedHostPortResolvesEphemeralPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	got, err := advertisedHostPort(ln.Addr(), ListenConfig{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	if want := "127.0.0.1:" + port; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if strings.HasSuffix(got, ":0") {
		t.Error("advertised the unresolved ephemeral port")
	}
}
