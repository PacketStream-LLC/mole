package e2e

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/towerclient"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/molesdk"
	"github.com/PacketStream-LLC/mole/pkg/tower"
)

// spendableBudget is a relay budget a test can run out.
type spendableBudget struct {
	spent   atomic.Bool
	charged atomic.Uint64
}

func (b *spendableBudget) Allow(context.Context, string) error {
	if b.spent.Load() {
		return errors.New("relay credit is used up")
	}
	return nil
}

func (b *spendableBudget) Charge(_ context.Context, usage map[string]uint64) {
	for _, n := range usage {
		b.charged.Add(n)
	}
}

// TestSpentRelayBudgetCutsRelayedSessions runs a relay budget out under an open relayed
// connection and expects that connection to be cut, and a new one refused with the
// budget's reason.
func TestSpentRelayBudgetCutsRelayedSessions(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	budget := &spendableBudget{}
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token}, tower.WithRelayBudget(budget))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startServerAgentCfg(t, ctx, config.ServerConfig{
		TowerURL:      towerURL,
		Token:         token,
		Name:          "server",
		StateFile:     filepath.Join(t.TempDir(), "server.state.json"),
		WSListen:      "127.0.0.1:0",
		TrafficReport: trafficReportEvery,
	})
	startExporter(t, ctx, towerURL, token, "exporter", echoAddr, molesdk.ModeRelayed)

	consumer := connectSDK(t, ctx, molesdk.Options{
		TowerURL:  towerURL,
		Token:     token,
		StateFile: filepath.Join(t.TempDir(), "consumer.state.json"),
	})
	defer consumer.Close()
	tunnelID := waitForTunnel(t, ctx, consumer, "echo")

	conn := dialTunnel(t, ctx, consumer, tunnelID)
	defer conn.Close()
	pump(t, conn, 4096)
	waitFor(t, func() bool { return budget.charged.Load() >= 2*4096 }, "the relayed bytes to be charged")

	// The budget runs out. The bytes that follow are charged, and that is when the
	// tower notices and cuts.
	budget.spent.Store(true)
	var cutErr error
	buf := make([]byte, 1)
	for deadline := time.Now().Add(10 * time.Second); cutErr == nil && time.Now().Before(deadline); {
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		if _, cutErr = conn.Write([]byte("m")); cutErr == nil {
			_, cutErr = conn.Read(buf)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if cutErr == nil {
		t.Fatal("the open relayed connection outlived its owner's relay budget")
	}
	// A stall is not a cut.
	var netErr net.Error
	if errors.As(cutErr, &netErr) && netErr.Timeout() {
		t.Fatalf("the relayed connection stalled instead of being cut: %v", cutErr)
	}

	// The consumer still holds the old ticket; the server has forgotten it, so the
	// consumer asks the tower again and is told why.
	_, err := consumer.Dial(ctx, tunnelID)
	if err == nil {
		t.Fatal("a relayed dial succeeded with the relay budget used up")
	}
	if !strings.Contains(err.Error(), "relay credit is used up") {
		t.Fatalf("the refusal should carry the budget's reason, got: %v", err)
	}
}

// TestSpentRelayBudgetLeavesPeerToPeer checks that an owner with no relay budget still
// reaches its "direct" tunnel, peer to peer.
func TestSpentRelayBudgetLeavesPeerToPeer(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	budget := &spendableBudget{}
	budget.spent.Store(true)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token}, tower.WithRelayBudget(budget))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startServerAgent(t, ctx, towerURL, token, "server")
	startExporterP2P(t, ctx, towerURL, token, "exporter", echoAddr, molesdk.ModeDirect)

	consumer := connectSDK(t, ctx, molesdk.Options{
		TowerURL:  towerURL,
		Token:     token,
		StateFile: filepath.Join(t.TempDir(), "consumer.state.json"),
	})
	defer consumer.Close()

	conn := dialTunnel(t, ctx, consumer, waitForTunnel(t, ctx, consumer, "echo"))
	defer conn.Close()
	roundTrip(t, conn, []byte("peer to peer costs no relay budget"))
	if got := conn.LocalAddr().Network(); got != "udp" {
		t.Errorf("byte path ran over %q, want the ICE pair's \"udp\"", got)
	}
}

// TestZeroRatedConsumerOutlivesTheBudget exempts one consumer. Its relayed bytes are not
// charged, its open connection survives the cut that ends everyone else's, and it can
// still dial with the budget used up.
func TestZeroRatedConsumerOutlivesTheBudget(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	budget := &spendableBudget{}
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token}, tower.WithRelayBudget(budget))
	rest := towerclient.NewREST(towerURL, auth.BearerAuthorizer(token))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startServerAgentCfg(t, ctx, config.ServerConfig{
		TowerURL:      towerURL,
		Token:         token,
		Name:          "server",
		StateFile:     filepath.Join(t.TempDir(), "server.state.json"),
		WSListen:      "127.0.0.1:0",
		TrafficReport: trafficReportEvery,
	})
	startExporter(t, ctx, towerURL, token, "exporter", echoAddr, molesdk.ModeRelayed)

	exemptState := filepath.Join(t.TempDir(), "exempt.state.json")
	exempt := connectSDK(t, ctx, molesdk.Options{TowerURL: towerURL, Token: token, StateFile: exemptState})
	defer exempt.Close()
	billed := connectSDK(t, ctx, molesdk.Options{
		TowerURL: towerURL, Token: token, StateFile: filepath.Join(t.TempDir(), "billed.state.json"),
	})
	defer billed.Close()
	exemptID := clientIDFromState(t, exemptState)
	if _, err := rest.SetZeroRating(ctx, protocol.SetZeroRatingRequest{Kind: protocol.ZeroRatingClient, ID: exemptID}); err != nil {
		t.Fatalf("zero-rate the consumer: %v", err)
	}

	tunnelID := waitForTunnel(t, ctx, exempt, "echo")
	free := dialTunnel(t, ctx, exempt, tunnelID)
	defer free.Close()
	pump(t, free, 4096)
	zeroRows := func() uint64 {
		resp, err := rest.QueryTraffic(ctx, map[string][]string{"rating": {"zero"}, "group_by": {"rating"}})
		if err != nil || len(resp.Rows) != 1 || resp.Rows[0].Rating != "zero" {
			return 0
		}
		return resp.Rows[0].BytesUp + resp.Rows[0].BytesDown
	}
	waitFor(t, func() bool { return zeroRows() >= 2*4096 }, "the zero-rated bytes to be recorded")
	if got := budget.charged.Load(); got != 0 {
		t.Fatalf("%d zero-rated bytes were charged", got)
	}

	// Someone else runs the owner's budget out, and the cut ends that connection.
	paid := dialTunnel(t, ctx, billed, tunnelID)
	defer paid.Close()
	budget.spent.Store(true)
	_ = paid.SetDeadline(time.Now().Add(15 * time.Second))
	var err error
	for buf := make([]byte, 1); err == nil; time.Sleep(50 * time.Millisecond) {
		if _, err = paid.Write([]byte("m")); err == nil {
			_, err = paid.Read(buf)
		}
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		t.Fatalf("the billed connection was not cut: %v", err)
	}
	if _, err := billed.Dial(ctx, tunnelID); err == nil {
		t.Fatal("the billed consumer dialed with the budget used up")
	}

	_ = free.SetDeadline(time.Now().Add(10 * time.Second))
	pump(t, free, 1024)
	again := dialTunnel(t, ctx, exempt, tunnelID)
	defer again.Close()
	pump(t, again, 1024)

	// Deleting the client takes its rule along.
	if err := rest.DeleteClient(ctx, exemptID); err != nil {
		t.Fatal(err)
	}
	if list, err := rest.ListZeroRatings(ctx); err != nil || len(list.ZeroRatings) != 0 {
		t.Fatalf("rules after the client was deleted: %+v, %v", list, err)
	}
}

// TestZeroRatingNeedsAnAdmin checks the owner of a client cannot stop paying for it.
func TestZeroRatingNeedsAnAdmin(t *testing.T) {
	t.Parallel()
	const admin, owner = "admin-token", "owner-token"
	towerURL := startTower(t, config.TowerConfig{}, tower.WithResolver(localResolver(t, map[string]auth.Principal{
		admin: {Admin: true, OwnerID: "ops", UserID: "root"},
		owner: {OwnerID: "acme", UserID: "alice"},
	})))
	ctx := context.Background()

	state := filepath.Join(t.TempDir(), "c.state.json")
	registerClientAs(t, ctx, config.ClientConfig{TowerURL: towerURL, Name: "c", StateFile: state}, auth.BearerAuthorizer(owner))
	req := protocol.SetZeroRatingRequest{Kind: protocol.ZeroRatingClient, ID: clientIDFromState(t, state), Note: "n"}

	mine := towerclient.NewREST(towerURL, auth.BearerAuthorizer(owner))
	if _, err := mine.SetZeroRating(ctx, req); err == nil || !strings.Contains(err.Error(), "403") {
		t.Errorf("an owner set a zero rating: %v", err)
	}
	if err := mine.DeleteZeroRating(ctx, req.Kind, req.ID); err == nil || !strings.Contains(err.Error(), "403") {
		t.Errorf("an owner deleted a zero rating: %v", err)
	}
	if _, err := mine.ListZeroRatings(ctx); err == nil || !strings.Contains(err.Error(), "403") {
		t.Errorf("an owner listed the zero ratings: %v", err)
	}

	rest := towerclient.NewREST(towerURL, auth.BearerAuthorizer(admin))
	for range 2 {
		if _, err := rest.SetZeroRating(ctx, req); err != nil {
			t.Fatalf("set: %v", err)
		}
		req.Note = "changed"
	}
	list, err := rest.ListZeroRatings(ctx)
	if err != nil || len(list.ZeroRatings) != 1 || list.ZeroRatings[0].Note != "changed" || list.ZeroRatings[0].Name != "c" {
		t.Fatalf("list = %+v, %v", list, err)
	}
	// The owner sees that the client is exempt.
	if cs, err := mine.ListClients(ctx, ""); err != nil || len(cs.Clients) != 1 || !cs.Clients[0].ZeroRated {
		t.Errorf("the owner's list = %+v, %v", cs, err)
	}
	if _, err := rest.SetZeroRating(ctx, protocol.SetZeroRatingRequest{Kind: protocol.ZeroRatingServer, ID: req.ID}); err == nil {
		t.Error("a client's id was accepted as a server's")
	}
	// A user id is the provider's, with whatever characters it uses.
	odd := protocol.SetZeroRatingRequest{Kind: protocol.ZeroRatingUser, ID: "auth0|a/b c&d"}
	if _, err := rest.SetZeroRating(ctx, odd); err != nil {
		t.Fatal(err)
	}
	if err := rest.DeleteZeroRating(ctx, odd.Kind, odd.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := rest.ListZeroRatings(ctx); len(list.ZeroRatings) != 1 {
		t.Errorf("the user's rule was not deleted: %+v", list)
	}
}
