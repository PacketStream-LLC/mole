package transport

import (
	"net"
	"sync"
	"time"

	"github.com/pion/datachannel"
	"github.com/pion/webrtc/v4"
)

// maxMessage bounds one SCTP message. 16 KiB is the interoperable limit for
// WebRTC data channels.
const maxMessage = 16 * 1024

// dataChannelConn adapts a detached WebRTC data channel to net.Conn so yamux
// runs over it. SCTP is message-based: a Read into a buffer smaller than the
// message fails, so Read buffers the remainder, and Write chunks to maxMessage.
type dataChannelConn struct {
	rw datachannel.ReadWriteCloserDeadliner
	dc *webrtc.DataChannel
	pc *webrtc.PeerConnection

	// buf holds the rest of a message that did not fit the caller's buffer.
	// Guarded by readMu.
	readMu sync.Mutex
	buf    []byte
}

func newDataChannelConn(rw datachannel.ReadWriteCloserDeadliner, dc *webrtc.DataChannel, pc *webrtc.PeerConnection) *dataChannelConn {
	return &dataChannelConn{rw: rw, dc: dc, pc: pc}
}

// Read drains the pending message before reading a new one.
func (c *dataChannelConn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	c.readMu.Lock()
	defer c.readMu.Unlock()

	if len(c.buf) == 0 {
		// The buffer fits any message, so io.ErrShortBuffer cannot occur.
		msg := make([]byte, maxMessage)
		n, err := c.rw.Read(msg)
		if n == 0 {
			return 0, err
		}
		c.buf = msg[:n]
		// A read error alongside data is reported on the next call.
	}

	n := copy(p, c.buf)
	c.buf = c.buf[n:]
	if len(c.buf) == 0 {
		c.buf = nil
	}
	return n, nil
}

// Write splits payloads so no SCTP message exceeds maxMessage.
func (c *dataChannelConn) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		chunk := p
		if len(chunk) > maxMessage {
			chunk = chunk[:maxMessage]
		}
		n, err := c.rw.Write(chunk)
		written += n
		if err != nil {
			return written, err
		}
		p = p[n:]
	}
	return written, nil
}

func (c *dataChannelConn) Close() error {
	err := c.rw.Close()
	_ = c.dc.Close()
	_ = c.pc.Close()
	return err
}

// LocalAddr and RemoteAddr report the candidate pair ICE currently has
// selected, or a placeholder before one is. Through TURN the remote is the
// relay's. Only traffic statistics use them.
func (c *dataChannelConn) LocalAddr() net.Addr  { return c.pairAddr(true) }
func (c *dataChannelConn) RemoteAddr() net.Addr { return c.pairAddr(false) }

func (c *dataChannelConn) pairAddr(local bool) net.Addr {
	sctp := c.pc.SCTP()
	if sctp == nil || sctp.Transport() == nil || sctp.Transport().ICETransport() == nil {
		return webrtcAddr{}
	}
	pair, err := sctp.Transport().ICETransport().GetSelectedCandidatePair()
	if err != nil || pair == nil {
		return webrtcAddr{}
	}
	cand := pair.Remote
	if local {
		cand = pair.Local
	}
	if cand == nil {
		return webrtcAddr{}
	}
	ip := net.ParseIP(cand.Address)
	if ip == nil {
		// An mDNS candidate names a host, not an address.
		return webrtcAddr{}
	}
	if cand.Protocol == webrtc.ICEProtocolTCP {
		return &net.TCPAddr{IP: ip, Port: int(cand.Port)}
	}
	return &net.UDPAddr{IP: ip, Port: int(cand.Port)}
}

// SetDeadline sets both halves even if the read half fails, so they cannot end
// up inconsistent. yamux keepalives rely on deadlines.
func (c *dataChannelConn) SetDeadline(t time.Time) error {
	rErr := c.rw.SetReadDeadline(t)
	wErr := c.rw.SetWriteDeadline(t)
	if rErr != nil {
		return rErr
	}
	return wErr
}

func (c *dataChannelConn) SetReadDeadline(t time.Time) error  { return c.rw.SetReadDeadline(t) }
func (c *dataChannelConn) SetWriteDeadline(t time.Time) error { return c.rw.SetWriteDeadline(t) }

type webrtcAddr struct{}

func (webrtcAddr) Network() string { return NameWebRTC }
func (webrtcAddr) String() string  { return "webrtc" }

var (
	_ net.Conn = (*dataChannelConn)(nil)
	_ net.Addr = webrtcAddr{}
)
