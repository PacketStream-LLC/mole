package e2e

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/PacketStream-LLC/mole/internal/client"
	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/server"
	"github.com/PacketStream-LLC/mole/internal/towerclient"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/auth/memory"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/molesdk"
	"github.com/PacketStream-LLC/mole/pkg/tower"
)

// localResolver builds an in-memory auth.Resolver from a token->Principal map.
func localResolver(t *testing.T, tokens map[string]auth.Principal) auth.Resolver {
	t.Helper()
	return memory.NewResolver(tokens)
}

// startTower starts a tower on an ephemeral port with a temp database, waits until it is
// reachable and returns its base URL.
func startTower(t *testing.T, cfg config.TowerConfig, opts ...tower.Option) string {
	t.Helper()
	addr := freePort(t)
	cfg.Listen = addr
	if cfg.Database == "" {
		cfg.Database = filepath.Join(t.TempDir(), "tower.db")
	}
	srv, err := tower.New(cfg, opts...)
	if err != nil {
		t.Fatalf("tower.New: %v", err)
	}
	go func() { _ = srv.Listen() }()
	t.Cleanup(func() { _ = srv.Shutdown(context.Background()) })
	waitReachable(t, addr)
	return "http://" + addr
}

// startExporter starts a client serving a single "echo" tunnel pointing at echoAddr with
// the given mode ("" defaults to relayed). It runs until ctx ends. A client has no listen
// address, so bytes only flow once a server is also running.
func startExporter(t *testing.T, ctx context.Context, towerURL, token, name, echoAddr string, mode molesdk.Mode) {
	t.Helper()
	cfg := config.ClientConfig{
		TowerURL:  towerURL,
		Token:     token,
		Name:      name,
		StateFile: filepath.Join(t.TempDir(), name+".state.json"),
	}
	provisionTunnel(t, ctx, cfg, auth.BearerAuthorizer(token), "echo", echoAddr, mode)
	startClientCfg(t, ctx, cfg)
}

// provisionTunnel registers a client to be issued an id, then defines a tunnel against
// that id through the tower. It returns the tunnel as the tower recorded it.
func provisionTunnel(t *testing.T, ctx context.Context, cfg config.ClientConfig, authorize auth.AuthorizeHook, name, target string, mode molesdk.Mode) protocol.TunnelDetail {
	t.Helper()
	registerClientAs(t, ctx, cfg, authorize)
	rest := towerclient.NewREST(cfg.TowerURL, authorize)
	tun, err := rest.CreateTunnel(ctx, protocol.CreateTunnelRequest{
		ClientID: clientIDFromState(t, cfg.StateFile),
		Name:     name,
		Target:   target,
		Mode:     string(mode),
	})
	if err != nil {
		t.Fatalf("provision tunnel %s on %s: %v", name, cfg.Name, err)
	}
	return tun
}

// startClientCfg runs a client from an explicit config until ctx ends.
func startClientCfg(t *testing.T, ctx context.Context, cfg config.ClientConfig) {
	t.Helper()
	c := client.New(cfg)
	go func() { _ = c.Run(ctx) }()
}

// runClientOnce registers a client, returns the tunnel assignment the tower gave it, and
// shuts it down, which is what a restart looks like to the tower.
func runClientOnce(t *testing.T, ctx context.Context, cfg config.ClientConfig) []protocol.TunnelAssignment {
	t.Helper()
	return registerClientAs(t, ctx, cfg, auth.BearerAuthorizer(cfg.Token))
}

// registerClientAs is runClientOnce for a deployment whose credential is an
// AuthorizeHook rather than a static token.
func registerClientAs(t *testing.T, ctx context.Context, cfg config.ClientConfig, authorize auth.AuthorizeHook) []protocol.TunnelAssignment {
	t.Helper()
	st, err := config.LoadState(cfg.StateFile)
	if err != nil {
		t.Fatalf("load state: %v", err)
	}
	// A registration carries the identity only; it cannot declare a tunnel.
	req := protocol.RegisterClientRequest{ID: st.ID, Name: cfg.Name}
	rest := towerclient.NewREST(cfg.TowerURL, authorize)
	resp, err := rest.RegisterClient(ctx, req)
	if err != nil && req.ID != "" && towerclient.NotFound(err) {
		// Like the real client, ask for a new id when the tower refuses the stored one.
		// See client.register.
		req.ID = ""
		resp, err = rest.RegisterClient(ctx, req)
	}
	if err != nil {
		t.Fatalf("register client %s: %v", cfg.Name, err)
	}
	if err := config.SaveState(cfg.StateFile, config.AgentState{ID: resp.ID}); err != nil {
		t.Fatalf("save state: %v", err)
	}
	return resp.Tunnels
}

// clientIDFromState reads the client id a registration persisted.
func clientIDFromState(t *testing.T, stateFile string) string {
	t.Helper()
	st, err := config.LoadState(stateFile)
	if err != nil {
		t.Fatalf("load state: %v", err)
	}
	if st.ID == "" {
		t.Fatal("no client id was persisted")
	}
	return st.ID
}

// startExporterP2P is startExporter for "direct" tunnels.
func startExporterP2P(t *testing.T, ctx context.Context, towerURL, token, name, echoAddr string, mode molesdk.Mode) {
	t.Helper()
	cfg := config.ClientConfig{
		TowerURL:  towerURL,
		Token:     token,
		Name:      name,
		StateFile: filepath.Join(t.TempDir(), name+".state.json"),
		// The peer-to-peer path is on by default.
	}
	provisionTunnel(t, ctx, cfg, auth.BearerAuthorizer(token), "echo", echoAddr, mode)
	startClientCfg(t, ctx, cfg)
}

// startExporterWithAuth is startExporter for deployments whose credentials come
// from an AuthorizeHook rather than a static token.
func startExporterWithAuth(t *testing.T, ctx context.Context, towerURL string, authorize auth.AuthorizeHook, name, echoAddr string) {
	t.Helper()
	cfg := config.ClientConfig{
		TowerURL:  towerURL,
		Name:      name,
		StateFile: filepath.Join(t.TempDir(), name+".state.json"),
	}
	provisionTunnel(t, ctx, cfg, authorize, "echo", echoAddr, "")
	c := client.NewWithAuthorizer(cfg, authorize)
	go func() { _ = c.Run(ctx) }()
}

// connectSDK connects an SDK client, retrying until the tower is ready.
func connectSDK(t *testing.T, ctx context.Context, opts molesdk.Options) *molesdk.Client {
	t.Helper()
	var lastErr error
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		c, err := molesdk.Connect(ctx, opts)
		if err == nil {
			return c
		}
		lastErr = err
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("connect sdk: %v", lastErr)
	return nil
}

// setupSingleOwner wires a tower, server, exporting client and consumer for one owner and
// returns the consumer and the echo tunnel id.
func setupSingleOwner(t *testing.T, ctx context.Context, mode molesdk.Mode) (*molesdk.Client, string) {
	t.Helper()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})
	startServerAgent(t, ctx, towerURL, token, "server")
	startExporter(t, ctx, towerURL, token, "exporter", echoAddr, mode)
	consumer := connectSDK(t, ctx, molesdk.Options{
		TowerURL:  towerURL,
		Token:     token,
		StateFile: filepath.Join(t.TempDir(), "consumer.state.json"),
	})
	t.Cleanup(func() { _ = consumer.Close() })
	tunnelID := waitForTunnel(t, ctx, consumer, "echo")

	// A listed tunnel cannot carry bytes until the exporter has attached to the server.
	// Wait for one dial to succeed so callers that dial once do not race that.
	warm := dialTunnel(t, ctx, consumer, tunnelID)
	_ = warm.Close()
	return consumer, tunnelID
}

// setupSingleOwnerNoServer is setupSingleOwner without a server, for cases that assert
// what happens when the exporter has nothing to attach to.
func setupSingleOwnerNoServer(t *testing.T, ctx context.Context, mode molesdk.Mode) (*molesdk.Client, string) {
	t.Helper()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})
	startExporter(t, ctx, towerURL, token, "exporter", echoAddr, mode)
	consumer := connectSDK(t, ctx, molesdk.Options{
		TowerURL:  towerURL,
		Token:     token,
		StateFile: filepath.Join(t.TempDir(), "consumer.state.json"),
	})
	t.Cleanup(func() { _ = consumer.Close() })
	tunnelID := waitForTunnel(t, ctx, consumer, "echo")
	return consumer, tunnelID
}

// serverAdminToken is the credential the test servers register with. Registering a server
// requires admin.
const serverAdminToken = "server-admin-token"

// serverAdmin is the resolver entry for serverAdminToken.
func serverAdmin() auth.Principal {
	return auth.Principal{OwnerID: "ops", UserID: "server-ops", Admin: true}
}

// startServerAgent starts a server agent with the tunnel listener enabled, running until
// ctx ends.
func startServerAgent(t *testing.T, ctx context.Context, towerURL, token, name string) {
	t.Helper()
	startServerAgentCfg(t, ctx, config.ServerConfig{
		TowerURL:  towerURL,
		Token:     token,
		Name:      name,
		StateFile: filepath.Join(t.TempDir(), name+".state.json"),
		WSListen:  "127.0.0.1:0",
	})
}

// startServerAgentCfg runs a server agent from an explicit config. A Run error is logged
// because a server that failed to start looks like an idle one.
func startServerAgentCfg(t *testing.T, ctx context.Context, cfg config.ServerConfig) {
	t.Helper()
	srv := server.New(cfg)
	go func() {
		if err := srv.Run(ctx); err != nil && ctx.Err() == nil {
			t.Logf("server %s stopped: %v", cfg.Name, err)
		}
	}()
}

// startExporterNoP2P is startExporter with the peer-to-peer path turned off, for the case
// where a "direct" tunnel must fall back to a server.
func startExporterNoP2P(t *testing.T, ctx context.Context, towerURL, token, name, echoAddr string, mode molesdk.Mode) {
	t.Helper()
	cfg := config.ClientConfig{
		TowerURL:      towerURL,
		Token:         token,
		Name:          name,
		StateFile:     filepath.Join(t.TempDir(), name+".state.json"),
		DisableWebRTC: true,
	}
	provisionTunnel(t, ctx, cfg, auth.BearerAuthorizer(token), "echo", echoAddr, mode)
	startClientCfg(t, ctx, cfg)
}

// startServerAgentAsync is startServerAgent returning a channel closed when Run returns.
func startServerAgentAsync(t *testing.T, ctx context.Context, towerURL, token, name string) <-chan struct{} {
	t.Helper()
	done := make(chan struct{})
	srv := server.New(config.ServerConfig{
		TowerURL:  towerURL,
		Token:     token,
		Name:      name,
		StateFile: filepath.Join(t.TempDir(), name+".state.json"),
		WSListen:  "127.0.0.1:0",
	})
	go func() {
		defer close(done)
		if err := srv.Run(ctx); err != nil && ctx.Err() == nil {
			t.Logf("server %s stopped: %v", name, err)
		}
	}()
	return done
}

// startServerAgentWithAuth is startServerAgent with an AuthorizeHook as the credential.
func startServerAgentWithAuth(t *testing.T, ctx context.Context, towerURL string, authorize auth.AuthorizeHook, name string) {
	t.Helper()
	cfg := config.ServerConfig{
		TowerURL:  towerURL,
		Name:      name,
		StateFile: filepath.Join(t.TempDir(), name+".state.json"),
		WSListen:  "127.0.0.1:0",
	}
	srv := server.NewWithAuthorizer(cfg, authorize)
	go func() { _ = srv.Run(ctx) }()
}

// freePortNumber returns the port half of freePort.
func freePortNumber(t *testing.T) string {
	t.Helper()
	_, port, err := net.SplitHostPort(freePort(t))
	if err != nil {
		t.Fatalf("split port: %v", err)
	}
	return port
}

// socketDir returns a short temporary directory for Unix sockets, cleaned up with the
// test. A socket path is limited to about 104 bytes (sun_path), which t.TempDir plus a
// "<tunnel-id>.sock" name exceeds on macOS, and bind then fails with EINVAL.
func socketDir(t *testing.T) string {
	t.Helper()
	base := "/tmp"
	if info, err := os.Stat(base); err != nil || !info.IsDir() {
		base = ""
	}
	dir, err := os.MkdirTemp(base, "mx")
	if err != nil {
		t.Fatalf("socket dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// roundTrip writes msg to conn and asserts the echo server returns it.
func roundTrip(t *testing.T, conn net.Conn, msg []byte) {
	t.Helper()
	if _, err := conn.Write(msg); err != nil {
		t.Fatalf("write: %v", err)
	}
	buf := make([]byte, len(msg))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(buf) != string(msg) {
		t.Fatalf("echo mismatch: got %d bytes, want %d", len(buf), len(msg))
	}
}
