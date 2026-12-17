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

// Peer-to-peer rows are stored apart from relayed ones, so a query for one type never
// counts the other and a query for both can tell them apart.
func TestGORMKeepsPathsApart(t *testing.T) {
	g := newTestGORM(t)
	ctx := context.Background()
	relayed := event("s1", "srv", protocol.TrafficLegBoth, base, 100, 10)
	relayed.Path = PathRelayed
	p2p := event("s2", "", protocol.TrafficLegBoth, base, 7, 5)
	p2p.Path = PathP2P
	if err := g.Write(ctx, []Event{relayed, p2p}); err != nil {
		t.Fatal(err)
	}

	q := Query{From: base.Add(-time.Hour), To: base.Add(time.Hour)}
	for path, want := range map[string]uint64{"": 107, PathRelayed: 100, PathP2P: 7} {
		q.Path = path
		rows, err := g.Query(ctx, q)
		if err != nil || len(rows) != 1 || rows[0].BytesUp != want {
			t.Errorf("path %q: got %+v, %v; want %d bytes up", path, rows, err, want)
		}
	}
	q.Path, q.GroupBy = "", []Dim{DimType}
	rows, err := g.Query(ctx, q)
	if err != nil || len(rows) != 2 {
		t.Fatalf("grouped by type: %+v, %v", rows, err)
	}
	for _, r := range rows {
		if want := map[string]uint64{PathRelayed: 100, PathP2P: 7}[r.Type]; r.BytesUp != want {
			t.Errorf("type %q has %d bytes up, want %d", r.Type, r.BytesUp, want)
		}
	}
}

// A table from before peer-to-peer was counted migrates itself, and what it held is
// relayed.
func TestGORMMigratesExistingRowsAsRelayed(t *testing.T) {
	g := newTestGORM(t)
	ctx := context.Background()
	if err := g.db.Exec("ALTER TABLE traffic_minutes DROP COLUMN path").Error; err != nil {
		t.Fatal(err)
	}
	if err := g.db.Exec("INSERT INTO traffic_minutes (bucket, session_id, server_id, leg, bytes_up) VALUES (?, 'old', 'srv', 'both', 42)",
		base.Unix()).Error; err != nil {
		t.Fatal(err)
	}
	if err := g.db.AutoMigrate(&model.TrafficMinute{}); err != nil {
		t.Fatal(err)
	}
	rows, err := g.Query(ctx, Query{From: base.Add(-time.Hour), To: base.Add(time.Hour), Path: PathRelayed})
	if err != nil || len(rows) != 1 || rows[0].BytesUp != 42 {
		t.Fatalf("the old row is not relayed: %+v, %v", rows, err)
	}
	if rows, _ := g.Query(ctx, Query{From: base.Add(-time.Hour), To: base.Add(time.Hour), Path: PathP2P}); len(rows) != 0 {
		t.Fatalf("the old row reads as peer-to-peer: %+v", rows)
	}
}

// A peer-to-peer session id may be only the reporting client's word, so two clients
// naming the same session for their own tunnels keep their own rows.
func TestGORMKeepsTunnelsApartForOneSession(t *testing.T) {
	g := newTestGORM(t)
	ctx := context.Background()
	mine := event("s1", "", protocol.TrafficLegBoth, base, 10, 0)
	mine.Path = PathP2P
	theirs := mine
	theirs.TunnelID, theirs.OwnerID, theirs.BytesUp = "tun-other", "owner-x", 1<<40
	for _, batch := range [][]Event{{mine, theirs}, {theirs, mine}} {
		if err := g.Write(ctx, batch); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := g.Query(ctx, Query{From: base.Add(-time.Hour), To: base.Add(time.Hour), OwnerID: "owner-a"})
	if err != nil || len(rows) != 1 || rows[0].BytesUp != 20 {
		t.Fatalf("owner-a's row took another reporter's bytes: %+v, %v", rows, err)
	}
}

// A counter stops at its largest value instead of failing the write, which would hold
// every later batch, billed events included, behind it.
func TestGORMCountersDoNotOverflow(t *testing.T) {
	g := newTestGORM(t)
	ctx := context.Background()
	huge := event("s1", "", protocol.TrafficLegBoth, base, 1<<62, 0)
	huge.Path = PathP2P
	for range 3 {
		if err := g.Write(ctx, []Event{huge}); err != nil {
			t.Fatal(err)
		}
	}
	var row model.TrafficMinute
	if err := g.db.First(&row).Error; err != nil || row.BytesUp != 1<<63-1 || row.BytesDown != 0 {
		t.Fatalf("got %+v, %v; want bytes up held at the largest value", row, err)
	}
}

// A query tells zero-rated traffic from the rest, and names the rest "standard".
func TestGORMQueryByRating(t *testing.T) {
	g := newTestGORM(t)
	ctx := context.Background()
	zero := event("s1", "srv", protocol.TrafficLegBoth, base, 100, 0)
	zero.Rating = RatingZero
	if err := g.Write(ctx, []Event{zero, event("s2", "srv", protocol.TrafficLegBoth, base, 7, 0)}); err != nil {
		t.Fatal(err)
	}
	q := Query{From: base.Add(-time.Hour), To: base.Add(time.Hour), GroupBy: []Dim{DimRating}}
	rows, err := g.Query(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]uint64{}
	for _, r := range rows {
		got[r.Rating] = r.BytesUp
	}
	if len(got) != 2 || got[RatingZero] != 100 || got[RatingStandard] != 7 {
		t.Fatalf("by rating = %v", got)
	}
	for rating, want := range map[string]uint64{RatingZero: 100, RatingStandard: 7} {
		rows, err := g.Query(ctx, Query{From: q.From, To: q.To, Rating: rating})
		if err != nil || len(rows) != 1 || rows[0].BytesUp != want {
			t.Errorf("rating=%s: %v, %v; want %d", rating, rows, err, want)
		}
	}
}

// A denial that does not know its session is zero-rated shares that session's row, and
// must not turn the bytes into billed ones, whichever comes first.
func TestGORMRatingSurvivesADenial(t *testing.T) {
	g := newTestGORM(t)
	ctx := context.Background()
	denial := event("s1", "srv", protocol.TrafficLegConsumer, base, 0, 0)
	denial.StreamsDenied = 1
	zero := event("s1", "srv", protocol.TrafficLegConsumer, base, 100, 0)
	zero.Rating = RatingZero
	for _, batch := range [][]Event{{denial, zero}, {denial}, {zero, denial}} {
		if err := g.Write(ctx, batch); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := g.Query(ctx, Query{From: base.Add(-time.Hour), To: base.Add(time.Hour), GroupBy: []Dim{DimRating}})
	if err != nil || len(rows) != 1 || rows[0].Rating != RatingZero || rows[0].BytesUp != 200 {
		t.Fatalf("rows = %+v, %v; want 200 zero-rated bytes", rows, err)
	}
}
