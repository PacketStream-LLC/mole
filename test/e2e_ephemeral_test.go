package e2e

// Ephemeral clients, and eviction.
//
// A client's identity normally outlives any single run: the tower keeps the row and an
// operator removes it. That is wrong for a client that is not coming back -- a one-shot
// container, a CI job -- which would leave a row behind on every run. --ephemeral makes
// such a client remove its own.
//
// The other direction matters too: deleting an agent must actually stop it, or it carries
// on serving an identity the tower no longer knows.

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/molesdk"
)

// clientCount reports how many clients the tower holds.
func clientCount(t *testing.T, ctx context.Context, towerURL, token string) int {
	t.Helper()
	list, status := apiGet[protocol.ListClientsResponse](t, ctx, towerURL, token, "/v1/clients")
	if status != http.StatusOK {
		t.Fatalf("GET /v1/clients: status %d", status)
	}
	return len(list.Clients)
}

// An ephemeral client removes its own row when it stops, so running it repeatedly leaves
// nothing behind.
func TestEphemeralClientRemovesItself(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := config.ClientConfig{
		TowerURL:  towerURL,
		Token:     token,
		Name:      "one-shot",
		Ephemeral: true,
	}

	const runs = 3
	for i := 0; i < runs; i++ {
		runCtx, stop := context.WithCancel(ctx)
		startClientCfg(t, runCtx, cfg)
		waitFor(t, func() bool { return clientCount(t, ctx, towerURL, token) == 1 },
			"the ephemeral client to register")
		stop()
		// The deletion happens as the run winds down, so wait for it rather than
		// assuming it completed the instant the context was cancelled.
		waitFor(t, func() bool { return clientCount(t, ctx, towerURL, token) == 0 },
			"the ephemeral client to remove itself")
	}

	if n := clientCount(t, ctx, towerURL, token); n != 0 {
		t.Fatalf("after %d ephemeral runs the tower holds %d clients, want 0", runs, n)
	}
}

// An ephemeral client persists no id, so nothing is left naming an identity it deleted.
func TestEphemeralClientPersistsNoIdentity(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	stateFile := filepath.Join(t.TempDir(), "client.state.json")
	runCtx, stop := context.WithCancel(ctx)
	startClientCfg(t, runCtx, config.ClientConfig{
		TowerURL:  towerURL,
		Token:     token,
		Name:      "one-shot",
		Ephemeral: true,
		// Deliberately SET: an ephemeral client must ignore it rather than write an id
		// it is about to delete.
		StateFile: stateFile,
	})
	waitFor(t, func() bool { return clientCount(t, ctx, towerURL, token) == 1 },
		"the ephemeral client to register")
	stop()

	st, err := config.LoadState(stateFile)
	if err != nil {
		t.Fatalf("load state: %v", err)
	}
	if st.ID != "" {
		t.Errorf("an ephemeral client persisted the id %q, which it deletes on exit", st.ID)
	}
}

// An ordinary client keeps its row, which is the contrast that makes --ephemeral a
// choice rather than a default.
func TestOrdinaryClientKeepsItsIdentity(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	runCtx, stop := context.WithCancel(ctx)
	startClientCfg(t, runCtx, config.ClientConfig{
		TowerURL:  towerURL,
		Token:     token,
		Name:      "laptop",
		StateFile: filepath.Join(t.TempDir(), "client.state.json"),
	})
	waitFor(t, func() bool { return clientCount(t, ctx, towerURL, token) == 1 },
		"the client to register")
	stop()

	// Give it as long as the ephemeral case gets to remove itself, then confirm it did
	// not: an absence proven only by checking immediately would prove nothing.
	time.Sleep(500 * time.Millisecond)
	if n := clientCount(t, ctx, towerURL, token); n != 1 {
		t.Fatalf("an ordinary client's row did not survive its run: the tower holds %d", n)
	}
}

// Deleting a SERVER stops it, rather than leaving it serving an identity the tower no
// longer knows.
//
// A server that carried on would hold a tunnel listener and its exporters open for a row
// that is gone, accepting connections nothing can be brokered to.
func TestDeletingAServerStopsIt(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := startServerAgentAsync(t, ctx, towerURL, token, "doomed")

	var serverID string
	waitFor(t, func() bool {
		list, _ := apiGet[protocol.ListServersResponse](t, ctx, towerURL, token, "/v1/servers")
		for _, s := range list.Servers {
			if s.Name == "doomed" && s.Connected {
				serverID = s.ID
				return true
			}
		}
		return false
	}, "the server to connect")

	if got := apiDelete(t, ctx, towerURL, token, "/v1/servers/"+serverID); got != http.StatusNoContent {
		t.Fatalf("delete server: status %d, want 204", got)
	}

	select {
	case <-done:
		// Stopped, which is the point.
	case <-time.After(10 * time.Second):
		t.Fatal("the server kept running after the tower deleted it, so it is serving an " +
			"identity the tower no longer knows")
	}
}

// A short-lived SDK connection (what `mole list` and `mole connect` use) is ephemeral:
// it outlives several leases by renewing them, and leaves no row once closed.
func TestEphemeralSDKClientRenewsAndRemovesItself(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	const lease = 300 * time.Millisecond
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token, Ephemeral: config.Duration(lease)})
	ctx := context.Background()

	c, err := molesdk.Connect(ctx, molesdk.Options{TowerURL: towerURL, Token: token, Ephemeral: true})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	time.Sleep(4 * lease)
	select {
	case <-c.Closed():
		t.Fatal("ephemeral client was reaped: its lease was not renewed")
	default:
	}
	if _, err := c.ListTunnels(ctx, ""); err != nil {
		t.Fatalf("list tunnels after several leases: %v", err)
	}
	list, _ := apiGet[protocol.ListClientsResponse](t, ctx, towerURL, token, "/v1/clients")
	if len(list.Clients) != 1 || !list.Clients[0].Ephemeral {
		t.Fatalf("tower holds %+v while connected, want one ephemeral client", list.Clients)
	}

	_ = c.Close()
	waitFor(t, func() bool { return clientCount(t, ctx, towerURL, token) == 0 },
		"the closed ephemeral client to remove itself")
}
