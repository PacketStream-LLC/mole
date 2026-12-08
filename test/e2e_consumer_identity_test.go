package e2e

// A consumer command must not sign in with the daemon's client id: the tower holds one
// RPC socket per id, so that would displace the daemon. The daemon appears connected
// either way, so these tests dial its tunnel after a consumer has come and gone.

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/molesdk"
)

func TestConsumerDoesNotTakeTheDaemonOffline(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startServerAgent(t, ctx, towerURL, token, "server")

	// The daemon is an exporting client with a persisted identity.
	stateFile := filepath.Join(t.TempDir(), "daemon.state.json")
	daemonCfg := config.ClientConfig{
		TowerURL:  towerURL,
		Token:     token,
		Name:      "daemon",
		StateFile: stateFile,
	}
	provisionTunnel(t, ctx, daemonCfg, auth.BearerAuthorizer(token), "echo", echoAddr, "")
	startClientCfg(t, ctx, daemonCfg)

	// An independent observer, so the checks do not depend on the identity under test.
	observer := connectSDK(t, ctx, molesdk.Options{TowerURL: towerURL, Token: token})
	t.Cleanup(func() { _ = observer.Close() })

	tunnelID := waitForTunnel(t, ctx, observer, "echo")
	warm := dialTunnel(t, ctx, observer, tunnelID)
	_ = warm.Close()

	// The consumer is built as the CLI builds it, with the same config and state file on
	// disk.
	consumer := cliConsumer(t, ctx, daemonCfg)
	if _, err := consumer.ListTunnels(ctx, ""); err != nil {
		t.Fatalf("list tunnels as a consumer: %v", err)
	}
	daemonID := clientIDFromState(t, stateFile)
	if consumer.ID() == daemonID {
		t.Fatalf("a consumer signed in as the daemon's own client id (%s); the tower holds "+
			"one socket per id, so this displaces the daemon", daemonID)
	}
	// A consumer writing its ephemeral id to the state file would make the daemon adopt
	// it on the next restart and lose its assignment.
	if after := clientIDFromState(t, stateFile); after != daemonID {
		t.Fatalf("a consumer overwrote the daemon's persisted id: %s became %s", daemonID, after)
	}
	_ = consumer.Close()

	conn := dialTunnel(t, ctx, observer, tunnelID)
	defer conn.Close()
	roundTrip(t, conn, []byte("the daemon is still serving after a consumer ran"))
}

// Consumers from one machine's configuration must not collide with each other either:
// `mole list`, `export` and `connect` can all be running at once.
func TestConcurrentConsumersEachGetTheirOwnIdentity(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startServerAgent(t, ctx, towerURL, token, "server")

	stateFile := filepath.Join(t.TempDir(), "daemon.state.json")
	daemonCfg := config.ClientConfig{
		TowerURL:  towerURL,
		Token:     token,
		Name:      "daemon",
		StateFile: stateFile,
	}
	provisionTunnel(t, ctx, daemonCfg, auth.BearerAuthorizer(token), "echo", echoAddr, "")
	startClientCfg(t, ctx, daemonCfg)

	observer := connectSDK(t, ctx, molesdk.Options{TowerURL: towerURL, Token: token})
	t.Cleanup(func() { _ = observer.Close() })
	tunnelID := waitForTunnel(t, ctx, observer, "echo")
	warm := dialTunnel(t, ctx, observer, tunnelID)
	_ = warm.Close()

	seen := map[string]bool{}
	var open []*molesdk.Client
	for i := 0; i < 3; i++ {
		c := cliConsumer(t, ctx, daemonCfg)
		open = append(open, c)
		if seen[c.ID()] {
			t.Fatalf("two concurrent consumers share the client id %s", c.ID())
		}
		seen[c.ID()] = true
	}
	// All three carry bytes at once, so the tower brokers to each id.
	for _, c := range open {
		conn := dialTunnel(t, ctx, c, tunnelID)
		roundTrip(t, conn, []byte("brokered to a consumer of its own"))
		_ = conn.Close()
	}
	for _, c := range open {
		_ = c.Close()
	}

	conn := dialTunnel(t, ctx, observer, tunnelID)
	defer conn.Close()
	roundTrip(t, conn, []byte("still serving after three consumers"))
}

// cliConsumer connects the way `mole list`/`export`/`connect` do. Like cli.connect it
// passes no state file, which is what keeps it off the daemon's identity.
func cliConsumer(t *testing.T, ctx context.Context, cfg config.ClientConfig) *molesdk.Client {
	t.Helper()
	return connectSDK(t, ctx, molesdk.Options{
		TowerURL: cfg.TowerURL,
		Token:    cfg.Token,
	})
}
