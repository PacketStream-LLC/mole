package e2e

// `mole tunnel add|remove|list`.
//
// These are control commands: they write to the tower and return. The value of that is
// what these tests pin -- a tunnel added without any daemon running still exists, and a
// running client starts serving one the moment it is added, without a restart and without
// the tunnel appearing in any local config file.

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/towerclient"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/molesdk"
)

// A client re-attaches as the SAME client across restarts, by default.
//
// This is load-bearing now that the tower keys tunnel configuration to a client id. A
// client that forgot its id would register as a stranger and be assigned none of its
// tunnels, so every tunnel defined for it would appear to vanish on a restart while
// actually sitting on an orphaned row.
func TestClientIdentityPersistsByDefault(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// The default must persist an identity at all -- that is the property under test.
	// The path itself is then redirected into a temp dir, because these tests run in
	// parallel and must not share one real state file (nor touch a developer's).
	cfg := config.DefaultClient()
	if cfg.StateFile == "" {
		t.Fatal("a client persists no identity by default, so a restart cannot keep its tunnels")
	}
	cfg.StateFile = filepath.Join(t.TempDir(), "client.state.json")
	cfg.TowerURL = towerURL
	cfg.Token = token
	cfg.Name = "laptop"

	first := runClientOnce(t, ctx, cfg)
	_ = first
	firstID := clientIDFromState(t, cfg.StateFile)

	// A restart: same configuration, nothing carried in memory.
	runClientOnce(t, ctx, cfg)
	secondID := clientIDFromState(t, cfg.StateFile)

	if firstID != secondID {
		t.Fatalf("client id changed across a restart: %s then %s", firstID, secondID)
	}

	// And the tower holds ONE client, not one per start.
	list, status := apiGet[protocol.ListClientsResponse](t, ctx, towerURL, token, "/v1/clients")
	if status != http.StatusOK {
		t.Fatalf("GET /v1/clients: status %d", status)
	}
	if len(list.Clients) != 1 {
		t.Fatalf("the tower holds %d clients after two starts of one client, want 1", len(list.Clients))
	}
}

// A tunnel survives the client restarting, which is the point of a stable identity.
func TestTunnelsSurviveAClientRestart(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startServerAgent(t, ctx, towerURL, token, "server")

	cfg := config.DefaultClient()
	cfg.StateFile = filepath.Join(t.TempDir(), "client.state.json")
	cfg.TowerURL = towerURL
	cfg.Token = token
	cfg.Name = "laptop"

	runClientOnce(t, ctx, cfg)
	clientID := clientIDFromState(t, cfg.StateFile)

	rest := towerclient.NewREST(towerURL, auth.BearerAuthorizer(token))
	if _, err := rest.CreateTunnel(ctx, protocol.CreateTunnelRequest{
		ClientID: clientID,
		Name:     "echo",
		Target:   echoAddr,
	}); err != nil {
		t.Fatalf("create tunnel: %v", err)
	}

	// Restart and confirm the tunnel is still assigned to this client.
	assigned := runClientOnce(t, ctx, cfg)
	if len(assigned) != 1 || assigned[0].Name != "echo" {
		t.Fatalf("after a restart the client was assigned %d tunnels (%+v), want its echo tunnel",
			len(assigned), assigned)
	}
	if assigned[0].Target != echoAddr {
		t.Fatalf("assigned target = %q, want %q", assigned[0].Target, echoAddr)
	}
}

// A tunnel added with no client running is still recorded, and is served once one starts.
//
// This is the case a control command has to get right: the tower owns the record, so
// nothing about adding a tunnel should require the machine that serves it to be up.
func TestTunnelAddWithNoClientRunning(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startServerAgent(t, ctx, towerURL, token, "server")

	// Register once so the tower has issued this machine an id, then stop. This is a
	// client that has run before and is not running now.
	stateFile := filepath.Join(t.TempDir(), "exporter.state.json")
	cfg := config.ClientConfig{
		TowerURL:  towerURL,
		Token:     token,
		Name:      "exporter",
		StateFile: stateFile,
	}
	runClientOnce(t, ctx, cfg)
	clientID := clientIDFromState(t, stateFile)

	rest := towerclient.NewREST(towerURL, auth.BearerAuthorizer(token))
	tun, err := rest.CreateTunnel(ctx, protocol.CreateTunnelRequest{
		ClientID: clientID,
		Name:     "echo",
		Target:   echoAddr,
	})
	if err != nil {
		t.Fatalf("create tunnel with nothing running: %v", err)
	}
	if tun.Target != echoAddr {
		t.Fatalf("target = %q, want %q", tun.Target, echoAddr)
	}

	// Now start the client. It was never configured with this tunnel, so serving it can
	// only come from the tower's assignment.
	startClientCfg(t, ctx, cfg)

	consumer := connectSDK(t, ctx, molesdk.Options{
		TowerURL:  towerURL,
		Token:     token,
		StateFile: filepath.Join(t.TempDir(), "consumer.state.json"),
	})
	t.Cleanup(func() { _ = consumer.Close() })

	tunnelID := waitForTunnel(t, ctx, consumer, "echo")
	conn := dialTunnel(t, ctx, consumer, tunnelID)
	defer conn.Close()
	roundTrip(t, conn, []byte("added while nothing was running"))
}

// A tunnel added to a RUNNING client is served without restarting it.
//
// The assignment push is what makes this work; without it an operator would have to
// bounce the client, which is the opposite of managing tunnels centrally.
func TestTunnelAddReachesARunningClient(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startServerAgent(t, ctx, towerURL, token, "server")

	stateFile := filepath.Join(t.TempDir(), "exporter.state.json")
	cfg := config.ClientConfig{
		TowerURL:  towerURL,
		Token:     token,
		Name:      "exporter",
		StateFile: stateFile,
	}
	// Register first so the id is stable, then run it for real and leave it running.
	runClientOnce(t, ctx, cfg)
	clientID := clientIDFromState(t, stateFile)
	startClientCfg(t, ctx, cfg)

	consumer := connectSDK(t, ctx, molesdk.Options{
		TowerURL:  towerURL,
		Token:     token,
		StateFile: filepath.Join(t.TempDir(), "consumer.state.json"),
	})
	t.Cleanup(func() { _ = consumer.Close() })

	// Wait until the client is attached, so the tunnel is added to a client that is
	// genuinely up rather than one still starting.
	waitFor(t, func() bool {
		list, _ := apiGet[protocol.ListClientsResponse](t, ctx, towerURL, token, "/v1/clients")
		for _, c := range list.Clients {
			if c.ID == clientID && c.Connected {
				return true
			}
		}
		return false
	}, "the client to connect")

	rest := towerclient.NewREST(towerURL, auth.BearerAuthorizer(token))
	if _, err := rest.CreateTunnel(ctx, protocol.CreateTunnelRequest{
		ClientID: clientID,
		Name:     "late-echo",
		Target:   echoAddr,
	}); err != nil {
		t.Fatalf("create tunnel: %v", err)
	}

	tunnelID := waitForTunnel(t, ctx, consumer, "late-echo")
	// dialTunnel retries, which absorbs the moment between the row landing and the
	// client having re-attached with the new tunnel in its list.
	conn := dialTunnel(t, ctx, consumer, tunnelID)
	defer conn.Close()
	roundTrip(t, conn, []byte("added to a running client"))
}

// Removing a tunnel takes it out of the tower, and the client stops serving it.
func TestTunnelRemoveStopsIt(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startServerAgent(t, ctx, towerURL, token, "server")
	startExporter(t, ctx, towerURL, token, "exporter", echoAddr, molesdk.ModeRelayed)

	consumer := connectSDK(t, ctx, molesdk.Options{
		TowerURL:  towerURL,
		Token:     token,
		StateFile: filepath.Join(t.TempDir(), "consumer.state.json"),
	})
	t.Cleanup(func() { _ = consumer.Close() })

	tunnelID := waitForTunnel(t, ctx, consumer, "echo")
	warm := dialTunnel(t, ctx, consumer, tunnelID)
	_ = warm.Close()

	rest := towerclient.NewREST(towerURL, auth.BearerAuthorizer(token))
	if err := rest.DeleteTunnel(ctx, tunnelID); err != nil {
		t.Fatalf("delete tunnel: %v", err)
	}

	// The tower no longer brokers it. Retry briefly: the delete and the consumer's next
	// attempt are independent, so a single immediate try could race the removal.
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, err := consumer.Dial(ctx, tunnelID)
		if err != nil {
			if !strings.Contains(err.Error(), "not found") &&
				!strings.Contains(err.Error(), "not authorized") &&
				!strings.Contains(err.Error(), "no server") {
				t.Fatalf("unexpected error dialing a removed tunnel: %v", err)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("a removed tunnel is still reachable")
		}
		time.Sleep(100 * time.Millisecond)
	}
}
