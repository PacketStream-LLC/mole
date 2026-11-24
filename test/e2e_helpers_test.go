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

// localResolver builds an in-memory auth.Resolver for tests from the given
// token->Principal map, letting tests model multiple distinct owners without a
// database or a vendor resolver. It is a thin wrapper around pkg/auth/memory.
func localResolver(t *testing.T, tokens map[string]auth.Principal) auth.Resolver {
	t.Helper()
	return memory.NewResolver(tokens)
}

// startTower starts a tower on an ephemeral port with the given config and
// options, waits until it is reachable and returns its base URL. The listen
// address and a temp database are filled in automatically.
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

// startExporter starts a client serving a single "echo" tunnel pointing at echoAddr
// with the given mode ("" defaults to relayed). It runs until ctx ends.
//
// The tunnel is PROVISIONED on the tower, not configured on the client: the client
// registers to be issued an id, the tunnel is defined against that id through the
// management API, and the client is then assigned it. There is no way to put a tunnel
// in a client's configuration, because the tower's rows are the only authority on
// which tunnels exist.
//
// Note the config: NO listen address of any kind. That is not an omission for
// brevity -- there is no such field on a client. The exporter becomes reachable by
// dialing a server and holding that session open, which is why every test that
// expects bytes to flow also starts a server.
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

// provisionTunnel gives a client an identity and then defines a tunnel on it through
// the tower, which is the only way a tunnel comes to exist.
//
// Registering first is not ceremony: a tunnel is defined against a CLIENT ID, and the
// tower is what allocates one. It returns the tunnel as the tower recorded it, so a
// caller can assert on the id and target it will later be assigned.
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

// runClientOnce registers a client, returns the tunnel assignment the tower gave it,
// and shuts it down.
//
// Registering and stopping is what a restart looks like to the tower, which is how the
// id-stability and survives-reconnect cases are exercised without waiting on timing.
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
	// The request carries the identity and nothing else, exactly as the real client's
	// does: a registration cannot declare a tunnel.
	req := protocol.RegisterClientRequest{ID: st.ID, Name: cfg.Name}
	rest := towerclient.NewREST(cfg.TowerURL, authorize)
	resp, err := rest.RegisterClient(ctx, req)
	if err != nil && req.ID != "" && towerclient.NotFound(err) {
		// Mirror the real client: an id the tower will not honour is not a permanent
		// failure, it is a prompt to ask for a new one. See client.register.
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

// startExporterP2P is startExporter with the peer-to-peer path enabled, so a "direct"
// tunnel can actually negotiate one instead of falling back to the server.
func startExporterP2P(t *testing.T, ctx context.Context, towerURL, token, name, echoAddr string, mode molesdk.Mode) {
	t.Helper()
	cfg := config.ClientConfig{
		TowerURL:  towerURL,
		Token:     token,
		Name:      name,
		StateFile: filepath.Join(t.TempDir(), name+".state.json"),
		// Nothing to enable: the peer-to-peer path is on by default. Still no listen
		// address either -- WebRTC binds no port, it answers offers arriving over this
		// client's tower signaling channel.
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

// setupSingleOwner wires a tower + server + exporting client + consumer for the common
// single-owner case and returns the consumer and the echo tunnel id.
//
// The server is not optional scenery. An exporting client has no listen address, so
// without a server to dial and hold a session to there is no path to the tunnel at all.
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

	// The tunnel being LISTED does not mean it can carry bytes yet: the exporter still
	// has to dial the server and hold that session open, which happens after
	// registration. Wait for a dial to actually succeed so callers that dial once, with
	// no retry of their own, are not racing the attachment.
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

// serverAdminToken is the credential the test servers register with. Registering a
// server requires ADMIN: a server carries every owner's tunnels, so it is deployment
// infrastructure rather than something a tenant provisions for itself.
const serverAdminToken = "server-admin-token"

// serverAdmin is the resolver entry for serverAdminToken, to be merged into a test's
// token map alongside its tenant tokens.
func serverAdmin() auth.Principal {
	return auth.Principal{OwnerID: "ops", UserID: "server-ops", Admin: true}
}

// startServerAgent starts a server agent (tunnel listener enabled) that
// runs until ctx ends. Relayed-mode tunnels route their bytes through it.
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

// startServerAgentCfg runs a server agent from an explicit config, for cases that
// need to control the bind and advertised addresses independently.
//
// A Run error is logged rather than swallowed. A server that failed to start looks
// exactly like one that started and had nothing to do, so every test downstream of it
// would fail on a symptom instead of the cause.
func startServerAgentCfg(t *testing.T, ctx context.Context, cfg config.ServerConfig) {
	t.Helper()
	srv := server.New(cfg)
	go func() {
		if err := srv.Run(ctx); err != nil && ctx.Err() == nil {
			t.Logf("server %s stopped: %v", cfg.Name, err)
		}
	}()
}

// startExporterNoP2P is startExporter with the peer-to-peer path turned OFF, for the
// fallback case: a "direct" tunnel on a client that can never answer a peer-to-peer
// offer must still carry bytes over a server.
//
// It has to be explicit now that the path is on by default. It used to be what
// startExporter produced on its own, which made the premise invisible -- and a default
// flipping the other way would have silently turned this into a test of the happy path.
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

// startServerAgentAsync is startServerAgent returning a channel closed when Run
// returns, for a test that asserts the server STOPS rather than that it serves.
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

// startServerAgentWithAuth is startServerAgent for deployments whose credentials come
// from an AuthorizeHook rather than a static token.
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

// freePortNumber returns just the port half of freePort, for cases that must name
// the same port in both a bind and an advertise address.
func freePortNumber(t *testing.T) string {
	t.Helper()
	_, port, err := net.SplitHostPort(freePort(t))
	if err != nil {
		t.Fatalf("split port: %v", err)
	}
	return port
}

// socketDir returns a SHORT temporary directory for Unix sockets, cleaned up with the
// test.
//
// t.TempDir cannot be used for these, and neither can the default temp directory on
// macOS. A Unix socket path is limited to about 104 bytes by the kernel (sun_path in
// sockaddr_un), and the budget goes fast:
//
//   - t.TempDir spends most of it on the test's own name -- /var/folders/.../T/
//     TestSomeLongName1234567890/001 is already around 96 characters on macOS;
//   - even a short directory under that leaves too little for a server's socket names,
//     which are "<tunnel-id>.sock" and a tunnel id is a 36-character UUID.
//
// Binding then fails with a bare EINVAL, which reads as a bug in the code under test
// rather than as the path being too long, so this is worth getting out of the way once.
//
// /tmp is used because it is short and world-writable on every platform that has Unix
// sockets at all, which is the same set of platforms these tests can run on. The system
// temp directory is the fallback for anywhere it is missing.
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

// roundTrip writes msg to conn and asserts the echo server returns it exactly.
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
