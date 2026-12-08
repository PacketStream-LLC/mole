package e2e

// Client identity: the tower allocates client ids, and refuses one it never issued.
// Tunnel configuration is keyed to the id, so a client must not be able to assert one.

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/towerclient"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/tower"
)

// Presenting no id gets one allocated; presenting that one again re-attaches to it.
func TestTowerAllocatesTheClientID(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})
	ctx := context.Background()

	rest := towerclient.NewREST(towerURL, auth.BearerAuthorizer(token))

	first, err := rest.RegisterClient(ctx, protocol.RegisterClientRequest{Name: "laptop"})
	if err != nil {
		t.Fatalf("register with no id: %v", err)
	}
	if first.ID == "" {
		t.Fatal("the tower issued no client id")
	}

	again, err := rest.RegisterClient(ctx, protocol.RegisterClientRequest{ID: first.ID, Name: "laptop"})
	if err != nil {
		t.Fatalf("re-register with the issued id: %v", err)
	}
	if again.ID != first.ID {
		t.Fatalf("re-registering changed the id: %s then %s", first.ID, again.ID)
	}
}

// An id the tower never issued is refused, not created.
func TestClientCannotInventItsOwnID(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})
	ctx := context.Background()

	rest := towerclient.NewREST(towerURL, auth.BearerAuthorizer(token))

	_, err := rest.RegisterClient(ctx, protocol.RegisterClientRequest{
		ID:   "invented-by-the-client",
		Name: "impostor",
	})
	if err == nil {
		t.Fatal("the tower accepted an id it never issued")
	}
	if !towerclient.NotFound(err) {
		t.Fatalf("want a 404 for an unknown id, got: %v", err)
	}

	// No row was created for it either.
	list, status := apiGet[protocol.ListClientsResponse](t, ctx, towerURL, token, "/v1/clients")
	if status != http.StatusOK {
		t.Fatalf("GET /v1/clients: status %d", status)
	}
	for _, c := range list.Clients {
		if c.ID == "invented-by-the-client" {
			t.Fatal("a refused registration still created a client row")
		}
	}
}

// One owner cannot register as another owner's client. The assignment carries targets, so
// that would disclose where their services live.
func TestClientIDCannotBeClaimedAcrossOwners(t *testing.T) {
	t.Parallel()
	echoAddr := startEchoServer(t)
	resolver := localResolver(t, map[string]auth.Principal{
		"token-a": {OwnerID: "owner-a", UserID: "user-a"},
		"token-b": {OwnerID: "owner-b", UserID: "user-b"},
	})
	towerURL := startTower(t, config.TowerConfig{}, tower.WithResolver(resolver))
	ctx := context.Background()

	restA := towerclient.NewREST(towerURL, auth.BearerAuthorizer("token-a"))
	a, err := restA.RegisterClient(ctx, protocol.RegisterClientRequest{Name: "owner-a-laptop"})
	if err != nil {
		t.Fatalf("register owner A's client: %v", err)
	}
	// Owner A's tunnel, with the target that must not leak.
	if _, err := restA.CreateTunnel(ctx, protocol.CreateTunnelRequest{
		ClientID: a.ID,
		Name:     "secret",
		Target:   echoAddr,
	}); err != nil {
		t.Fatalf("define owner A's tunnel: %v", err)
	}

	restB := towerclient.NewREST(towerURL, auth.BearerAuthorizer("token-b"))
	resp, err := restB.RegisterClient(ctx, protocol.RegisterClientRequest{ID: a.ID, Name: "thief"})
	if err == nil {
		for _, tun := range resp.Tunnels {
			if tun.Target != "" {
				t.Fatalf("owner B claimed owner A's client and was handed target %q", tun.Target)
			}
		}
		t.Fatal("owner B registered as owner A's client")
	}
	if !towerclient.NotFound(err) {
		t.Fatalf("want a 404 for another owner's client id, got: %v", err)
	}
}

// A client whose identity was deleted is issued a new one. It does not inherit the old
// client's tunnels.
func TestClientRecoversFromADeletedIdentity(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	stateFile := filepath.Join(t.TempDir(), "client.state.json")
	cfg := config.ClientConfig{
		TowerURL:  towerURL,
		Token:     token,
		Name:      "laptop",
		StateFile: stateFile,
	}
	runClientOnce(t, ctx, cfg)
	oldID := clientIDFromState(t, stateFile)

	if got := apiDelete(t, ctx, towerURL, token, "/v1/clients/"+oldID); got != http.StatusNoContent {
		t.Fatalf("delete client: status %d, want 204", got)
	}

	// The client still has the old id on disk.
	runClientOnce(t, ctx, cfg)
	newID := clientIDFromState(t, stateFile)
	if newID == "" {
		t.Fatal("the client did not recover an identity after its own was deleted")
	}
	if newID == oldID {
		t.Fatal("the client re-created its deleted identity, so deleting a client does not stick")
	}
}
