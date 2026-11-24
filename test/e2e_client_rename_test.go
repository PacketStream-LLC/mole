package e2e

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/PacketStream-LLC/mole/internal/agent"
	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/towerclient"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/tower"
)

// listedClient returns the client as GET /v1/clients lists it.
func listedClient(t *testing.T, ctx context.Context, towerURL, token, id string) protocol.ClientInfo {
	t.Helper()
	list, status := apiGet[protocol.ListClientsResponse](t, ctx, towerURL, token, "/v1/clients")
	if status != http.StatusOK {
		t.Fatalf("GET /v1/clients: status %d", status)
	}
	for _, c := range list.Clients {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("client %s is not listed", id)
	return protocol.ClientInfo{}
}

// A rename made through the API outlives the client re-registering, which it does on
// every reconnect with the name it reports; dropping the rename returns to that name.
func TestClientRenameSurvivesReregistration(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})
	ctx := context.Background()
	rest := towerclient.NewREST(towerURL, auth.BearerAuthorizer(token))

	reg, err := rest.RegisterClient(ctx, protocol.RegisterClientRequest{Name: "build-host"})
	if err != nil {
		t.Fatalf("register client: %v", err)
	}
	path := "/v1/clients/" + reg.ID

	renamed := "seoul-edge"
	if status := apiPatchJSON(t, ctx, towerURL, token, path, protocol.UpdateClientRequest{Name: &renamed}); status != http.StatusOK {
		t.Fatalf("PATCH %s: status %d", path, status)
	}
	if _, err := rest.RegisterClient(ctx, protocol.RegisterClientRequest{ID: reg.ID, Name: "build-host-2"}); err != nil {
		t.Fatalf("re-register client: %v", err)
	}
	got := listedClient(t, ctx, towerURL, token, reg.ID)
	if got.Name != renamed || !got.Renamed || got.ReportedName != "build-host-2" {
		t.Fatalf("after re-registering: name %q renamed %v reported %q, want %q true %q",
			got.Name, got.Renamed, got.ReportedName, renamed, "build-host-2")
	}

	cleared := ""
	if status := apiPatchJSON(t, ctx, towerURL, token, path, protocol.UpdateClientRequest{Name: &cleared}); status != http.StatusOK {
		t.Fatalf("PATCH %s to clear: status %d", path, status)
	}
	got = listedClient(t, ctx, towerURL, token, reg.ID)
	if got.Name != "build-host-2" || got.Renamed {
		t.Fatalf("after dropping the rename: name %q renamed %v, want the reported name", got.Name, got.Renamed)
	}
}

// Only someone who may manage a client can rename it.
func TestClientRenameIsOwnerScoped(t *testing.T) {
	t.Parallel()
	resolver := localResolver(t, map[string]auth.Principal{
		"user-a": {OwnerID: "owner-a", UserID: "a"},
		"user-b": {OwnerID: "owner-b", UserID: "b"},
	})
	towerURL := startTower(t, config.TowerConfig{}, tower.WithResolver(resolver))
	ctx := context.Background()

	reg, err := towerclient.NewREST(towerURL, auth.BearerAuthorizer("user-a")).
		RegisterClient(ctx, protocol.RegisterClientRequest{Name: "a-host"})
	if err != nil {
		t.Fatalf("register client: %v", err)
	}
	name := "hijacked"
	status := apiPatchJSON(t, ctx, towerURL, "user-b", "/v1/clients/"+reg.ID, protocol.UpdateClientRequest{Name: &name})
	if status == http.StatusOK {
		t.Fatal("another owner renamed the client")
	}
	if got := listedClient(t, ctx, towerURL, "user-a", reg.ID); got.Name != "a-host" {
		t.Fatalf("name = %q after a refused rename", got.Name)
	}
}

// A client started without a name reports the machine's host name.
func TestClientReportsHostNameByDefault(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})
	ctx := context.Background()
	host, err := os.Hostname()
	if err != nil {
		t.Skipf("no host name here: %v", err)
	}

	a, err := agent.Register(ctx, agent.Config{
		TowerURL:  towerURL,
		Authorize: auth.BearerAuthorizer(token),
		StateFile: filepath.Join(t.TempDir(), "client.state.json"),
	})
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	if got := listedClient(t, ctx, towerURL, token, a.ID()); got.Name != host || got.ReportedName != host {
		t.Fatalf("name %q reported %q, want the host name %q", got.Name, got.ReportedName, host)
	}
}
