package e2e

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"testing"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/tower"
)

func TestTunnelOwnershipCheck(t *testing.T) {
	t.Parallel()
	const tokenA, tokenB, tokenAdmin = "own-a-token", "own-b-token", "own-admin-token"
	resolver := localResolver(t, map[string]auth.Principal{
		tokenA:     {OwnerID: "project-a", UserID: "a"},
		tokenB:     {OwnerID: "project-b", UserID: "b"},
		tokenAdmin: {UserID: "wright", Admin: true},
	})
	towerURL := startTower(t, config.TowerConfig{}, tower.WithResolver(resolver))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := config.ClientConfig{
		TowerURL:  towerURL,
		Token:     tokenA,
		Name:      "exporter-a",
		StateFile: filepath.Join(t.TempDir(), "exporter-a.state.json"),
	}
	tun := provisionTunnel(t, ctx, cfg, auth.BearerAuthorizer(tokenA), "game", "127.0.0.1:25565", "")

	ownershipPath := func(tunnelID, ownerID string) string {
		return "/v1/tunnels/" + url.PathEscape(tunnelID) + "/ownership?owner_id=" + url.QueryEscape(ownerID)
	}
	check := func(token, path string) (protocol.TunnelOwnership, int) {
		t.Helper()
		body, status := apiGetRaw(t, ctx, towerURL, token, path)
		var out protocol.TunnelOwnership
		if status == http.StatusOK {
			if err := json.Unmarshal([]byte(body), &out); err != nil {
				t.Fatalf("decode ownership: %v (%s)", err, body)
			}
		}
		return out, status
	}

	got, status := check(tokenAdmin, ownershipPath(tun.ID, "project-a"))
	if status != http.StatusOK {
		t.Fatalf("admin check for owner = %d, want 200", status)
	}
	if !got.Owned || got.TunnelID != tun.ID || got.OwnerID != "project-a" || got.Name != "game" || got.Mode != protocol.ModeDirect {
		t.Fatalf("admin check for owner = %+v, want owned game/direct (the default mode)", got)
	}

	got, status = check(tokenAdmin, ownershipPath(tun.ID, "project-b"))
	if status != http.StatusOK || got.Owned {
		t.Fatalf("admin check for other project = %d %+v, want 200 owned=false", status, got)
	}

	if _, status = check(tokenAdmin, ownershipPath("no-such-tunnel", "project-a")); status != http.StatusNotFound {
		t.Fatalf("admin check for missing tunnel = %d, want 404", status)
	}

	if _, status = check(tokenAdmin, "/v1/tunnels/"+tun.ID+"/ownership"); status != http.StatusUnprocessableEntity && status != http.StatusBadRequest {
		t.Fatalf("admin check without owner_id = %d, want 400/422", status)
	}

	if _, status = check(tokenA, ownershipPath(tun.ID, "project-a")); status != http.StatusForbidden {
		t.Fatalf("owner check = %d, want 403: ownership probing is for trusted services only", status)
	}
	if _, status = check(tokenB, ownershipPath(tun.ID, "project-a")); status != http.StatusForbidden {
		t.Fatalf("other owner check = %d, want 403", status)
	}
}
