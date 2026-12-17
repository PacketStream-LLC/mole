package tower

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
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
	s.recordRelayedSession("sess", consumer, model.Tunnel{ID: "tun", ClientID: "exporter"}, "srv-a", "srv-b", false)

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

// A resent report, whose acknowledgement was lost, is acknowledged again but counted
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

// An exporting client's report is kept as peer-to-peer traffic of its own tunnels only,
// with the consumer taken from what the tower brokered. It cannot write rows for a
// tunnel it does not export or for a session the tower put through a server, and a
// server cannot report a peer-to-peer session as relayed.
func TestClientTrafficReportIsKeptAsPeerToPeer(t *testing.T) {
	s, sink := newTrafficTestTower(t)
	if err := s.db.Create(&model.Tunnel{ID: "theirs", ClientID: "consumer", Name: "theirs"}).Error; err != nil {
		t.Fatal(err)
	}
	consumer, _ := newTestConn("consumer", protocol.RoleClient)
	tunnel := model.Tunnel{ID: "tun", ClientID: "exporter"}
	s.recordRelayedSession("p2p", consumer, tunnel, "", "", false)
	s.recordRelayedSession("relayed", consumer, tunnel, "srv-a", "", false)

	ctx := context.Background()
	exporter, wire := newTestConn("exporter", protocol.RoleClient)
	s.handleTrafficReport(ctx, exporter, report(1,
		protocol.TrafficRecord{SessionID: "p2p", TunnelID: "tun", BytesUp: 10, BytesDown: 20, StreamsOpened: 1},
		// Brokered before a tower restart: still this client's tunnel, consumer unknown.
		protocol.TrafficRecord{SessionID: "forgotten", TunnelID: "tun", BytesUp: 3},
		protocol.TrafficRecord{SessionID: "p2p", TunnelID: "theirs", BytesUp: 999},
		protocol.TrafficRecord{SessionID: "relayed", TunnelID: "tun", BytesUp: 999},
	))
	srv, _ := newTestConn("srv-a", protocol.RoleServer)
	s.handleTrafficReport(ctx, srv, report(1,
		protocol.TrafficRecord{SessionID: "p2p", TunnelID: "tun", Leg: protocol.TrafficLegBoth, BytesUp: 999},
	))
	s.traffic.close()

	if envs := wire.envelopes(t); len(envs) != 1 || envs[0].Type != protocol.MsgTrafficReportAck {
		t.Fatalf("report was not acknowledged: %+v", envs)
	}
	if len(sink.events) != 2 {
		t.Fatalf("got %d events, want the two for the client's own tunnel: %+v", len(sink.events), sink.events)
	}
	for _, ev := range sink.events {
		if ev.Path != traffic.PathP2P || ev.ServerID != "" || ev.Leg != protocol.TrafficLegBoth ||
			ev.TunnelID != "tun" || ev.ExporterClientID != "exporter" || ev.OwnerID != "owner-exp" {
			t.Fatalf("event misattributed: %+v", ev)
		}
	}
	known, forgotten := sink.events[0], sink.events[1]
	if known.BytesUp != 10 || known.BytesDown != 20 || !known.Attributed ||
		known.ConsumerID != "consumer" || known.ConsumerOwnerID != "owner-con" {
		t.Fatalf("brokered session misattributed: %+v", known)
	}
	if forgotten.BytesUp != 3 || forgotten.Attributed || forgotten.ConsumerID != "" {
		t.Fatalf("forgotten session misattributed: %+v", forgotten)
	}
}

func TestBuildTrafficQueryType(t *testing.T) {
	now := time.Now().UTC()
	for in, want := range map[string]string{"": "", "combined": "", "relayed": traffic.PathRelayed, "p2p": traffic.PathP2P} {
		q, err := buildTrafficQuery(&queryTrafficInput{Type: in}, now)
		if err != nil || q.Path != want {
			t.Errorf("type %q gave path %q, %v; want %q", in, q.Path, err, want)
		}
	}
	if _, err := buildTrafficQuery(&queryTrafficInput{Type: "direct"}, now); err == nil {
		t.Error("an unknown type was accepted")
	}
}

// A client's claim that could not be stored is dropped at the door: a failed write is
// retried forever and would hold the servers' billed events behind it.
func TestClientTrafficReportThatCannotBeStoredIsDropped(t *testing.T) {
	s, sink := newTrafficTestTower(t)
	ctx := context.Background()
	exporter, _ := newTestConn("exporter", protocol.RoleClient)
	s.handleTrafficReport(ctx, exporter, report(1,
		protocol.TrafficRecord{SessionID: "huge-up", TunnelID: "tun", BytesUp: 1 << 63},
		protocol.TrafficRecord{SessionID: "huge-down", TunnelID: "tun", BytesDown: maxP2PReportBytes + 1},
		protocol.TrafficRecord{SessionID: strings.Repeat("s", 65), TunnelID: "tun", BytesUp: 1},
		protocol.TrafficRecord{SessionID: "nul\x00", TunnelID: "tun", BytesUp: 1},
		protocol.TrafficRecord{SessionID: "fine", TunnelID: "tun", BytesUp: maxP2PReportBytes},
	))
	srv, _ := newTestConn("srv-a", protocol.RoleServer)
	s.handleTrafficReport(ctx, srv, report(1,
		protocol.TrafficRecord{SessionID: "relayed", TunnelID: "tun", Leg: protocol.TrafficLegBoth, BytesUp: 7},
	))
	s.traffic.close()

	if len(sink.events) != 2 || sink.events[0].SessionID != "fine" ||
		sink.events[1].Path != traffic.PathRelayed || sink.events[1].BytesUp != 7 {
		t.Fatalf("got %+v, want the storable claim and the relayed event", sink.events)
	}
}

// A database from before the tunnel joined the traffic key loses the old unique index,
// which would refuse a second tunnel's row for one session.
func TestOpenDBDropsTheOldTrafficKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tower.db")
	db, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE UNIQUE INDEX " + oldTrafficMinuteKey + " ON traffic_minutes (bucket, session_id, server_id, leg)").Error; err != nil {
		t.Fatal(err)
	}
	if db, err = openDB(path); err != nil {
		t.Fatal(err)
	}
	if db.Migrator().HasIndex(&model.TrafficMinute{}, oldTrafficMinuteKey) {
		t.Fatal("the old key is still there")
	}
	store := traffic.NewGORM(db, 0)
	at := time.Now()
	for _, tunnel := range []string{"a", "b"} {
		if err := store.Write(context.Background(), []traffic.Event{{SessionID: "s", TunnelID: tunnel, Leg: protocol.TrafficLegBoth, WindowEnd: at}}); err != nil {
			t.Fatal(err)
		}
	}
}
