package transport

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/pion/datachannel"
	"github.com/pion/transport/v4/packetio"
	"github.com/pion/webrtc/v4"

	"github.com/PacketStream-LLC/mole/internal/logs"
)

// UDP tunnels. One stream carries one flow, the datagrams between one sender and the
// target: each is put on the stream behind its 2-byte length, which any server relays
// without knowing. A stream is ordered and resends, so a lost packet holds up every later
// one. Peer to peer there is a better way, a second data channel that does neither, shared
// by the connection's flows and tagged by flow. A flow uses it once it is open and the
// stream until then, and reads from both.

// MaxDatagram is the largest payload a UDP datagram can have over IPv4.
const MaxDatagram = 65507

const (
	// datagramChannel labels the lossy data channel.
	datagramChannel = "mole-datagrams"
	// recvLimit is how many bytes of a flow wait for a slow reader before they are dropped.
	recvLimit = 1 << 20
	// sendLimit is how much may wait to be sent on the lossy channel. Beyond it datagrams
	// are dropped, or they would arrive too late to be of use.
	sendLimit = 1 << 20
)

// DatagramConn is a flow of a UDP tunnel as a net.Conn. Like a UDP socket, a Write sends
// one datagram and a Read returns one, cut to the buffer it is given. A Write that fails,
// at its deadline too, ends the flow.
type DatagramConn struct {
	net.Conn // the flow's stream

	mux  *datagramMux
	flow uint32

	recv    *packetio.Buffer
	reading sync.Once
	writeMu sync.Mutex
}

// NewDatagramConn carries a UDP tunnel's datagrams over a stream. The stream's handshake
// must be over before the first Read.
func NewDatagramConn(stream net.Conn) *DatagramConn {
	recv := packetio.NewBuffer()
	recv.SetLimitSize(recvLimit)
	return &DatagramConn{Conn: stream, recv: recv}
}

// OpenFlow also receives on the session's lossy channel, where it has one, and returns the
// number the far end must be told. Zero means there is none.
func (c *DatagramConn) OpenFlow(sess Session) uint32 {
	s, ok := sess.(*webrtcSession)
	if !ok {
		return 0
	}
	s.datagrams.open()
	c.mux, c.flow = s.datagrams, s.datagrams.add(c)
	return c.flow
}

// JoinFlow is the far end's OpenFlow, with the number it was told.
func (c *DatagramConn) JoinFlow(sess Session, flow uint32) {
	if s, ok := sess.(*webrtcSession); ok && flow != 0 {
		c.mux, c.flow = s.datagrams, flow
		s.datagrams.set(flow, c)
	}
}

// readStream moves what arrives on the stream to recv, and ends the flow with the stream.
func (c *DatagramConn) readStream() {
	defer c.recv.Close()
	var size [2]byte
	buf := make([]byte, MaxDatagram)
	for {
		if _, err := io.ReadFull(c.Conn, size[:]); err != nil {
			return
		}
		n := int(binary.BigEndian.Uint16(size[:]))
		if n > len(buf) {
			return
		}
		if _, err := io.ReadFull(c.Conn, buf[:n]); err != nil {
			return
		}
		// A full buffer drops the datagram, as a socket's does.
		_, _ = c.recv.Write(buf[:n])
	}
}

func (c *DatagramConn) Read(p []byte) (int, error) {
	c.reading.Do(func() { go c.readStream() })
	n, err := c.recv.Read(p)
	if errors.Is(err, io.ErrShortBuffer) {
		err = nil
	}
	return n, err
}

func (c *DatagramConn) Write(p []byte) (int, error) {
	if len(p) > MaxDatagram {
		return 0, fmt.Errorf("transport: datagram of %d bytes is over %d: %w", len(p), MaxDatagram, syscall.EMSGSIZE)
	}
	if c.mux != nil && c.mux.send(c.flow, p) {
		return len(p), nil
	}
	framed := make([]byte, 2+len(p))
	binary.BigEndian.PutUint16(framed, uint16(len(p)))
	copy(framed[2:], p)
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if _, err := c.Conn.Write(framed); err != nil {
		// Part of the frame may be on the stream, and everything after it would be misread.
		_ = c.Close()
		return 0, err
	}
	return len(p), nil
}

func (c *DatagramConn) Close() error {
	if c.mux != nil {
		c.mux.remove(c.flow, c)
	}
	_ = c.recv.Close()
	return c.Conn.Close()
}

func (c *DatagramConn) SetDeadline(t time.Time) error {
	_ = c.recv.SetReadDeadline(t)
	return c.Conn.SetWriteDeadline(t)
}

func (c *DatagramConn) SetReadDeadline(t time.Time) error { return c.recv.SetReadDeadline(t) }

// refusals are the errors ICMP leaves on a connected UDP socket about a datagram it sent: no
// one listening, too big for the path, filtered. The next one may get through.
var refusals = []error{
	syscall.ECONNREFUSED, syscall.EMSGSIZE, syscall.EHOSTUNREACH, syscall.ENETUNREACH,
	syscall.EHOSTDOWN, syscall.ENOPROTOOPT,
}

// CopyDatagrams is io.Copy for datagrams: one Read is one Write, an empty one included, and
// an error that belongs to one datagram does not end it. It returns once src is done.
func CopyDatagrams(dst io.Writer, src io.Reader) {
	buf := make([]byte, MaxDatagram)
	for {
		n, err := src.Read(buf)
		if slices.ContainsFunc(refusals, func(r error) bool { return errors.Is(err, r) }) {
			continue
		}
		if err != nil {
			return
		}
		if _, err := dst.Write(buf[:n]); errors.Is(err, net.ErrClosed) || errors.Is(err, os.ErrDeadlineExceeded) {
			return
		}
	}
}

// webrtcSession is a session whose peer connection can carry datagrams beside it.
type webrtcSession struct {
	Session
	datagrams *datagramMux
}

// datagramMux shares one lossy data channel between a connection's flows. A message on it is
// the flow's 4-byte number and one datagram.
type datagramMux struct {
	pc *webrtc.PeerConnection
	// opened is spent on the connection's one channel, whichever side creates it.
	opened sync.Once

	mu    sync.RWMutex
	flows map[uint32]*DatagramConn
	last  uint32
	// dc and rw are nil until the channel is open, and again once it is not.
	dc *webrtc.DataChannel
	rw datachannel.ReadWriteCloserDeadliner
}

func newDatagramMux(pc *webrtc.PeerConnection) *datagramMux {
	return &datagramMux{pc: pc, flows: make(map[uint32]*DatagramConn)}
}

// open creates the channel, once, on the side that dialed. Without it the flows stay on
// their streams.
func (m *datagramMux) open() {
	m.opened.Do(func() {
		ordered, resend := false, uint16(0)
		dc, err := m.pc.CreateDataChannel(datagramChannel, &webrtc.DataChannelInit{Ordered: &ordered, MaxRetransmits: &resend})
		if err != nil {
			logs.Debugf("webrtc: no channel for datagrams, they go over the stream: %v", err)
			return
		}
		m.attach(dc)
	})
}

// accept takes the channel the far end created, and no second one.
func (m *datagramMux) accept(dc *webrtc.DataChannel) {
	taken := true
	m.opened.Do(func() {
		taken = false
		m.attach(dc)
	})
	if taken {
		_ = dc.Close()
	}
}

func (m *datagramMux) attach(dc *webrtc.DataChannel) {
	dc.OnOpen(func() {
		rw, err := dc.DetachWithDeadline()
		if err != nil {
			logs.Debugf("webrtc: detach the channel for datagrams: %v", err)
			return
		}
		m.mu.Lock()
		m.dc, m.rw = dc, rw
		m.mu.Unlock()
		go m.receive(rw)
	})
}

func (m *datagramMux) receive(rw datachannel.ReadWriteCloserDeadliner) {
	buf := make([]byte, 4+MaxDatagram)
	for {
		n, err := rw.Read(buf)
		if err != nil {
			m.mu.Lock()
			m.dc, m.rw = nil, nil
			m.mu.Unlock()
			// Larger than any datagram, so not from mole. It stays queued, and would hold up
			// the rest of the connection.
			if errors.Is(err, io.ErrShortBuffer) {
				_ = m.pc.Close()
			}
			return
		}
		if n < 4 {
			continue
		}
		m.mu.RLock()
		c := m.flows[binary.BigEndian.Uint32(buf)]
		m.mu.RUnlock()
		if c != nil {
			_, _ = c.recv.Write(buf[4:n])
		}
	}
}

// send reports whether the datagram was dealt with: sent, or dropped for a full queue.
func (m *datagramMux) send(flow uint32, p []byte) bool {
	m.mu.RLock()
	dc, rw := m.dc, m.rw
	m.mu.RUnlock()
	if rw == nil {
		return false
	}
	if dc.BufferedAmount() > sendLimit {
		return true
	}
	msg := make([]byte, 4+len(p))
	binary.BigEndian.PutUint32(msg, flow)
	copy(msg[4:], p)
	_, err := rw.Write(msg)
	return err == nil
}

func (m *datagramMux) add(c *DatagramConn) uint32 {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.last++
	m.flows[m.last] = c
	return m.last
}

func (m *datagramMux) set(flow uint32, c *DatagramConn) {
	m.mu.Lock()
	m.flows[flow] = c
	m.mu.Unlock()
}

func (m *datagramMux) remove(flow uint32, c *DatagramConn) {
	m.mu.Lock()
	if m.flows[flow] == c {
		delete(m.flows, flow)
	}
	m.mu.Unlock()
}
