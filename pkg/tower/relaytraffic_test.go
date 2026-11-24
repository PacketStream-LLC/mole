package tower

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/PacketStream-LLC/mole/internal/model"
	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/pkg/tower/traffic"
)

type recordingSink struct {
	mu     sync.Mutex
	events []traffic.Event
}

func (r *recordingSink) Write(_ context.Context, events []traffic.Event) error {
	r.mu.Lock()
	r.events = append(r.events, events...)
	r.mu.Unlock()
	return nil
}
func (r *recordingSink) Close() error { return nil }

func newTrafficTestTower(t *testing.T) (*Server, *recordingSink) {
	t.Helper()
	db, err := openDB(filepath.Join(t.TempDir(), "tower.db"))
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []any{
		&model.Client{ID: "exporter", OwnerID: "owner-exp"},
		&model.Client{ID: "consumer", OwnerID: "owner-con"},
		&model.Tunnel{ID: "tun", ClientID: "exporter", Name: "web"},
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	sink := &recordingSink{}
	s := &Server{db: db, hub: newHub(), traffic: &trafficState{
		pipe:    traffic.NewPipeline(sink),
		ledger:  newSessionLedger(),
		lastSeq: map[string]uint64{},
	}}
	return s, sink
}

func report(seq uint64, records ...protocol.TrafficRecord) protocol.Envelope {
	now := time.Now().UTC()
	payload, _ := json.Marshal(protocol.TrafficReportPayload{
		Seq: seq, WindowStart: now.Add(-15 * time.Second), WindowEnd: now, Records: records,
	})
	return protocol.Envelope{Type: protocol.MsgTrafficReport, ID: "r", Payload: payload}
}

// The tower attributes a session from what it brokered, not from the server, and
// drops a report from a server it did not put on that segment.
func TestTrafficReportIsAttributedFromTheLedger(t *testing.T) {
	s, sink := newTrafficTestTower(t)
	consumer, _ := newTestConn("consumer", protocol.RoleClient)
	s.recordRelayedSession("sess", consumer, model.Tunnel{ID: "tun", ClientID: "exporter"}, "srv-a", "srv-b")

	ctx := context.Background()
	entry, entryWire := newTestConn("srv-a", protocol.RoleServer)
	s.handleTrafficReport(ctx, entry, report(1,
		protocol.TrafficRecord{SessionID: "sess", TunnelID: "tun", Leg: protocol.TrafficLegConsumer, BytesUp: 10},
		// srv-a was not the exporter-side server; this record is forged or confused.
		protocol.TrafficRecord{SessionID: "sess", TunnelID: "tun", Leg: protocol.TrafficLegExporter, BytesUp: 999},
		// Nor did the session run end to end on one server.
		protocol.TrafficRecord{SessionID: "sess", TunnelID: "tun", Leg: protocol.TrafficLegBoth, BytesUp: 999},
	))
	stranger, _ := newTestConn("srv-c", protocol.RoleServer)
	s.handleTrafficReport(ctx, stranger, report(1,
		protocol.TrafficRecord{SessionID: "sess", TunnelID: "tun", Leg: protocol.TrafficLegConsumer, BytesUp: 999},
	))
	s.traffic.close()

	if envs := entryWire.envelopes(t); len(envs) != 1 || envs[0].Type != protocol.MsgTrafficReportAck {
		t.Fatalf("report was not acknowledged: %+v", envs)
	}
	if len(sink.events) != 1 {
		t.Fatalf("got %d events, want only the legitimate one: %+v", len(sink.events), sink.events)
	}
	ev := sink.events[0]
	if ev.BytesUp != 10 || ev.ServerID != "srv-a" || !ev.Attributed ||
		ev.OwnerID != "owner-exp" || ev.ConsumerID != "consumer" || ev.ConsumerOwnerID != "owner-con" ||
		ev.ExporterClientID != "exporter" {
		t.Fatalf("event misattributed: %+v", ev)
	}
}

// A resent report -- its acknowledgement was lost -- is acknowledged again but counted
// once. A session the tower has forgotten is still kept, attributed by its tunnel.
func TestTrafficReportDeduplicatesAndFallsBackToTheTunnel(t *testing.T) {
	s, sink := newTrafficTestTower(t)
	srv, wire := newTestConn("srv-a", protocol.RoleServer)
	rec := protocol.TrafficRecord{SessionID: "forgotten", TunnelID: "tun", Leg: protocol.TrafficLegBoth, BytesDown: 7}

	ctx := context.Background()
	s.handleTrafficReport(ctx, srv, report(5, rec))
	s.handleTrafficReport(ctx, srv, report(5, rec))
	s.handleTrafficReport(ctx, srv, report(4, rec))
	s.traffic.close()

	if acks := len(wire.envelopes(t)); acks != 3 {
		t.Fatalf("got %d acks, want 3", acks)
	}
	if len(sink.events) != 1 {
		t.Fatalf("got %d events, want 1", len(sink.events))
	}
	ev := sink.events[0]
	if ev.Attributed || ev.OwnerID != "owner-exp" || ev.ExporterClientID != "exporter" || ev.ConsumerID != "" {
		t.Fatalf("fallback attribution wrong: %+v", ev)
	}
}

func TestBuildTrafficQuery(t *testing.T) {
	now := time.Date(2026, 10, 12, 12, 0, 0, 0, time.UTC)
	q, err := buildTrafficQuery(&queryTrafficInput{Step: "1h", GroupBy: "tunnel,server"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if !q.From.Equal(now.Add(-24*time.Hour)) || q.Step != time.Hour || len(q.GroupBy) != 2 {
		t.Fatalf("unexpected query %+v", q)
	}
	if len(q.Legs) != 2 {
		t.Fatalf("default should count the consumer side only, got %v", q.Legs)
	}
	for _, bad := range []queryTrafficInput{
		{Step: "30s"},
		{Step: "90s"},
		{GroupBy: "colour"},
		{Leg: "entry"},
		{From: "2026-10-12T13:00:00Z"},
	} {
		if _, err := buildTrafficQuery(&bad, now); err == nil {
			t.Fatalf("%+v was accepted", bad)
		}
	}
}
