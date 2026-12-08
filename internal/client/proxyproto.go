package client

import (
	"fmt"
	"net"
	"net/netip"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/transport"
)

// sendProxyHeader writes a PROXY protocol header to a tunnel's target before any of the
// session's bytes. src and dst are the end user's address and the address it reached
// the mesh at.
func sendProxyHeader(target net.Conn, version protocol.ProxyProtocolVersion, src, dst netip.AddrPort) error {
	switch version {
	case protocol.ProxyProtocolV1:
		return transport.WriteProxyHeader(target, 1, src, dst)
	case protocol.ProxyProtocolV2:
		return transport.WriteProxyHeader(target, 2, src, dst)
	}
	return fmt.Errorf("unknown PROXY protocol version %q", version)
}

// streamOrigin returns the end user's address and the address it reached. On the
// relayed path they come from the hello, which the server filled in from the
// connection. A peer-to-peer hello proves nothing, so the connection's own addresses
// are used unless the tower trusted that consumer to name the end user.
func streamOrigin(stream net.Conn, hello protocol.StreamHello, relayed, trusted bool) (src, dst netip.AddrPort) {
	if relayed {
		src, _ = netip.ParseAddrPort(hello.SrcAddr)
		dst, _ = netip.ParseAddrPort(hello.DstAddr)
		return src, dst
	}
	if trusted {
		if src, err := netip.ParseAddrPort(hello.SrcAddr); err == nil {
			dst, _ = netip.ParseAddrPort(hello.DstAddr)
			return src, dst
		}
	}
	return transport.AddrPort(stream.RemoteAddr()), transport.AddrPort(stream.LocalAddr())
}
