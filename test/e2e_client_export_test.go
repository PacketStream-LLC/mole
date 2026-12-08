package e2e

// The client daemon's export directory: the sockets through which a machine running the
// daemon reaches other tunnels.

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

// A daemon with auto-export binds a socket per reachable tunnel, and the socket carries
// bytes to the tunnel's target.
func TestClientAutoExportServesEachReachableTunnel(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startServerAgent(t, ctx, towerURL, token, "server")
	// The exporter and the consuming daemon are separate clients of one owner.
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
		// Wait until it has registered, so each run reached the tower before being
		// stopped.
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

// A tunnel that becomes reachable later gets a socket without restarting the daemon, and
// one that goes away has its socket removed.
func TestClientAutoExportTracksTunnelsAppearingAndLeaving(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startServerAgent(t, ctx, towerURL, token, "server")

	// No tunnels yet, so the one below is added after the daemon is up and reconciling.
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

	sock := waitForTunnelSocket(t, ctx, towerURL, token, dir, "late")
	roundTripSocket(t, sock, []byte("reachable without a restart"))

	if err := rest.DeleteTunnel(ctx, tun.ID); err != nil {
		t.Fatalf("delete tunnel: %v", err)
	}
	waitUntilSocket(t, func() bool {
		_, err := os.Stat(sock)
		return os.IsNotExist(err)
	}, "the socket of a removed tunnel to be cleaned up")
}

// The export directory and its sockets are owner-only: a socket reaches the tunnel with
// no further authentication, so its mode is the access control.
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

	// The directory's mode is what protects the socket between bind and chmod.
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

// roundTripSocket dials an export socket and round-trips msg through it, retrying until
// it succeeds. The daemon binds the socket as soon as the tunnel is listed, but
// connections get EOF until the exporting client has attached to a server.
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

// tryRoundTripSocket is one attempt.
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

// reconcileDeadline exceeds one reconcile interval because a tunnel changed on another
// client is only discovered by the periodic reconcile.
var reconcileDeadline = exportdir.DefaultInterval + 10*time.Second

// waitUntilSocket polls cond for as long as a reconcile may take.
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

// waitForTunnelSocket waits for the socket of the tunnel called name. Sockets are named
// after the tower-issued id, so it resolves the name first.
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
