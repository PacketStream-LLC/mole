package transport

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/pires/go-proxyproto"
)

// proxyHeaderTimeout bounds the wait for a PROXY protocol header, so a silent
// connection cannot hold a goroutine. It matches go-proxyproto's default.
const proxyHeaderTimeout = 10 * time.Second

// RequireProxyHeaders wraps a listener behind an L4 load balancer that prefixes
// every connection with a PROXY protocol header (v1 or v2). A connection
// without one is refused. Accepted connections report the client the header
// names as remote and the address it reached as local.
func RequireProxyHeaders(ln net.Listener) net.Listener {
	return &proxyproto.Listener{
		Listener: ln,
		ConnPolicy: func(proxyproto.ConnPolicyOptions) (proxyproto.Policy, error) {
			return proxyproto.REQUIRE, nil
		},
		ReadHeaderTimeout: proxyHeaderTimeout,
	}
}

// ParseTrustedProxies parses a list of proxy IPs and CIDRs. A bare IP trusts
// only that address.
func ParseTrustedProxies(raw []string) ([]netip.Prefix, error) {
	out := make([]netip.Prefix, 0, len(raw))
	for _, entry := range raw {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if p, err := netip.ParsePrefix(entry); err == nil {
			out = append(out, p.Masked())
			continue
		}
		ip, err := netip.ParseAddr(entry)
		if err != nil {
			return nil, fmt.Errorf("trusted proxy %q is not an IP or CIDR", entry)
		}
		ip = ip.Unmap()
		out = append(out, netip.PrefixFrom(ip, ip.BitLen()))
	}
	return out, nil
}

// clientConn reports the client a trusted proxy named as its remote address.
type clientConn struct {
	net.Conn
	client net.Addr
}

func (c *clientConn) RemoteAddr() net.Addr { return c.client }

// withClient wraps conn to report client as its remote address; nil leaves it be.
func withClient(conn net.Conn, client net.Addr) net.Conn {
	if client == nil {
		return conn
	}
	return &clientConn{Conn: conn, client: client}
}

// forwardedClient returns the client behind trusted HTTP proxies, or nil to
// keep the connection's own remote address. X-Forwarded-For is read from the
// right: the rightmost entry that is not a trusted proxy is the client, and
// entries to its left are the client's own claim. Any other header
// (CF-Connecting-IP, X-Real-IP) holds one address and is taken as it is.
func forwardedClient(r *http.Request, trusted []netip.Prefix, header string) net.Addr {
	if len(trusted) == 0 {
		return nil
	}
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || !isTrustedProxy(peer.Addr(), trusted) {
		return nil
	}
	if header != "" && !strings.EqualFold(header, "X-Forwarded-For") {
		ip, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get(header)))
		if err != nil {
			return nil
		}
		return &net.TCPAddr{IP: ip.Unmap().AsSlice()}
	}
	var hops []string
	for _, v := range r.Header.Values("X-Forwarded-For") {
		hops = append(hops, strings.Split(v, ",")...)
	}
	for i := len(hops) - 1; i >= 0; i-- {
		ip, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			return nil
		}
		if !isTrustedProxy(ip, trusted) {
			return &net.TCPAddr{IP: ip.Unmap().AsSlice()}
		}
	}
	return nil
}

func isTrustedProxy(ip netip.Addr, trusted []netip.Prefix) bool {
	ip = ip.Unmap()
	for _, p := range trusted {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// WriteProxyHeader writes a PROXY protocol header of the given version (1 or 2)
// naming src as the client and dst as the address it reached. Without both
// addresses it writes a LOCAL header, since a receiver expecting PROXY protocol
// requires a header on every connection.
func WriteProxyHeader(w io.Writer, version byte, src, dst netip.AddrPort) error {
	if version != 1 && version != 2 {
		return fmt.Errorf("unknown PROXY protocol version %d", version)
	}
	header := &proxyproto.Header{Version: version, Command: proxyproto.LOCAL, TransportProtocol: proxyproto.UNSPEC}
	if src.IsValid() && dst.IsValid() {
		srcIP, dstIP := src.Addr().Unmap(), dst.Addr().Unmap()
		// Both ends of a header share one family, so a v4/v6 pair goes as v4-mapped v6.
		proto := proxyproto.TCPv4
		if !srcIP.Is4() || !dstIP.Is4() {
			proto = proxyproto.TCPv6
			srcIP, dstIP = netip.AddrFrom16(srcIP.As16()), netip.AddrFrom16(dstIP.As16())
		}
		header = &proxyproto.Header{
			Version:           version,
			Command:           proxyproto.PROXY,
			TransportProtocol: proto,
			SourceAddr:        &net.TCPAddr{IP: srcIP.AsSlice(), Port: int(src.Port())},
			DestinationAddr:   &net.TCPAddr{IP: dstIP.AsSlice(), Port: int(dst.Port())},
		}
	}
	_, err := header.WriteTo(w)
	return err
}

// AddrPort returns a TCP or UDP address as an address and port, or the zero
// value for an address that has none.
func AddrPort(a net.Addr) netip.AddrPort {
	switch a := a.(type) {
	case *net.TCPAddr:
		return a.AddrPort()
	case *net.UDPAddr:
		return a.AddrPort()
	}
	return netip.AddrPort{}
}
