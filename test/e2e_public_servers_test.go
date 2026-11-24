package e2e

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/transport"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/tower"
)

// Only servers allowing ingress are public: listed to users, with only their client
// endpoints. A server started with allow_ingress false still listens, but advertises
// every endpoint for servers alone, and only callers with global reach see it.
func TestOnlyPublicServersAreListedToUsers(t *testing.T) {
	t.Parallel()
	resolver := localResolver(t, map[string]auth.Principal{
		"ops":  {UserID: "ops", Admin: true},
		"user": {OwnerID: "owner-u", UserID: "u"},
	})
	towerURL := startTower(t, config.TowerConfig{}, tower.WithResolver(resolver))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	peersOnly := config.ServerWebRTCConfig{Client: config.WebRTCClientConfig{Disable: true}}
	startServerAgentCfg(t, ctx, config.ServerConfig{
		TowerURL:         towerURL,
		Token:            "ops",
		Name:             "server-public",
		StateFile:        filepath.Join(t.TempDir(), "server-public.state.json"),
		WSListen:         ":" + freePortNumber(t),
		PublicIPOverride: "127.0.0.1",
		WebRTC:           peersOnly,
	})
	noIngress := false
	startServerAgentCfg(t, ctx, config.ServerConfig{
		TowerURL:         towerURL,
		Token:            "ops",
		Name:             "server-mesh",
		StateFile:        filepath.Join(t.TempDir(), "server-mesh.state.json"),
		WSListen:         ":" + freePortNumber(t),
		PublicIPOverride: "127.0.0.1",
		AllowIngress:     &noIngress,
	})
	waitForServerTransports(t, ctx, towerURL, "ops", "server-public", transport.NameWebRTC, transport.NameWebSocket)
	// Without ingress the server's WebRTC to clients stays closed, and its websocket is
	// for other servers alone.
	waitForServerTransports(t, ctx, towerURL, "ops", "server-mesh", transport.NameWebRTC, transport.NameWebSocket)
	if ep := serverEndpoint(t, ctx, towerURL, "ops", "server-mesh", transport.NameWebSocket); ep.Audience != protocol.RoleServer {
		t.Fatalf("server-mesh advertises websocket for %q, want servers only", ep.Audience)
	}

	admin, status := apiGet[protocol.ListServersResponse](t, ctx, towerURL, "ops", "/v1/servers")
	if status != http.StatusOK {
		t.Fatalf("admin GET /v1/servers: status %d", status)
	}
	ingress := map[string]bool{}
	for _, s := range admin.Servers {
		if s.Public != s.AllowIngress {
			t.Fatalf("%s: public %v but allow_ingress %v", s.Name, s.Public, s.AllowIngress)
		}
		ingress[s.Name] = s.AllowIngress
	}
	if len(ingress) != 2 || !ingress["server-public"] || ingress["server-mesh"] {
		t.Fatalf("admin sees allow_ingress = %v, want both listed and server-public alone allowing it", ingress)
	}

	user, status := apiGet[protocol.ListServersResponse](t, ctx, towerURL, "user", "/v1/servers")
	if status != http.StatusOK {
		t.Fatalf("user GET /v1/servers: status %d", status)
	}
	if len(user.Servers) != 1 || user.Servers[0].Name != "server-public" {
		t.Fatalf("user sees %+v, want server-public only", user.Servers)
	}
	for _, ep := range user.Servers[0].Endpoints {
		if !ep.UsableBy(protocol.RoleClient) {
			t.Fatalf("user was shown an endpoint for servers only: %+v", ep)
		}
	}
	if len(user.Servers[0].Endpoints) != 1 || user.Servers[0].Endpoints[0].Transport != transport.NameWebSocket {
		t.Fatalf("user sees endpoints %+v, want the websocket one only", user.Servers[0].Endpoints)
	}
}
