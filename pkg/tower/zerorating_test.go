package tower

import (
	"context"
	"testing"

	"github.com/PacketStream-LLC/mole/internal/model"
	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/pkg/tower/traffic"
)

func TestZeroRatedMatchesEveryPartyOfASession(t *testing.T) {
	s, _ := newTrafficTestTower(t)
	exporter, _ := newTestConn("exporter", protocol.RoleClient)
	exporter.userID = "exp-user"
	s.hub.add(exporter)
	client, _ := newTestConn("consumer", protocol.RoleClient)
	client.userID = "con-user"
	server, _ := newTestConn("consumer-srv", protocol.RoleServer)

	for _, c := range []struct {
		kind, id string
		consumer *rpcConn
		want     bool
	}{
		{protocol.ZeroRatingClient, "consumer", client, true},
		{protocol.ZeroRatingClient, "exporter", client, true},
		{protocol.ZeroRatingServer, "entry", client, true},
		{protocol.ZeroRatingServer, "peer", client, true},
		{protocol.ZeroRatingServer, "consumer-srv", server, true},
		{protocol.ZeroRatingUser, "con-user", client, true},
		{protocol.ZeroRatingUser, "exp-user", client, true},
		{protocol.ZeroRatingUser, "someone-else", client, false},
		// An id of one kind says nothing about another.
		{protocol.ZeroRatingServer, "consumer", client, false},
		{protocol.ZeroRatingClient, "consumer-srv", server, false},
	} {
		rule := model.ZeroRating{Kind: c.kind, SubjectID: c.id}
		if err := s.db.Create(&rule).Error; err != nil {
			t.Fatal(err)
		}
		if got := s.zeroRated(context.Background(), c.consumer, "exporter", "entry", "peer"); got != c.want {
			t.Errorf("%s %s: zero-rated = %t, want %t", c.kind, c.id, got, c.want)
		}
		if err := deleteZeroRating(s.db, c.kind, c.id); err != nil {
			t.Fatal(err)
		}
	}
	if s.zeroRated(context.Background(), client, "exporter", "entry", "peer") {
		t.Error("a session with no rule left is zero-rated")
	}
}

// The rating of a session comes from the tower's ledger, and from the server when the
// tower has forgotten the session or the server is too old to say.
func TestTrafficReportKeepsTheRating(t *testing.T) {
	s, sink := newTrafficTestTower(t)
	consumer, _ := newTestConn("consumer", protocol.RoleClient)
	tunnel := model.Tunnel{ID: "tun", ClientID: "exporter"}
	s.recordRelayedSession("zero", consumer, tunnel, "srv", "", true)
	s.recordRelayedSession("billed", consumer, tunnel, "srv", "", false)

	srv, _ := newTestConn("srv", protocol.RoleServer)
	rec := func(session string, zero bool) protocol.TrafficRecord {
		return protocol.TrafficRecord{SessionID: session, TunnelID: "tun", Leg: protocol.TrafficLegBoth, BytesUp: 1, ZeroRated: zero}
	}
	s.handleTrafficReport(context.Background(), srv, report(1,
		rec("zero", false), rec("billed", false), rec("forgotten-zero", true), rec("forgotten", false)))
	s.traffic.close()

	got := map[string]string{}
	for _, e := range sink.events {
		got[e.SessionID] = e.Rating
	}
	want := map[string]string{"zero": traffic.RatingZero, "billed": "", "forgotten-zero": traffic.RatingZero, "forgotten": ""}
	for id, rating := range want {
		if r, ok := got[id]; !ok || r != rating {
			t.Errorf("session %s rated %q (stored %t), want %q", id, r, ok, rating)
		}
	}
	if w := toWire(relayedSession{zeroRated: true}).session(); !w.zeroRated {
		t.Error("the cluster ledger loses the rating")
	}
}
