package transport

import (
	"net"
	"sync"
	"time"

	"github.com/pion/datachannel"
	"github.com/pion/webrtc/v4"
)

// maxMessage bounds one SCTP message.
//
// 16 KiB is the interoperable limit for WebRTC data channels: browsers and several
// SCTP stacks refuse or fragment larger messages. Writes are split to stay under it.
const maxMessage = 16 * 1024

// dataChannelConn adapts a detached WebRTC data channel to net.Conn.
//
// It exists so yamux -- and therefore everything above the transport -- runs unchanged
// over WebRTC. Two mismatches have to be bridged:
//
// MESSAGE vs STREAM. SCTP preserves message boundaries: a Read returns exactly one
// message and fails with io.ErrShortBuffer if the caller's buffer is smaller. yamux is
// a byte-stream consumer that reads whatever size it likes, so an undersized read
// would destroy the connection rather than return fewer bytes. Read therefore keeps a
// leftover buffer and hands out partial messages.
//
// SIZE LIMIT. A single write larger than maxMessage may be rejected outright, so
// writes are chunked. yamux frames are far smaller than this in practice, but a large
// io.Copy buffer would otherwise hit it.
//
// The addressing half of net.Conn has no meaningful answer for SCTP over ICE; see
// LocalAddr.
type dataChannelConn struct {
	rw datachannel.ReadWriteCloserDeadliner
	dc *webrtc.DataChannel
	pc *webrtc.PeerConnection

	// buf holds the remainder of a message that did not fit the caller's buffer.
	// Guarded by readMu: net.Conn permits one reader, but the invariant is worth
	// enforcing rather than assuming.
	readMu sync.Mutex
	buf    []byte
}

func newDataChannelConn(rw datachannel.ReadWriteCloserDeadliner, dc *webrtc.DataChannel, pc *webrtc.PeerConnection) *dataChannelConn {
	return &dataChannelConn{rw: rw, dc: dc, pc: pc}
}

// Read returns bytes from the pending message first, and only reads a new message
// when the buffer is drained. This is what converts SCTP's message semantics into the
// stream semantics yamux requires.
func (c *dataChannelConn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	c.readMu.Lock()
	defer c.readMu.Unlock()

	if len(c.buf) == 0 {
		// Read a whole message into a buffer that is always large enough, so
		// io.ErrShortBuffer cannot occur regardless of what the caller asked for.
		msg := make([]byte, maxMessage)
		n, err := c.rw.Read(msg)
		if n == 0 {
			return 0, err
		}
		c.buf = msg[:n]
		// A read error alongside data is reported on the next call, once the data has
		// been delivered.
	}

	n := copy(p, c.buf)
	c.buf = c.buf[n:]
	if len(c.buf) == 0 {
		c.buf = nil
	}
	return n, nil
}

// Write splits oversized payloads so no single SCTP message exceeds maxMessage.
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

// LocalAddr/RemoteAddr report the candidate pair ICE selected: the UDP (or TCP)
// address on each end that the bytes actually flow between. Through TURN the remote
// is the relay's.
//
// Nothing in mole routes on these -- peers are identified by agent id -- but traffic
// statistics record them. ICE may move to another pair mid-connection, so each call
// reports the current one, and the placeholder before a pair is selected.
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

// Deadlines are required by net.Conn and genuinely used: yamux sets them for its
// keepalives, and pipe() sets one to unblock a stalled copy.
//
// pion exposes read and write deadlines separately, so SetDeadline applies both. It
// reports the read error first but still sets the write deadline, so one failure
// cannot leave the two halves inconsistent.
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
