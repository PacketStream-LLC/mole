package client

import (
	"bufio"
	"net"
	"net/netip"
	"testing"

	"github.com/pires/go-proxyproto"

	"github.com/PacketStream-LLC/mole/internal/protocol"
)

func readHeader(t *testing.T, version protocol.ProxyProtocolVersion, src, dst netip.AddrPort) *proxyproto.Header {
	t.Helper()
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	errc := make(chan error, 1)
	go func() { errc <- sendProxyHeader(a, version, src, dst) }()
	h, err := proxyproto.Read(bufio.NewReader(b))
	if err != nil {
		t.Fatalf("read %s header: %v", version, err)
	}
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	return h
}

func TestSendProxyHeader(t *testing.T) {
	src := netip.MustParseAddrPort("203.0.113.7:51234")
	dst := netip.MustParseAddrPort("198.51.100.1:7100")
	for version, want := range map[protocol.ProxyProtocolVersion]byte{protocol.ProxyProtocolV1: 1, protocol.ProxyProtocolV2: 2} {
		h := readHeader(t, version, src, dst)
		if h.Version != want || h.Command != proxyproto.PROXY || h.TransportProtocol != proxyproto.TCPv4 {
			t.Fatalf("%s: got %+v", version, h)
		}
		if h.SourceAddr.String() != src.String() || h.DestinationAddr.String() != dst.String() {
			t.Fatalf("%s: carried %s -> %s, want %s -> %s", version, h.SourceAddr, h.DestinationAddr, src, dst)
		}
	}

	// Mixed families travel as v6, the v4 end v4-mapped.
	h := readHeader(t, protocol.ProxyProtocolV2, netip.MustParseAddrPort("[2001:db8::1]:443"), dst)
	if h.TransportProtocol != proxyproto.TCPv6 {
		t.Fatalf("mixed families sent as %v, want TCPv6", h.TransportProtocol)
	}

	// No address to give still sends a header the target can parse.
	if h := readHeader(t, protocol.ProxyProtocolV2, netip.AddrPort{}, netip.AddrPort{}); h.Command != proxyproto.LOCAL {
		t.Fatalf("no address sent %+v, want a LOCAL header", h)
	}

	if err := sendProxyHeader(nil, "v3", src, dst); err == nil {
		t.Fatal("an unknown version was accepted")
	}
}
