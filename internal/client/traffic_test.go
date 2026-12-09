package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/gorilla/websocket"
)

// Each collection carries only what moved since the last one, a session with a stream
// still open stays for the next, and one whose streams all ended is reported once more
// and forgotten.
func TestP2PMeterReportsDeltasPerSession(t *testing.T) {
	m := newP2PMeter()
	a := m.begin("sess-a", "tun")
	a2 := m.begin("sess-a", "tun")
	b := m.begin("sess-b", "tun")
	a.up.Add(10)
	a2.down.Add(3)
	b.up.Add(1)
	m.end(b)

	first := map[string]protocol.TrafficRecord{}
	for _, r := range m.collect() {
		first[r.SessionID] = r
	}
	if r := first["sess-a"]; r.BytesUp != 10 || r.BytesDown != 3 || r.StreamsOpened != 2 || r.StreamsClosed != 0 || r.TunnelID != "tun" {
		t.Fatalf("sess-a first report: %+v", r)
	}
	if r := first["sess-b"]; r.BytesUp != 1 || r.StreamsOpened != 1 || r.StreamsClosed != 1 {
		t.Fatalf("sess-b first report: %+v", r)
	}

	a.up.Add(5)
	m.end(a)
	m.end(a2)
	second := m.collect()
	if len(second) != 1 || second[0].SessionID != "sess-a" || second[0].BytesUp != 5 || second[0].BytesDown != 0 ||
		second[0].StreamsOpened != 0 || second[0].StreamsClosed != 2 {
		t.Fatalf("second report: %+v", second)
	}
	if third := m.collect(); len(third) != 0 || len(m.sessions) != 0 {
		t.Fatalf("ended sessions were kept or reported again: %+v, %d kept", third, len(m.sessions))
	}
}

// With the report turned off nothing is counted per session, and serving is unaffected.
func TestP2PMeterOffCountsNothing(t *testing.T) {
	c := New(config.ClientConfig{DisableTrafficReport: true})
	if c.p2pTraffic != nil {
		t.Fatal("a meter exists with the report turned off")
	}
	c.p2pTraffic.end(c.p2pTraffic.begin("s", "t"))
}

// A tower from before clients reported traffic answers the report with a refusal. The
// client must take that as final: one report, no more, and the RPC channel stays up.
func TestOlderTowerIsSentOneTrafficReport(t *testing.T) {
	var reports, dials atomic.Int32
	upgrader := websocket.Upgrader{}
	tower := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/clients":
			_ = json.NewEncoder(w).Encode(protocol.RegisterClientResponse{ID: "c1"})
		case strings.HasSuffix(r.URL.Path, "/rpc"):
			ws, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer ws.Close()
			dials.Add(1)
			for {
				var env protocol.Envelope
				if ws.ReadJSON(&env) != nil {
					return
				}
				reply := protocol.Envelope{ID: env.ID}
				switch env.Type {
				case protocol.MsgHello:
					reply.Type = protocol.MsgHelloAck
					reply.Payload, _ = json.Marshal(protocol.HelloAckPayload{ProtocolVersion: protocol.ProtocolVersion})
				case protocol.MsgPing:
					reply.Type = protocol.MsgPong
				case protocol.MsgTrafficReport:
					reports.Add(1)
					reply.Type = protocol.MsgError
					reply.Payload, _ = json.Marshal(protocol.ErrorPayload{Message: protocol.TrafficReportServerOnly})
				default:
					continue
				}
				_ = ws.WriteJSON(reply)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer tower.Close()

	c := New(config.ClientConfig{
		TowerURL: tower.URL, Name: "new-client", DisableWebRTC: true,
		StateFile: filepath.Join(t.TempDir(), "state.json"),
	})
	c.trafficInterval = 20 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.Run(ctx) }()

	// Traffic keeps arriving after the refusal, as it would on a busy client.
	deadline := time.Now().Add(5 * time.Second)
	for i := 0; reports.Load() == 0 || i < 20; i++ {
		if time.Now().After(deadline) {
			t.Fatal("the client never reported")
		}
		s := c.p2pTraffic.begin("sess", "tun")
		s.up.Add(1)
		c.p2pTraffic.end(s)
		time.Sleep(20 * time.Millisecond)
	}
	if !c.trafficRefused.Load() {
		t.Fatal("the refusal was not remembered")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("the client stopped with an error: %v", err)
	}
	if got := reports.Load(); got != 1 {
		t.Errorf("the tower was sent %d traffic reports, want 1", got)
	}
	if got := dials.Load(); got != 1 {
		t.Errorf("the client dialed the tower %d times, want 1: the refusal must not cost the channel", got)
	}
}
