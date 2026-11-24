package server

import (
	"context"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/PacketStream-LLC/mole/internal/logs"
	"github.com/PacketStream-LLC/mole/internal/protocol"
)

// Relayed traffic accounting.
//
// A server is the only component that carries tunnel bytes, so it is the only place
// relayed traffic can be measured. Each bridged stream gets a meter: two atomic
// counters the copy loops add to after every write, and nothing else on the hot path.
// A collector walks the meters on a timer, takes what each has moved since the last
// walk, and reports those deltas to the tower, which decides who they belong to.
//
// Two properties are deliberate:
//
//   - A stream that ends is still reported. Its meter stays registered, marked closed,
//     until the next collection takes its final delta and only then drops it. A stream
//     that opens and closes between two collections is therefore counted, and so are
//     the last bytes of every stream.
//   - The counters are cumulative and the collector remembers what it already took, so
//     a slow or failed report never loses bytes: they are simply in the next delta.

// maxPendingTrafficReports bounds how many unacknowledged reports a server keeps while
// the tower is unreachable: an hour at the default interval. Past that the oldest are
// dropped, because a server that cannot reach its tower must not grow without bound.
const maxPendingTrafficReports = 240

// trafficReportTimeout bounds one report round trip.
const trafficReportTimeout = 10 * time.Second

// streamOrigin is where a consumer's stream came from and arrived, as the server it
// dialed saw the connection. It is zero on the exporter's segment.
type streamOrigin struct {
	src, dst netip.AddrPort
	protocol string
}

// originOf reads the origin of a stream that arrived on conn.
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

// addrPort returns an IP address and port, or the zero value for an address that has
// none, such as WebRTC's before ICE has selected a pair.
func addrPort(a net.Addr) netip.AddrPort {
	switch a := a.(type) {
	case *net.TCPAddr:
		return a.AddrPort()
	case *net.UDPAddr:
		return a.AddrPort()
	}
	return netip.AddrPort{}
}

// String forms an address the way StreamHello carries it, or "" for none.
func addrString(ap netip.AddrPort) string {
	if !ap.IsValid() {
		return ""
	}
	return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port()).String()
}

// streamMeter counts the bytes one bridged stream carries.
type streamMeter struct {
	sessionID string
	tunnelID  string
	leg       protocol.TrafficLeg
	origin    streamOrigin
	// denyReason is set on the meter of a stream that was refused. It carries no
	// bytes and is reported once, as a denial.
	denyReason string

	// up counts consumer -> exporter bytes and down the reverse. They are written by
	// the two copy loops and read by the collector, so they are atomic.
	up, down atomic.Uint64
	// closed is set once the bridge has returned, after which up and down are final.
	closed atomic.Bool

	// What the collector has already reported, and whether it reported the stream
	// opening. Only the collector touches these, under trafficMeter.mu.
	reportedUp, reportedDown uint64
	openReported             bool
}

// close marks the stream finished. Its counters are final from here on.
func (m *streamMeter) close() { m.closed.Store(true) }

// trafficMeter holds the meters of every stream this server is bridging, or has
// bridged since the last collection.
type trafficMeter struct {
	mu      sync.Mutex
	streams map[*streamMeter]struct{}
}

func newTrafficMeter() *trafficMeter {
	return &trafficMeter{streams: make(map[*streamMeter]struct{})}
}

// open registers a meter for a stream about to be bridged on the given segment.
func (t *trafficMeter) open(hello protocol.StreamHello, leg protocol.TrafficLeg, origin streamOrigin) *streamMeter {
	m := &streamMeter{sessionID: hello.SessionID, tunnelID: hello.TunnelID, leg: leg, origin: origin}
	t.mu.Lock()
	t.streams[m] = struct{}{}
	t.mu.Unlock()
	return m
}

// deny records a consumer stream this server refused, and why.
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

// trafficKey is what a record is merged by. The origin is part of it, so streams of
// one session from different addresses stay apart -- as do denials with different
// reasons.
type trafficKey struct {
	sessionID  string
	leg        protocol.TrafficLeg
	origin     streamOrigin
	denyReason string
}

// collect takes every meter's delta since the previous collection, merged per session
// and leg, and forgets the streams that have ended.
func (t *trafficMeter) collect() []protocol.TrafficRecord {
	t.mu.Lock()
	defer t.mu.Unlock()

	merged := make(map[trafficKey]*protocol.TrafficRecord)
	for m := range t.streams {
		// Read closed BEFORE the counters. Every add happens before the close, so a
		// stream seen closed here has counters that can no longer change, and its
		// delta taken below is its last one.
		closed := m.closed.Load()
		up, down := m.up.Load(), m.down.Load()

		key := trafficKey{sessionID: m.sessionID, leg: m.leg, origin: m.origin, denyReason: m.denyReason}
		rec, ok := merged[key]
		if !ok {
			rec = &protocol.TrafficRecord{
				SessionID: m.sessionID, TunnelID: m.tunnelID, Leg: m.leg,
				Protocol: m.origin.protocol, DenyReason: m.denyReason,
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
		// A long-lived idle stream has nothing new to say; reporting it every window
		// would only grow the tower's input.
		if rec.BytesUp == 0 && rec.BytesDown == 0 && rec.StreamsOpened == 0 && rec.StreamsClosed == 0 &&
			rec.StreamsDenied == 0 {
			continue
		}
		records = append(records, *rec)
	}
	return records
}

// meteredWriter counts what it writes into a meter counter.
//
// It wraps the WRITE side so the count is what actually left this server, not what was
// read and then failed to be delivered.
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

// trafficReporter sends collected traffic to the tower, keeping what the tower has not
// acknowledged so a dropped connection loses nothing.
type trafficReporter struct {
	meter *trafficMeter
	send  func(context.Context, protocol.TrafficReportPayload) error

	// mu serializes flushes: a timed one and the final one at drain must not interleave
	// their sequence numbers.
	mu          sync.Mutex
	pending     []protocol.TrafficReportPayload
	seq         uint64
	windowStart time.Time
}

func newTrafficReporter(meter *trafficMeter, send func(context.Context, protocol.TrafficReportPayload) error) *trafficReporter {
	now := time.Now().UTC()
	return &trafficReporter{
		meter: meter,
		send:  send,
		// Start from the clock rather than zero, so a restarted server's reports are
		// never mistaken by the tower for ones it has already taken.
		seq:         uint64(now.UnixNano()),
		windowStart: now,
	}
}

// flush collects the window that just ended and sends it along with anything still
// unacknowledged, oldest first. It stops at the first failure so the order the tower
// sees sequence numbers in never goes backwards.
func (r *trafficReporter) flush(ctx context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := time.Now().UTC()
	if records := r.meter.collect(); len(records) > 0 {
		r.seq++
		r.pending = append(r.pending, protocol.TrafficReportPayload{
			Seq:         r.seq,
			WindowStart: r.windowStart,
			WindowEnd:   now,
			Records:     records,
		})
	}
	r.windowStart = now

	if over := len(r.pending) - maxPendingTrafficReports; over > 0 {
		logs.Warnf("traffic: the tower has not acknowledged %d reports; dropping the oldest %d",
			len(r.pending), over)
		r.pending = append(r.pending[:0], r.pending[over:]...)
	}

	for len(r.pending) > 0 {
		sendCtx, cancel := context.WithTimeout(ctx, trafficReportTimeout)
		err := r.send(sendCtx, r.pending[0])
		cancel()
		if err != nil {
			logs.Debugf("traffic: report %d not delivered, keeping it for the next attempt: %v",
				r.pending[0].Seq, err)
			return
		}
		r.pending = r.pending[1:]
	}
}

// run flushes on every interval until ctx ends.
func (r *trafficReporter) run(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.flush(ctx)
		}
	}
}
