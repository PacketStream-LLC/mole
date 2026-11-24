package e2e

// The client daemon's EXPORT DIRECTORY: how a machine running the daemon reaches other
// tunnels.
//
// The property under test throughout is that the daemon owns these sockets. A one-shot
// command cannot: its listener dies with the process, and -- before the fix these tests
// also cover -- signing in as the daemon's own client id took the daemon off the air
// while it ran.

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/PacketStream-LLC/mole/internal/exportdir"
	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/towerclient"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
)

// A daemon with auto-export enabled binds a socket per reachable tunnel, and bytes flow
// through one of them to the tunnel's target.
//
// This is the whole feature: the socket is a usable address for the tunnel, not just a
// file that exists.
func TestClientAutoExportServesEachReachableTunnel(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startServerAgent(t, ctx, towerURL, token, "server")
	// The exporter and the consuming daemon are separate clients of the SAME owner,
	// which is the real shape: one machine serves a tunnel, another reaches it.
	startExporter(t, ctx, towerURL, token, "exporter", echoAddr, "")

	dir := filepath.Join(socketDir(t), "export")
	startClientCfg(t, ctx, config.ClientConfig{
		TowerURL:   towerURL,
		Token:      token,
		Name:       "consumer-daemon",
		StateFile:  filepath.Join(t.TempDir(), "daemon.state.json"),
		AutoExport: true,
		ExportDir:  dir,
	})

	sock := waitForTunnelSocket(t, ctx, towerURL, token, dir, "echo")
	roundTripSocket(t, sock, []byte("hello through the daemon's export dir"))
}

// Restarting the daemon must not leave a client row behind, even with exporting on.
//
// It used to. Exporting signed in a SECOND agent with no state file, so every start added
// a client row -- and so did every reconnect of a loop that retried every few seconds. An
// identity meant to be ephemeral left a permanent row, which read as the daemon creating
// a new client each time it ran. Consuming now rides the daemon's own connection, which
// needs no second identity at all.
func TestRestartingTheDaemonDoesNotAccumulateClients(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := config.ClientConfig{
		TowerURL:  towerURL,
		Token:     token,
		Name:      "laptop",
		StateFile: filepath.Join(t.TempDir(), "daemon.state.json"),
		ExportDir: filepath.Join(socketDir(t), "export"),
	}

	const runs = 3
	for i := 0; i < runs; i++ {
		runCtx, stop := context.WithCancel(ctx)
		startClientCfg(t, runCtx, cfg)
		// Wait until it has registered, so each run genuinely reached the tower rather
		// than being stopped before it got there.
		waitFor(t, func() bool {
			list, _ := apiGet[protocol.ListClientsResponse](t, ctx, towerURL, token, "/v1/clients")
			return len(list.Clients) > 0
		}, "the daemon to register")
		stop()
	}

	list, status := apiGet[protocol.ListClientsResponse](t, ctx, towerURL, token, "/v1/clients")
	if status != http.StatusOK {
		t.Fatalf("GET /v1/clients: status %d", status)
	}
	if len(list.Clients) != 1 {
		var got []string
		for _, c := range list.Clients {
			got = append(got, c.ID+" name="+c.Name)
		}
		t.Fatalf("after %d daemon runs the tower holds %d clients, want 1: %v",
			runs, len(list.Clients), got)
	}
}

// A tunnel that becomes reachable LATER gets a socket without restarting the daemon,
// and one that goes away has its socket removed.
//
// Both halves matter for the same reason: the directory is a view of what is reachable
// now. A socket that never appeared would mean an operator has to bounce the daemon to
// use a tunnel they just created; one that never disappeared would leave a path that
// accepts connections and can serve none.
func TestClientAutoExportTracksTunnelsAppearingAndLeaving(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startServerAgent(t, ctx, towerURL, token, "server")

	// An exporting client with no tunnels yet, so the one below is genuinely added
	// after the daemon is already up and reconciling.
	exporterState := filepath.Join(t.TempDir(), "exporter.state.json")
	exporterCfg := config.ClientConfig{
		TowerURL:  towerURL,
		Token:     token,
		Name:      "exporter",
		StateFile: exporterState,
	}
	runClientOnce(t, ctx, exporterCfg)
	exporterID := clientIDFromState(t, exporterState)
	startClientCfg(t, ctx, exporterCfg)

	dir := filepath.Join(socketDir(t), "export")
	startClientCfg(t, ctx, config.ClientConfig{
		TowerURL:   towerURL,
		Token:      token,
		Name:       "consumer-daemon",
		StateFile:  filepath.Join(t.TempDir(), "daemon.state.json"),
		AutoExport: true,
		ExportDir:  dir,
	})

	// The directory exists and is empty: nothing is reachable yet.
	waitUntilSocket(t, func() bool {
		_, err := os.Stat(dir)
		return err == nil
	}, "the export directory to be created")

	rest := towerclient.NewREST(towerURL, auth.BearerAuthorizer(token))
	tun, err := rest.CreateTunnel(ctx, protocol.CreateTunnelRequest{
		ClientID: exporterID,
		Name:     "late",
		Target:   echoAddr,
	})
	if err != nil {
		t.Fatalf("create tunnel: %v", err)
	}

	// Appearing: a socket shows up, and it carries bytes -- so this is the tunnel
	// becoming usable here, not just a file being created.
	sock := waitForTunnelSocket(t, ctx, towerURL, token, dir, "late")
	roundTripSocket(t, sock, []byte("reachable without a restart"))

	// Leaving: the socket is removed once the tunnel is gone.
	if err := rest.DeleteTunnel(ctx, tun.ID); err != nil {
		t.Fatalf("delete tunnel: %v", err)
	}
	waitUntilSocket(t, func() bool {
		_, err := os.Stat(sock)
		return os.IsNotExist(err)
	}, "the socket of a removed tunnel to be cleaned up")
}

// The export directory and its sockets are owner-only.
//
// A socket here reaches the tunnel with no further authentication of any kind, so its
// mode IS the access control. A world-writable one would hand tunnel access to every
// local account on the machine.
func TestClientAutoExportPermissions(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startServerAgent(t, ctx, towerURL, token, "server")
	startExporter(t, ctx, towerURL, token, "exporter", echoAddr, "")

	dir := filepath.Join(socketDir(t), "export")
	startClientCfg(t, ctx, config.ClientConfig{
		TowerURL:   towerURL,
		Token:      token,
		Name:       "consumer-daemon",
		StateFile:  filepath.Join(t.TempDir(), "daemon.state.json"),
		AutoExport: true,
		ExportDir:  dir,
	})

	sock := waitForTunnelSocket(t, ctx, towerURL, token, dir, "echo")

	// The directory's mode is what holds during the moment between bind and chmod, so
	// it is as load-bearing as the socket's own.
	di, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat export dir: %v", err)
	}
	if got := di.Mode().Perm(); got != exportdir.DirMode {
		t.Errorf("export dir mode = %04o, want %04o: anything else lets another local "+
			"account traverse to the sockets", got, exportdir.DirMode)
	}

	si, err := os.Stat(sock)
	if err != nil {
		t.Fatalf("stat socket: %v", err)
	}
	if si.Mode()&fs.ModeSocket == 0 {
		t.Errorf("%s is not a socket (mode %v)", sock, si.Mode())
	}
	if got := si.Mode().Perm(); got != exportdir.SocketMode {
		t.Errorf("socket mode = %04o, want %04o: connecting to this socket reaches the "+
			"tunnel with no further authentication", got, exportdir.SocketMode)
	}
}

// roundTripSocket dials an export socket and round-trips msg through it, retrying the
// whole exchange until it succeeds.
//
// The retry is not papering over flakiness: the socket existing genuinely does not mean
// the tunnel is ready. The daemon binds it as soon as the tower reports the tunnel as
// reachable, but a connection is only served once the EXPORTING client has dialed a
// server and is holding that session open -- a separate machine's separate step. Until
// then the exporter's Dial fails and the connection is closed, which arrives here as
// EOF. A consumer sees the same thing, which is why dialTunnel retries too.
func roundTripSocket(t *testing.T, sock string, msg []byte) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		err := tryRoundTripSocket(sock, msg)
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no byte round-trip through %s: %v", sock, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// tryRoundTripSocket is one attempt, returning the error rather than failing the test.
func tryRoundTripSocket(sock string, msg []byte) error {
	conn, err := net.DialTimeout("unix", sock, 2*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	if _, err := conn.Write(msg); err != nil {
		return err
	}
	buf := make([]byte, len(msg))
	if _, err := io.ReadFull(conn, buf); err != nil {
		return err
	}
	if string(buf) != string(msg) {
		return fmt.Errorf("echo mismatch: got %q, want %q", buf, msg)
	}
	return nil
}

// reconcileDeadline is how long to allow for the export directory to catch up with a
// change.
//
// It exceeds one full reconcile interval on purpose. A tunnel created or deleted on
// ANOTHER client is not something this daemon is pushed: the daemon is nudged when its
// OWN assignment changes, and everything else is discovered by the periodic reconcile.
// So the worst case here is a change landing just after a tick, and a deadline shorter
// than the interval would fail on nothing but timing.
var reconcileDeadline = exportdir.DefaultInterval + 10*time.Second

// waitUntilSocket waits for cond to hold, polling, for as long as a reconcile may take.
func waitUntilSocket(t *testing.T, cond func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(reconcileDeadline)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// waitForSocket waits for a named socket to appear in dir and returns its path.
//
// The failure message lists what IS there, because "the socket did not appear" and "it
// appeared under a different name" are different bugs and the directory listing is what
// distinguishes them.
func waitForSocket(t *testing.T, dir, name string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	deadline := time.Now().Add(reconcileDeadline)
	for time.Now().Before(deadline) {
		if info, err := os.Stat(path); err == nil && info.Mode()&fs.ModeSocket != 0 {
			return path
		}
		time.Sleep(100 * time.Millisecond)
	}
	entries, _ := os.ReadDir(dir)
	var have []string
	for _, e := range entries {
		have = append(have, e.Name())
	}
	t.Fatalf("socket %s did not appear in %s; the directory holds %v", name, dir, have)
	return ""
}

// waitForTunnelSocket waits for the socket of the tunnel called name, resolving the name
// to the tower-issued id the socket is actually named after.
//
// Tests say which TUNNEL they mean while the filesystem says id, so the lookup lives
// here rather than as a literal in each test: a hardcoded file name would pin the naming
// scheme in a dozen places and say nothing about why.
func waitForTunnelSocket(t *testing.T, ctx context.Context, towerURL, token, dir, name string) string {
	t.Helper()
	var id string
	waitFor(t, func() bool {
		list, _ := apiGet[protocol.ListTunnelsResponse](t, ctx, towerURL, token, "/v1/tunnels")
		for _, tun := range list.Tunnels {
			if tun.Name == name {
				id = tun.ID
				return true
			}
		}
		return false
	}, "the tower to hold a tunnel called "+name)
	return waitForSocket(t, dir, id+".sock")
}
