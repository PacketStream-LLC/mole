package transport

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"testing"
	"time"
)

func TestParseTrustedProxies(t *testing.T) {
	got, err := ParseTrustedProxies([]string{"10.0.0.0/8", " 192.168.1.7 ", "::ffff:172.16.0.1", "2001:db8::/32", ""})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"10.0.0.0/8", "192.168.1.7/32", "172.16.0.1/32", "2001:db8::/32"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i].String() != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	if _, err := ParseTrustedProxies([]string{"gateway"}); err == nil {
		t.Fatal("a name was accepted as a proxy")
	}
}

// X-Forwarded-For is believed only from a trusted proxy, and read from the right: the
// entries a client wrote itself sit to the left of what the proxies appended.
func TestForwardedClient(t *testing.T) {
	trusted, _ := ParseTrustedProxies([]string{"10.0.0.0/8"})
	req := func(peer string, xff ...string) *http.Request {
		r := &http.Request{RemoteAddr: peer, Header: http.Header{}}
		for _, v := range xff {
			r.Header.Add("X-Forwarded-For", v)
		}
		return r
	}
	for _, c := range []struct {
		name string
		r    *http.Request
		want string
	}{
		{"from the gateway", req("10.1.2.3:5000", "203.0.113.7"), "203.0.113.7"},
		{"a spoofed entry left of the real client", req("10.1.2.3:5000", "198.51.100.66, 203.0.113.7"), "203.0.113.7"},
		{"through two trusted hops", req("10.1.2.3:5000", "203.0.113.7, 10.9.9.9"), "203.0.113.7"},
		{"split across headers", req("10.1.2.3:5000", "203.0.113.7", "10.9.9.9"), "203.0.113.7"},
		{"not from a trusted proxy", req("198.51.100.1:5000", "203.0.113.7"), ""},
		{"no header", req("10.1.2.3:5000"), ""},
		{"garbage", req("10.1.2.3:5000", "not-an-ip"), ""},
	} {
		got := forwardedClient(c.r, trusted, "")
		if (got == nil && c.want != "") || (got != nil && AddrPort(got).Addr().String() != c.want) {
			t.Errorf("%s: got %v, want %q", c.name, got, c.want)
		}
	}
	if forwardedClient(req("10.1.2.3:5000", "203.0.113.7"), nil, "") != nil {
		t.Error("X-Forwarded-For was believed with no trusted proxies")
	}

	// Behind Cloudflare the client is CF-Connecting-IP, one address, taken as it is --
	// and still only from a trusted proxy.
	cf := &http.Request{RemoteAddr: "10.1.2.3:5000", Header: http.Header{"Cf-Connecting-Ip": {"203.0.113.8"}}}
	if got := forwardedClient(cf, trusted, "CF-Connecting-IP"); got == nil || AddrPort(got).Addr().String() != "203.0.113.8" {
		t.Errorf("CF-Connecting-IP gave %v, want 203.0.113.8", got)
	}
	cf.RemoteAddr = "198.51.100.1:5000"
	if got := forwardedClient(cf, trusted, "CF-Connecting-IP"); got != nil {
		t.Errorf("CF-Connecting-IP was believed from an untrusted peer: %v", got)
	}
}

// A tcp listener behind a load balancer takes the client from the PROXY header, and
// refuses a connection that does not send one.
func TestTCPListenerRequiresProxyHeader(t *testing.T) {
	tr := &tcpTransport{}
	ln, err := tr.Listen(ListenConfig{Bind: "127.0.0.1:0", ProxyProtocol: true})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	addr := ln.(*tcpListener).tcp.Addr().String()

	type result struct {
		remote net.Addr
		err    error
	}
	results := make(chan result, 2)
	go func() {
		for {
			sess, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				stream, err := sess.Accept()
				if err != nil {
					results <- result{err: err}
					return
				}
				results <- result{remote: stream.RemoteAddr()}
			}()
		}
	}()

	client := netip.MustParseAddrPort("203.0.113.9:4321")
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteProxyHeader(conn, 2, client, netip.MustParseAddrPort("198.51.100.1:7200")); err != nil {
		t.Fatal(err)
	}
	sess, err := ClientSession(conn)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if _, err := sess.Open(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-results:
		if r.err != nil || AddrPort(r.remote) != client {
			t.Fatalf("stream came from %v (%v), want %s", r.remote, r.err, client)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stream never arrived")
	}

	// No header: refused.
	bare, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	bareSess, err := ClientSession(bare)
	if err != nil {
		t.Fatal(err)
	}
	defer bareSess.Close()
	_, _ = bareSess.Open(context.Background())
	select {
	case r := <-results:
		if r.err == nil {
			t.Fatalf("a connection without a PROXY header was served, from %v", r.remote)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a connection without a PROXY header was neither served nor refused")
	}
}
