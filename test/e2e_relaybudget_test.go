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
