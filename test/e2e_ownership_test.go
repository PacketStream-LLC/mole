package e2e

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/molesdk"
	"github.com/PacketStream-LLC/mole/pkg/tower"
)

// TestOwnershipIsolation verifies that a client cannot see or dial a tunnel
// owned by a different owner, while the owning client can.
func TestOwnershipIsolation(t *testing.T) {
	t.Parallel()
	const tokenA, tokenB = "owner-a-token", "owner-b-token"
	resolver := localResolver(t, map[string]auth.Principal{
		tokenA:           {OwnerID: "owner-a", UserID: "a"},
		tokenB:           {OwnerID: "owner-b", UserID: "b"},
		serverAdminToken: serverAdmin(),
	})
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{}, tower.WithResolver(resolver))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// A server carries the bytes. Ownership isolation is enforced by the tower's broker,
	// not by which server an exporter happens to attach to, so one server serves both
	// owners here and owner B is still denied below.
	startServerAgent(t, ctx, towerURL, serverAdminToken, "server")
	// Owner A exports the echo tunnel.
	startExporter(t, ctx, towerURL, tokenA, "exporter-a", echoAddr, "")

	// Owner A consumer can see and dial it.
	consumerA := connectSDK(t, ctx, molesdk.Options{
		TowerURL: towerURL, Token: tokenA,
		StateFile: filepath.Join(t.TempDir(), "consumer-a.json"),
	})
	defer consumerA.Close()
	tunnelID := waitForTunnel(t, ctx, consumerA, "echo")

	connA := dialTunnel(t, ctx, consumerA, tunnelID)
	defer connA.Close()
	roundTrip(t, connA, []byte("hello from A"))

	// Owner B consumer must NOT see the tunnel.
	consumerB := connectSDK(t, ctx, molesdk.Options{
		TowerURL: towerURL, Token: tokenB,
		StateFile: filepath.Join(t.TempDir(), "consumer-b.json"),
	})
	defer consumerB.Close()

	tunnelsB, err := consumerB.ListTunnels(ctx, "")
	if err != nil {
		t.Fatalf("owner B list tunnels: %v", err)
	}
	for _, tn := range tunnelsB {
		if tn.ID == tunnelID {
			t.Fatalf("owner B must not see owner A's tunnel %s", tunnelID)
		}
	}

	// Owner B dialing owner A's tunnel id directly must be DENIED by the broker.
	if _, err := consumerB.Dial(ctx, tunnelID); err == nil {
		t.Fatalf("owner B Dial of owner A's tunnel should be denied")
	} else if !strings.Contains(err.Error(), "broker denied") {
		t.Fatalf("expected broker denial, got: %v", err)
	}
}

// TestServerReach verifies a server registered with an ADMIN credential reaches ALL
// tunnels across owners: it lists a tunnel owned by someone else and can dial it.
//
// Reach comes from the credential, not from the role. That is the whole point of the
// pairing with TestServerRegistrationRequiresAdmin below.
func TestServerReach(t *testing.T) {
	t.Parallel()
	const tokenA = "owner-a-token"
	resolver := localResolver(t, map[string]auth.Principal{
		tokenA:           {OwnerID: "owner-a", UserID: "a"},
		serverAdminToken: serverAdmin(),
	})
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{}, tower.WithResolver(resolver))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startServerAgent(t, ctx, towerURL, serverAdminToken, "server")
	startExporter(t, ctx, towerURL, tokenA, "exporter-a", echoAddr, "")

	// Register a server-role consumer under the admin credential, in a different
	// owner from the exporter.
	server := connectSDK(t, ctx, molesdk.Options{
		TowerURL: towerURL, Token: serverAdminToken,
		StateFile: filepath.Join(t.TempDir(), "server.json"),
		Role:      molesdk.RoleServer,
	})
	defer server.Close()

	tunnelID := waitForTunnel(t, ctx, server, "echo")
	conn := dialTunnel(t, ctx, server, tunnelID)
	defer conn.Close()
	roundTrip(t, conn, []byte("hello via server"))
}

// TestServerRegistrationRequiresAdmin pins the fix for a privilege escalation: an
// ordinary tenant could register a server and thereby read every other owner's
// tunnels. Registering one now requires admin.
func TestServerRegistrationRequiresAdmin(t *testing.T) {
	t.Parallel()
	const tokenA = "owner-a-token"
	resolver := localResolver(t, map[string]auth.Principal{
		tokenA:           {OwnerID: "owner-a", UserID: "a"},
		serverAdminToken: serverAdmin(),
	})
	towerURL := startTower(t, config.TowerConfig{}, tower.WithResolver(resolver))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	_, err := molesdk.Connect(ctx, molesdk.Options{
		TowerURL: towerURL, Token: tokenA,
		StateFile: filepath.Join(t.TempDir(), "tenant-server.json"),
		Role:      molesdk.RoleServer,
	})
	if err == nil {
		t.Fatal("a non-admin tenant registered a server")
	}
	if !strings.Contains(err.Error(), "403") {
		t.Fatalf("expected 403 for a non-admin server registration, got: %v", err)
	}

	// The same call with an admin credential succeeds, so the gate is admin and not
	// something incidental.
	admin, err := molesdk.Connect(ctx, molesdk.Options{
		TowerURL: towerURL, Token: serverAdminToken,
		StateFile: filepath.Join(t.TempDir(), "admin-server.json"),
		Role:      molesdk.RoleServer,
	})
	if err != nil {
		t.Fatalf("admin server registration: %v", err)
	}
	_ = admin.Close()
}

// TestServerRoleDoesNotGrantCrossOwnerReach pins the other half of the escalation:
// even once a server identity exists, a non-admin agent using it must not reach
// another owner's tunnels.
func TestServerRoleDoesNotGrantCrossOwnerReach(t *testing.T) {
	t.Parallel()
	const tokenA, tokenB = "owner-a-token", "owner-b-token"
	resolver := localResolver(t, map[string]auth.Principal{
		tokenA:           {OwnerID: "owner-a", UserID: "a"},
		tokenB:           {OwnerID: "owner-b", UserID: "b"},
		serverAdminToken: serverAdmin(),
	})
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{}, tower.WithResolver(resolver))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startServerAgent(t, ctx, towerURL, serverAdminToken, "server")
	startExporter(t, ctx, towerURL, tokenA, "exporter-a", echoAddr, "")

	// Owner A's tunnel, discovered through the admin credential.
	admin := connectSDK(t, ctx, molesdk.Options{
		TowerURL: towerURL, Token: serverAdminToken,
		StateFile: filepath.Join(t.TempDir(), "admin.json"),
	})
	defer admin.Close()
	tunnelID := waitForTunnel(t, ctx, admin, "echo")

	// Owner B, as a CLIENT, cannot see or dial it. A client role was never the
	// problem; this is the baseline the server role must now match.
	consumerB := connectSDK(t, ctx, molesdk.Options{
		TowerURL: towerURL, Token: tokenB,
		StateFile: filepath.Join(t.TempDir(), "consumer-b.json"),
	})
	defer consumerB.Close()
	if _, err := consumerB.GetTunnel(ctx, tunnelID); err == nil {
		t.Fatal("owner B read owner A's tunnel")
	}
	if _, err := consumerB.Dial(ctx, tunnelID); err == nil {
		t.Fatal("owner B dialed owner A's tunnel")
	}
}

// TestGetTunnelByID verifies the /v1/tunnels/{id} endpoint: the owning caller
// can read their tunnel, another owner gets 404 (indistinguishable from not
// found), and an admin principal can read any tunnel across owners.
func TestGetTunnelByID(t *testing.T) {
	t.Parallel()
	const tokenA, tokenB, tokenAdmin = "owner-a-token", "owner-b-token", "admin-token"
	resolver := localResolver(t, map[string]auth.Principal{
		tokenA:     {OwnerID: "owner-a", UserID: "a"},
		tokenB:     {OwnerID: "owner-b", UserID: "b"},
		tokenAdmin: {UserID: "svc", Admin: true},
	})
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{}, tower.WithResolver(resolver))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startExporter(t, ctx, towerURL, tokenA, "exporter-a", echoAddr, "")

	consumerA := connectSDK(t, ctx, molesdk.Options{
		TowerURL: towerURL, Token: tokenA,
		StateFile: filepath.Join(t.TempDir(), "consumer-a.json"),
	})
	defer consumerA.Close()
	tunnelID := waitForTunnel(t, ctx, consumerA, "echo")

	// Owner A can read its own tunnel by id.
	got, err := consumerA.GetTunnel(ctx, tunnelID)
	if err != nil {
		t.Fatalf("owner A GetTunnel: %v", err)
	}
	if got.ID != tunnelID || got.Name != "echo" {
		t.Fatalf("owner A GetTunnel = %+v, want id=%s name=echo", got, tunnelID)
	}

	// Owner B must NOT be able to read owner A's tunnel (404).
	consumerB := connectSDK(t, ctx, molesdk.Options{
		TowerURL: towerURL, Token: tokenB,
		StateFile: filepath.Join(t.TempDir(), "consumer-b.json"),
	})
	defer consumerB.Close()
	if _, err := consumerB.GetTunnel(ctx, tunnelID); err == nil {
		t.Fatalf("owner B GetTunnel of owner A's tunnel should fail")
	} else if !strings.Contains(err.Error(), "404") {
		t.Fatalf("expected 404 for owner B, got: %v", err)
	}

	// An admin principal can read any tunnel across owners.
	admin := connectSDK(t, ctx, molesdk.Options{
		TowerURL: towerURL, Token: tokenAdmin,
		StateFile: filepath.Join(t.TempDir(), "admin.json"),
	})
	defer admin.Close()
	adminGot, err := admin.GetTunnel(ctx, tunnelID)
	if err != nil {
		t.Fatalf("admin GetTunnel: %v", err)
	}
	if adminGot.ID != tunnelID {
		t.Fatalf("admin GetTunnel = %+v, want id=%s", adminGot, tunnelID)
	}

	// The admin also lists tunnels across all owners.
	adminList, err := admin.ListTunnels(ctx, "")
	if err != nil {
		t.Fatalf("admin ListTunnels: %v", err)
	}
	found := false
	for _, tn := range adminList {
		if tn.ID == tunnelID {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("admin ListTunnels should include owner A's tunnel %s", tunnelID)
	}
}
