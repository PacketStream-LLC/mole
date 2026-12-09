package agent

import (
	"context"
	"sync"
	"time"

	"github.com/PacketStream-LLC/mole/internal/logs"
	"github.com/PacketStream-LLC/mole/internal/protocol"
)

// maxPendingTrafficReports is how many unacknowledged reports are kept while the tower
// is unreachable, an hour at the default interval. Past that the oldest are dropped.
const maxPendingTrafficReports = 240

// TrafficReportTimeout bounds one report's wait for the tower's acknowledgement.
const TrafficReportTimeout = 10 * time.Second

// TrafficReporter sends collected traffic to the tower and keeps what the tower has not
// acknowledged. A server reports what it relayed with it and a client what it served
// peer to peer.
type TrafficReporter struct {
	// collect takes every delta since it was last called.
	collect func() []protocol.TrafficRecord
	send    func(context.Context, protocol.TrafficReportPayload) error

	// mu serializes flushes: a timed one and the final one at drain must not interleave
	// their sequence numbers.
	mu          sync.Mutex
	pending     []protocol.TrafficReportPayload
	seq         uint64
	windowStart time.Time
}

func NewTrafficReporter(collect func() []protocol.TrafficRecord, send func(context.Context, protocol.TrafficReportPayload) error) *TrafficReporter {
	now := time.Now().UTC()
	return &TrafficReporter{
		collect: collect,
		send:    send,
		// Start from the clock, so the tower does not mistake a restarted agent's reports for
		// ones it has already taken.
		seq:         uint64(now.UnixNano()),
		windowStart: now,
	}
}

// Flush sends the window that ended plus anything unacknowledged, oldest first. It
// stops at the first failure so the tower never sees sequence numbers go backwards.
func (r *TrafficReporter) Flush(ctx context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := time.Now().UTC()
	if records := r.collect(); len(records) > 0 {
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
		sendCtx, cancel := context.WithTimeout(ctx, TrafficReportTimeout)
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

func (r *TrafficReporter) Run(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.Flush(ctx)
		}
	}
}
