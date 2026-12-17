package server

import (
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"

	"github.com/PacketStream-LLC/mole/internal/protocol"
)

// Relayed traffic accounting. Each bridged stream has a meter the copy loops add to. A
// collector (agent.TrafficReporter) reports each meter's delta to the tower on a timer. A closed meter stays
// registered until its final delta is taken, and counters are cumulative, so a short
// stream or a failed report loses no bytes.

// streamOrigin is where a consumer's stream came from and arrived, as the server it
// dialed saw the connection. It is zero on the exporter's segment.
type streamOrigin struct {
	src, dst netip.AddrPort
	protocol string
}

func originOf(conn net.Conn) streamOrigin {
	o := streamOrigin{src: addrPort(conn.RemoteAddr()), dst: addrPort(conn.LocalAddr())}
	switch conn.RemoteAddr().(type) {
	case *net.TCPAddr:
		o.protocol = "tcp"
	case *net.UDPAddr:
		o.protocol = "udp"
	}
	return o
}

// addrPort returns the zero value for an address without an IP and port, such as
// WebRTC's before ICE has selected a pair.
func addrPort(a net.Addr) netip.AddrPort {
	switch a := a.(type) {
	case *net.TCPAddr:
		return a.AddrPort()
	case *net.UDPAddr:
		return a.AddrPort()
	}
	return netip.AddrPort{}
}

// addrString forms an address the way StreamHello carries it, or "" for none.
func addrString(ap netip.AddrPort) string {
	if !ap.IsValid() {
		return ""
	}
	return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port()).String()
}

type streamMeter struct {
	sessionID string
	tunnelID  string
	leg       protocol.TrafficLeg
	origin    streamOrigin
	zeroRated bool
	// denyReason is set on a refused stream, which is reported once as a denial.
	denyReason string

	// up counts consumer -> exporter bytes and down the reverse.
	up, down atomic.Uint64
	// closed is set once the bridge has returned, after which up and down are final.
	closed atomic.Bool

	// What the collector has already reported. Only the collector touches these, under
	// trafficMeter.mu.
	reportedUp, reportedDown uint64
	openReported             bool
}

func (m *streamMeter) close() { m.closed.Store(true) }

// trafficMeter holds the meters of every stream bridged since the last collection.
type trafficMeter struct {
	mu      sync.Mutex
	streams map[*streamMeter]struct{}
}

func newTrafficMeter() *trafficMeter {
	return &trafficMeter{streams: make(map[*streamMeter]struct{})}
}

func (t *trafficMeter) open(hello protocol.StreamHello, leg protocol.TrafficLeg, origin streamOrigin, zeroRated bool) *streamMeter {
	m := &streamMeter{sessionID: hello.SessionID, tunnelID: hello.TunnelID, leg: leg, origin: origin, zeroRated: zeroRated}
	t.mu.Lock()
	t.streams[m] = struct{}{}
	t.mu.Unlock()
	return m
}

func (t *trafficMeter) deny(hello protocol.StreamHello, origin streamOrigin, reason string) {
	m := &streamMeter{
		sessionID: hello.SessionID, tunnelID: hello.TunnelID, leg: protocol.TrafficLegConsumer,
		origin: origin, denyReason: reason,
	}
	m.closed.Store(true)
	t.mu.Lock()
	t.streams[m] = struct{}{}
	t.mu.Unlock()
}

// trafficKey is what records are merged by. Origin and deny reason are part of it, so
// streams from different addresses and denials for different reasons stay apart.
type trafficKey struct {
	sessionID  string
	leg        protocol.TrafficLeg
	origin     streamOrigin
	denyReason string
}

// collect takes every meter's delta since the previous collection, merged by
// trafficKey, and forgets the streams that have ended.
func (t *trafficMeter) collect() []protocol.TrafficRecord {
	t.mu.Lock()
	defer t.mu.Unlock()

	merged := make(map[trafficKey]*protocol.TrafficRecord)
	for m := range t.streams {
		// Read closed before the counters: every add happens before the close, so a stream
		// seen closed here has final counters.
		closed := m.closed.Load()
		up, down := m.up.Load(), m.down.Load()

		key := trafficKey{sessionID: m.sessionID, leg: m.leg, origin: m.origin, denyReason: m.denyReason}
		rec, ok := merged[key]
		if !ok {
			rec = &protocol.TrafficRecord{
				SessionID: m.sessionID, TunnelID: m.tunnelID, Leg: m.leg,
				Protocol: m.origin.protocol, DenyReason: m.denyReason, ZeroRated: m.zeroRated,
			}
			if src := m.origin.src; src.IsValid() {
				rec.SrcIP, rec.SrcPort = src.Addr().Unmap().String(), src.Port()
			}
			if dst := m.origin.dst; dst.IsValid() {
				rec.DstIP, rec.DstPort = dst.Addr().Unmap().String(), dst.Port()
			}
			merged[key] = rec
		}
		if m.denyReason != "" {
			rec.StreamsDenied++
			delete(t.streams, m)
			continue
		}
		rec.BytesUp += up - m.reportedUp
		rec.BytesDown += down - m.reportedDown
		m.reportedUp, m.reportedDown = up, down
		if !m.openReported {
			rec.StreamsOpened++
			m.openReported = true
		}
		if closed {
			rec.StreamsClosed++
			delete(t.streams, m)
		}
	}

	records := make([]protocol.TrafficRecord, 0, len(merged))
	for _, rec := range merged {
		// An idle stream has nothing to report.
		if rec.BytesUp == 0 && rec.BytesDown == 0 && rec.StreamsOpened == 0 && rec.StreamsClosed == 0 &&
			rec.StreamsDenied == 0 {
			continue
		}
		records = append(records, *rec)
	}
	return records
}

// meteredWriter wraps the write side, so the count is what left this server and not
// what was read and then failed to be delivered.
type meteredWriter struct {
	w io.Writer
	n *atomic.Uint64
}

func (mw meteredWriter) Write(p []byte) (int, error) {
	n, err := mw.w.Write(p)
	if n > 0 {
		mw.n.Add(uint64(n))
	}
	return n, err
}
