package client

import (
	"fmt"
	"net"
	"net/netip"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/transport"
)

// sendProxyHeader writes a PROXY protocol header to a tunnel's target before any of the
// session's bytes, so the target sees the end user's address rather than this client's.
// src and dst are the end user's address and the address it reached the mesh at.
func sendProxyHeader(target net.Conn, version protocol.ProxyProtocolVersion, src, dst netip.AddrPort) error {
	switch version {
	case protocol.ProxyProtocolV1:
		return transport.WriteProxyHeader(target, 1, src, dst)
	case protocol.ProxyProtocolV2:
		return transport.WriteProxyHeader(target, 2, src, dst)
	}
	return fmt.Errorf("unknown PROXY protocol version %q", version)
}

// streamOrigin returns the end user's address and the address it reached, for a PROXY
// protocol header.
//
// On the relayed path they come from the hello: the server the consumer dialed set them
// from the connection and the stream arrived on this client's own session to a server,
// so they are the server's word. A peer-to-peer stream comes straight from the consumer,
// whose hello proves nothing, so its addresses are the connection's own -- unless the
// tower trusted that consumer to name the end user (trusted).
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
