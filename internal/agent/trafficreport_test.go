package agent

import (
	"context"
	"errors"
	"testing"

	"github.com/PacketStream-LLC/mole/internal/protocol"
)

// A report the tower did not acknowledge is resent, under the same sequence number,
// before anything newer, and nothing is lost meanwhile.
func TestTrafficReporterResendsUnacknowledgedInOrder(t *testing.T) {
	var (
		fail  bool
		sent  []protocol.TrafficReportPayload
		delta uint64
	)
	rep := NewTrafficReporter(func() []protocol.TrafficRecord {
		return []protocol.TrafficRecord{{SessionID: "s1", TunnelID: "t1", BytesUp: delta}}
	}, func(_ context.Context, p protocol.TrafficReportPayload) error {
		if fail {
			return errors.New("tower unreachable")
		}
		sent = append(sent, p)
		return nil
	})

	fail = true
	delta = 1
	rep.Flush(context.Background())
	delta = 2
	rep.Flush(context.Background())
	if len(rep.pending) != 2 {
		t.Fatalf("pending = %d, want 2", len(rep.pending))
	}

	fail = false
	delta = 4
	rep.Flush(context.Background())
	if len(sent) != 3 || len(rep.pending) != 0 {
		t.Fatalf("sent %d reports, %d pending; want 3 and 0", len(sent), len(rep.pending))
	}
	var total uint64
	for i, p := range sent {
		if i > 0 && p.Seq != sent[i-1].Seq+1 {
			t.Fatalf("sequence went %d -> %d", sent[i-1].Seq, p.Seq)
		}
		total += p.Records[0].BytesUp
	}
	if total != 7 {
		t.Fatalf("delivered %d bytes, want 7", total)
	}
}

// An empty window sends nothing, so a quiet agent does not spend sequence numbers.
func TestTrafficReporterSkipsEmptyWindows(t *testing.T) {
	calls := 0
	rep := NewTrafficReporter(func() []protocol.TrafficRecord { return nil },
		func(context.Context, protocol.TrafficReportPayload) error {
			calls++
			return nil
		})
	seq := rep.seq
	rep.Flush(context.Background())
	if calls != 0 || rep.seq != seq {
		t.Fatalf("an empty window was reported")
	}
}
