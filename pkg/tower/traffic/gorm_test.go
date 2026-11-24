package traffic

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/PacketStream-LLC/mole/internal/database"
	"github.com/PacketStream-LLC/mole/internal/model"
	"github.com/PacketStream-LLC/mole/internal/protocol"
)

func newTestGORM(t *testing.T) *GORM {
	t.Helper()
	db, err := database.Open(filepath.Join(t.TempDir(), "traffic.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&model.TrafficMinute{}); err != nil {
		t.Fatal(err)
	}
	g := NewGORM(db, 0)
	t.Cleanup(func() { _ = g.Close() })
	return g
}

var base = time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC)

func event(session, server string, leg protocol.TrafficLeg, at time.Time, up, down uint64) Event {
	return Event{
		ServerID: server, SessionID: session, TunnelID: "tun-" + session, Leg: leg,
		OwnerID: "owner-a", ConsumerID: "consumer-1", ConsumerOwnerID: "owner-b",
		BytesUp: up, BytesDown: down, StreamsOpened: 1,
		WindowStart: at.Add(-15 * time.Second), WindowEnd: at,
	}
}

// Reports for the same session, server, segment and minute accumulate into one row,
// both within a batch and across batches.
func TestGORMAccumulatesWithinTheMinute(t *testing.T) {
	g := newTestGORM(t)
	ctx := context.Background()
	if err := g.Write(ctx, []Event{
		event("s1", "srv", protocol.TrafficLegBoth, base.Add(10*time.Second), 100, 10),
		event("s1", "srv", protocol.TrafficLegBoth, base.Add(25*time.Second), 50, 5),
	}); err != nil {
		t.Fatal(err)
	}
	if err := g.Write(ctx, []Event{event("s1", "srv", protocol.TrafficLegBoth, base.Add(40*time.Second), 1, 1)}); err != nil {
		t.Fatal(err)
	}

	var rows []model.TrafficMinute
	if err := g.db.Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("got %d rows, want 1", len(rows))
	}
	if r := rows[0]; r.BytesUp != 151 || r.BytesDown != 16 || r.StreamsOpened != 3 || r.Bucket != base.Unix() {
		t.Fatalf("unexpected row %+v", r)
	}
}

func TestGORMQueryGroupsStepsAndScopes(t *testing.T) {
	g := newTestGORM(t)
	ctx := context.Background()
	events := []Event{
		event("s1", "srv-a", protocol.TrafficLegBoth, base.Add(30*time.Second), 100, 1),
		event("s1", "srv-a", protocol.TrafficLegBoth, base.Add(90*time.Minute), 200, 2),
		// A meshed session: the consumer side and the exporter side carry the same bytes.
		event("s2", "srv-a", protocol.TrafficLegConsumer, base.Add(time.Minute), 10, 1),
		event("s2", "srv-b", protocol.TrafficLegExporter, base.Add(time.Minute), 10, 1),
	}
	other := event("s3", "srv-a", protocol.TrafficLegBoth, base.Add(time.Minute), 1000, 0)
	other.OwnerID, other.ConsumerOwnerID = "owner-x", "owner-y"
	events = append(events, other)
	if err := g.Write(ctx, events); err != nil {
		t.Fatal(err)
	}

	consumerSide := []protocol.TrafficLeg{protocol.TrafficLegConsumer, protocol.TrafficLegBoth}
	q := Query{From: base, To: base.Add(3 * time.Hour), Legs: consumerSide, Scope: []string{"owner-a"}}

	rows, err := g.Query(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].BytesUp != 310 {
		t.Fatalf("total = %+v, want one row of 310 up (meshed session counted once, other owner hidden)", rows)
	}

	q.Step = time.Hour
	q.GroupBy = []Dim{DimTunnel}
	rows, err = g.Query(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]uint64{
		base.Format(time.RFC3339) + "/tun-s1":                100,
		base.Format(time.RFC3339) + "/tun-s2":                10,
		base.Add(time.Hour).Format(time.RFC3339) + "/tun-s1": 200,
	}
	if len(rows) != len(want) {
		t.Fatalf("got %d rows, want %d: %+v", len(rows), len(want), rows)
	}
	for _, r := range rows {
		key := r.Bucket.Format(time.RFC3339) + "/" + r.TunnelID
		if want[key] != r.BytesUp {
			t.Fatalf("row %s has %d up, want %d", key, r.BytesUp, want[key])
		}
	}

	// The consumer's owner sees the session it consumed, too.
	rows, err = g.Query(ctx, Query{From: base, To: base.Add(3 * time.Hour), Scope: []string{"owner-y"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].BytesUp != 1000 {
		t.Fatalf("consumer owner sees %+v, want its 1000 up", rows)
	}

	// Every server's work: the meshed session counts on both servers.
	rows, err = g.Query(ctx, Query{From: base, To: base.Add(3 * time.Hour), GroupBy: []Dim{DimServer}, SessionID: "s2"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("got %+v, want one row per server", rows)
	}

	// An empty scope sees nothing.
	rows, err = g.Query(ctx, Query{From: base, To: base.Add(3 * time.Hour), Scope: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("an empty scope saw %+v", rows)
	}
}

type flakySink struct {
	fail    int
	written [][]Event
}

func (f *flakySink) Write(_ context.Context, events []Event) error {
	if f.fail > 0 {
		f.fail--
		return context.DeadlineExceeded
	}
	f.written = append(f.written, events)
	return nil
}
func (f *flakySink) Close() error { return nil }

// A batch the sink refuses is retried before newer events, and the buffer refuses a
// report it cannot hold whole.
func TestPipelineRetriesInOrderAndPushesBack(t *testing.T) {
	sink := &flakySink{fail: 1}
	p := &Pipeline{sink: sink, maxBuffered: 3, batchSize: 2, kick: make(chan struct{}, 1)}

	if !p.Offer([]Event{{SessionID: "a"}, {SessionID: "b"}}) {
		t.Fatal("room for two was refused")
	}
	if p.Offer([]Event{{SessionID: "c"}, {SessionID: "d"}}) {
		t.Fatal("a report that does not fit was half-accepted")
	}
	p.flush(context.Background())
	if len(sink.written) != 0 || len(p.failed) != 2 {
		t.Fatalf("a failed batch was not kept for retry")
	}
	if !p.Offer([]Event{{SessionID: "c"}}) {
		t.Fatal("room for one was refused")
	}
	p.flush(context.Background())
	if len(sink.written) != 2 || sink.written[0][0].SessionID != "a" || sink.written[1][0].SessionID != "c" {
		t.Fatalf("written out of order: %+v", sink.written)
	}
}
