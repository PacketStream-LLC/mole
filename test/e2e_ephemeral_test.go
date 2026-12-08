package e2e

// Ephemeral clients remove their own row on shutdown, for one-shot containers and CI
// jobs. Deleting an agent from the tower must also stop it.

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

func clientCount(t *testing.T, ctx context.Context, towerURL, token string) int {
	t.Helper()
	list, status := apiGet[protocol.ListClientsResponse](t, ctx, towerURL, token, "/v1/clients")
	if status != http.StatusOK {
		t.Fatalf("GET /v1/clients: status %d", status)
	}
	return len(list.Clients)
}

// An ephemeral client removes its own row when it stops.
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
		// The deletion happens as the run winds down, after the context is cancelled.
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
		// Set on purpose: an ephemeral client must ignore it.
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

// An ordinary client keeps its row.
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

	// Give it as long as the ephemeral case gets to remove itself.
	time.Sleep(500 * time.Millisecond)
	if n := clientCount(t, ctx, towerURL, token); n != 1 {
		t.Fatalf("an ordinary client's row did not survive its run: the tower holds %d", n)
	}
}

// Deleting a server stops it.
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
		// The server stopped.
	case <-time.After(10 * time.Second):
		t.Fatal("the server kept running after the tower deleted it, so it is serving an " +
			"identity the tower no longer knows")
	}
}

// A short-lived SDK connection (what `mole list` and `mole connect` use) is ephemeral: it
// outlives several leases by renewing them, and leaves no row once closed.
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
