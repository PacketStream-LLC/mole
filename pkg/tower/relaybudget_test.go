package tower

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/pkg/tower/traffic"
)

func TestRelayUsageCountsBilledBytesOnce(t *testing.T) {
	usage := relayUsage([]traffic.Event{
		{OwnerID: "a", Path: traffic.PathRelayed, Leg: protocol.TrafficLegBoth, BytesUp: 1, BytesDown: 2},
		// A meshed session: its consumer leg is billed, its exporter leg is the same bytes.
		{OwnerID: "a", Path: traffic.PathRelayed, Leg: protocol.TrafficLegConsumer, BytesUp: 10},
		{OwnerID: "a", Path: traffic.PathRelayed, Leg: protocol.TrafficLegExporter, BytesUp: 10},
		{OwnerID: "a", Path: traffic.PathP2P, Leg: protocol.TrafficLegBoth, BytesUp: 100},
		{OwnerID: "", Path: traffic.PathRelayed, Leg: protocol.TrafficLegBoth, BytesUp: 1000},
		{OwnerID: "b", Path: traffic.PathRelayed, Leg: protocol.TrafficLegBoth, BytesDown: 5},
	})
	if len(usage) != 2 || usage["a"] != 13 || usage["b"] != 5 {
		t.Fatalf("usage = %v, want a:13 b:5", usage)
	}
}

type fakeQuerier struct {
	used  uint64
	err   error
	calls int
	last  traffic.Query
}

func (f *fakeQuerier) Query(_ context.Context, q traffic.Query) ([]traffic.Row, error) {
	f.calls++
	f.last = q
	return []traffic.Row{{BytesUp: f.used / 2, BytesDown: f.used - f.used/2}}, f.err
}

func TestQuotaBudget(t *testing.T) {
	if _, err := newQuotaBudget(1, nil); err == nil {
		t.Fatal("a quota without a queryable store was accepted")
	}
	fq := &fakeQuerier{used: 1<<30 - 1}
	now := time.Date(2026, 12, 11, 5, 0, 0, 0, time.UTC)
	q, _ := newQuotaBudget(1, fq)
	q.now = func() time.Time { return now }
	ctx := context.Background()

	if err := q.Allow(ctx, "a"); err != nil {
		t.Fatalf("under the quota: %v", err)
	}
	if fq.last.OwnerID != "a" || fq.last.Path != traffic.PathRelayed ||
		!fq.last.From.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("query = %+v, want owner a, relayed, from the start of the month", fq.last)
	}

	fq.used = 1 << 30
	if err := q.Allow(ctx, "a"); err != nil || fq.calls != 1 {
		t.Fatalf("within the refresh window the cached usage should answer: err %v, calls %d", err, fq.calls)
	}
	now = now.Add(quotaRefresh)
	if err := q.Allow(ctx, "a"); err == nil {
		t.Fatal("a used-up quota allowed a relayed session")
	}

	// A store that cannot answer does not take every tunnel down.
	fq.err = errors.New("down")
	now = now.Add(quotaRefresh)
	if err := q.Allow(ctx, "b"); err != nil {
		t.Fatalf("an unreadable quota refused: %v", err)
	}
}
