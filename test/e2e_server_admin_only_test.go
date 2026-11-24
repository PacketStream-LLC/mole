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

// TestServerManagementIsAdminOnly verifies servers are admin-managed end to end: only
// an admin registers or deletes one, a server registered under an admin's project
// scope gives that project's members no claim on it, and only an admin may hold a
// server's RPC session -- the session exporters of every owner attach to.
func TestServerManagementIsAdminOnly(t *testing.T) {
	t.Parallel()
	const memberToken, scopedAdminToken = "member-token", "scoped-admin-token"
	resolver := localResolver(t, map[string]auth.Principal{
		memberToken: {OwnerID: "project-a", UserID: "member"},
		// An admin acting with a project selected: before this change the server it
		// registered became owned by that project.
		scopedAdminToken: {OwnerID: "project-a", UserID: "admin", Admin: true},
	})
	towerURL := startTower(t, config.TowerConfig{}, tower.WithResolver(resolver))
	ctx := context.Background()

	if status := apiPostJSON(t, ctx, towerURL, memberToken, "/v1/servers",
		protocol.RegisterServerRequest{Name: "rogue"}); status != http.StatusForbidden {
		t.Fatalf("member registered a server: status %d, want 403", status)
	}

	var srv protocol.RegisterServerResponse
	if status := apiPostJSONInto(t, ctx, towerURL, scopedAdminToken, "/v1/servers",
		protocol.RegisterServerRequest{Name: "relay"}, &srv); status != http.StatusOK {
		t.Fatalf("admin register: status %d", status)
	}

	// The member's project was the admin's scope, yet the member may neither connect
	// as the server nor delete it.
	if _, status := apiGetRaw(t, ctx, towerURL, memberToken, "/v1/servers/"+srv.ID+"/rpc"); status != http.StatusForbidden {
		t.Fatalf("member opened the server's RPC: status %d, want 403", status)
	}
	if status := apiDelete(t, ctx, towerURL, memberToken, "/v1/servers/"+srv.ID); status != http.StatusForbidden {
		t.Fatalf("member deleted the server: status %d, want 403", status)
	}

	// An admin cannot connect as a server the tower never registered.
	if _, status := apiGetRaw(t, ctx, towerURL, scopedAdminToken, "/v1/servers/srv_unregistered/rpc"); status != http.StatusNotFound {
		t.Fatalf("admin RPC as an unregistered server: status %d, want 404", status)
	}

	if status := apiDelete(t, ctx, towerURL, scopedAdminToken, "/v1/servers/"+srv.ID); status != http.StatusNoContent {
		t.Fatalf("admin delete: status %d, want 204", status)
	}
}
