package e2e

// The identity collision: a consumer command must not take the daemon off the air.
//
// `mole list`, `mole export` and `mole connect` used to sign in with the state file's
// client id -- the DAEMON's id. The tower holds one RPC socket per client id, so the
// command's socket displaced the daemon's; the tower then brokered consumers to a
// process that was about to exit, and when it did, every tunnel that daemon served was
// dark until it reconnected. Running `mole list` broke the machine's tunnels.
//
// These tests dial a tunnel the daemon serves AFTER a consumer has come and gone. That
// is the only assertion that catches it: the daemon still appears connected either way,
// so nothing short of using the tunnel proves the path survived.

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/molesdk"
)

// A consumer connecting and disconnecting leaves the daemon's tunnels working.
func TestConsumerDoesNotTakeTheDaemonOffline(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startServerAgent(t, ctx, towerURL, token, "server")

	// The daemon: an exporting client with a PERSISTED identity, which is what a real
	// one has and what the consumer used to borrow.
	stateFile := filepath.Join(t.TempDir(), "daemon.state.json")
	daemonCfg := config.ClientConfig{
		TowerURL:  towerURL,
		Token:     token,
		Name:      "daemon",
		StateFile: stateFile,
	}
	provisionTunnel(t, ctx, daemonCfg, auth.BearerAuthorizer(token), "echo", echoAddr, "")
	startClientCfg(t, ctx, daemonCfg)

	// An independent observer, so the checks below do not depend on the very identity
	// under test.
	observer := connectSDK(t, ctx, molesdk.Options{TowerURL: towerURL, Token: token})
	t.Cleanup(func() { _ = observer.Close() })

	tunnelID := waitForTunnel(t, ctx, observer, "echo")
	warm := dialTunnel(t, ctx, observer, tunnelID)
	_ = warm.Close()

	// Now the consumer invocation, built exactly as the CLI builds it: same config,
	// same state file on disk. If it signs in as the daemon, the daemon loses its
	// socket here.
	consumer := cliConsumer(t, ctx, daemonCfg)
	if _, err := consumer.ListTunnels(ctx, ""); err != nil {
		t.Fatalf("list tunnels as a consumer: %v", err)
	}
	daemonID := clientIDFromState(t, stateFile)
	if consumer.ID() == daemonID {
		t.Fatalf("a consumer signed in as the daemon's own client id (%s); the tower holds "+
			"one socket per id, so this displaces the daemon", daemonID)
	}
	// And it left the state file alone: writing its ephemeral id there would make the
	// daemon adopt a stranger's identity on its next restart and lose its assignment.
	if after := clientIDFromState(t, stateFile); after != daemonID {
		t.Fatalf("a consumer overwrote the daemon's persisted id: %s became %s", daemonID, after)
	}
	_ = consumer.Close()

	// The assertion that matters: the tunnel the daemon serves still carries bytes.
	// dialTunnel retries, so a transient failure is not mistaken for the outage, and a
	// real one is not mistaken for a race.
	conn := dialTunnel(t, ctx, observer, tunnelID)
	defer conn.Close()
	roundTrip(t, conn, []byte("the daemon is still serving after a consumer ran"))
}

// Several consumers at once, all from one machine's configuration.
//
// A person runs `mole list` while an editor holds an `export` and a ProxyCommand holds a
// `connect`. Each needs its own identity for all three to be brokered independently, so
// this pins that consumers do not collide with each OTHER either -- not just with the
// daemon.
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
	// All three at once, each carrying bytes: distinct ids are only meaningful if the
	// tower can broker to each of them.
	for _, c := range open {
		conn := dialTunnel(t, ctx, c, tunnelID)
		roundTrip(t, conn, []byte("brokered to a consumer of its own"))
		_ = conn.Close()
	}
	for _, c := range open {
		_ = c.Close()
	}

	// And the daemon is still there afterwards.
	conn := dialTunnel(t, ctx, observer, tunnelID)
	defer conn.Close()
	roundTrip(t, conn, []byte("still serving after three consumers"))
}

// cliConsumer connects the way `mole list`/`export`/`connect` do.
//
// It mirrors cli.connect deliberately, including passing no state file: that omission IS
// the fix, so a test that supplied one would pass while the bug was back.
func cliConsumer(t *testing.T, ctx context.Context, cfg config.ClientConfig) *molesdk.Client {
	t.Helper()
	return connectSDK(t, ctx, molesdk.Options{
		TowerURL: cfg.TowerURL,
		Token:    cfg.Token,
	})
}
