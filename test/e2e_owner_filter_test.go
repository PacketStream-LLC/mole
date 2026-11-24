package e2e

import (
	"context"
	"net/http"
	"testing"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/tower"
)

// TestListFilterByOwner verifies owner_id narrows the client and tunnel listings: an
// admin sees exactly one owner's resources, and an owner-scoped caller can never use
// the filter to see another owner's.
func TestListFilterByOwner(t *testing.T) {
	t.Parallel()
	const tokenA, tokenB = "owner-a-token", "owner-b-token"
	resolver := localResolver(t, map[string]auth.Principal{
		tokenA:           {OwnerID: "project-a", UserID: "a"},
		tokenB:           {OwnerID: "project-b", UserID: "b"},
		serverAdminToken: serverAdmin(),
	})
	towerURL := startTower(t, config.TowerConfig{}, tower.WithResolver(resolver))
	ctx := context.Background()

	seed := func(token, name string) (clientID, tunnelID string) {
		var client protocol.RegisterClientResponse
		if status := apiPostJSONInto(t, ctx, towerURL, token, "/v1/clients",
			protocol.RegisterClientRequest{Name: name}, &client); status != http.StatusOK {
			t.Fatalf("register %s: status %d", name, status)
		}
		var tun protocol.TunnelDetail
		if status := apiPostJSONInto(t, ctx, towerURL, token, "/v1/tunnels", protocol.CreateTunnelRequest{
			ClientID: client.ID, Name: name + "-tunnel", Target: "127.0.0.1:9",
		}, &tun); status != http.StatusCreated {
			t.Fatalf("create tunnel on %s: status %d", name, status)
		}
		return client.ID, tun.ID
	}
	clientA, tunnelA := seed(tokenA, "a")
	seed(tokenB, "b")

	listClients := func(token, query string) []protocol.ClientInfo {
		t.Helper()
		out, status := apiGet[protocol.ListClientsResponse](t, ctx, towerURL, token, "/v1/clients"+query)
		if status != http.StatusOK {
			t.Fatalf("GET /v1/clients%s: status %d", query, status)
		}
		return out.Clients
	}
	listTunnels := func(token, query string) []protocol.TunnelInfo {
		t.Helper()
		out, status := apiGet[protocol.ListTunnelsResponse](t, ctx, towerURL, token, "/v1/tunnels"+query)
		if status != http.StatusOK {
			t.Fatalf("GET /v1/tunnels%s: status %d", query, status)
		}
		return out.Tunnels
	}

	if got := listClients(serverAdminToken, ""); len(got) != 2 {
		t.Fatalf("admin unfiltered clients: %d, want 2", len(got))
	}
	if got := listClients(serverAdminToken, "?owner_id=project-a"); len(got) != 1 || got[0].ID != clientA {
		t.Fatalf("admin clients for project-a: %+v, want only %s", got, clientA)
	}
	if got := listTunnels(serverAdminToken, "?owner_id=project-a"); len(got) != 1 || got[0].ID != tunnelA {
		t.Fatalf("admin tunnels for project-a: %+v, want only %s", got, tunnelA)
	}

	// An owner filtering by its own owner sees its own resources.
	if got := listClients(tokenA, "?owner_id=project-a"); len(got) != 1 {
		t.Fatalf("owner A clients for its own project: %d, want 1", len(got))
	}
	// Filtering by someone else's owner must not widen reach.
	if got := listClients(tokenA, "?owner_id=project-b"); len(got) != 0 {
		t.Fatalf("owner A read project-b clients through the filter: %+v", got)
	}
	if got := listTunnels(tokenA, "?owner_id=project-b"); len(got) != 0 {
		t.Fatalf("owner A read project-b tunnels through the filter: %+v", got)
	}
}
