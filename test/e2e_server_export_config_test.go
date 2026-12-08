package e2e

// Auto-export is settable from a config file and from the environment, which is how a
// compose or systemd deployment configures a server.

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/tower"
)

func TestServerAutoExportFromConfigFile(t *testing.T) {
	t.Parallel()
	exportDir := filepath.Join(socketDir(t), "server-export")

	// Written and read as a file so the json tags are under test.
	path := filepath.Join(t.TempDir(), config.ServerConfigFile)
	writeJSON(t, path, map[string]any{
		"auto_export": true,
		"export_dir":  exportDir,
	})

	cfg := config.DefaultServer()
	if err := config.LoadRole(path, nil, &cfg); err != nil {
		t.Fatalf("load server config: %v", err)
	}
	if !cfg.AutoExport {
		t.Fatal("auto_export in the config file did not enable auto-export")
	}
	if cfg.ExportDir != exportDir {
		t.Fatalf("export_dir = %q, want %q", cfg.ExportDir, exportDir)
	}

	assertServerExports(t, cfg, exportDir)
}

// Not parallel: t.Setenv mutates process state.
func TestServerAutoExportFromEnvironment(t *testing.T) {
	exportDir := filepath.Join(socketDir(t), "server-export")
	t.Setenv("MOLE_SERVER_AUTO_EXPORT", "true")
	t.Setenv("MOLE_SERVER_EXPORT_DIR", exportDir)
	// No config file exists, so the environment is what supplies these.
	t.Setenv(config.ConfigDirEnv, t.TempDir())

	cfg := config.DefaultServer()
	if err := config.LoadRole("", config.ServerConfigPaths(), &cfg); err != nil {
		t.Fatalf("load server config: %v", err)
	}
	if !cfg.AutoExport {
		t.Fatal("MOLE_SERVER_AUTO_EXPORT did not enable auto-export")
	}
	if cfg.ExportDir != exportDir {
		t.Fatalf("export_dir = %q, want %q", cfg.ExportDir, exportDir)
	}

	assertServerExports(t, cfg, exportDir)
}

// The client daemon is settable the same way.
func TestClientAutoExportFromConfigFileAndEnvironment(t *testing.T) {
	t.Run("file", func(t *testing.T) {
		dir := filepath.Join(socketDir(t), "client-export")
		path := filepath.Join(t.TempDir(), config.ClientConfigFile)
		writeJSON(t, path, map[string]any{
			"auto_export": true,
			"export_dir":  dir,
		})

		cfg := config.DefaultClient()
		if err := config.LoadRole(path, nil, &cfg); err != nil {
			t.Fatalf("load client config: %v", err)
		}
		if !cfg.AutoExport || cfg.ExportDir != dir {
			t.Fatalf("auto_export=%v export_dir=%q from a config file, want true and %q",
				cfg.AutoExport, cfg.ExportDir, dir)
		}
	})

	t.Run("env", func(t *testing.T) {
		dir := filepath.Join(socketDir(t), "client-export")
		t.Setenv("MOLE_CLIENT_AUTO_EXPORT", "true")
		t.Setenv("MOLE_CLIENT_EXPORT_DIR", dir)
		t.Setenv(config.ConfigDirEnv, t.TempDir())

		cfg := config.DefaultClient()
		if err := config.LoadRole("", config.ClientConfigPaths(), &cfg); err != nil {
			t.Fatalf("load client config: %v", err)
		}
		if !cfg.AutoExport || cfg.ExportDir != dir {
			t.Fatalf("auto_export=%v export_dir=%q from the environment, want true and %q",
				cfg.AutoExport, cfg.ExportDir, dir)
		}
	})
}

// assertServerExports starts a server from cfg against a fresh tower and asserts a
// reachable tunnel appears in exportDir as <tunnel-id>.sock, carrying bytes. A server
// names sockets by id because tunnel names repeat across owners.
func assertServerExports(t *testing.T, cfg config.ServerConfig, exportDir string) {
	t.Helper()
	echoAddr := startEchoServer(t)
	// The server registers with an admin credential and the exporting client with a
	// tenant one, so the server's reach comes from being admin.
	towerURL := startTower(t, config.TowerConfig{}, tower.WithResolver(localResolver(t,
		map[string]auth.Principal{
			serverAdminToken: serverAdmin(),
			tenantToken:      {OwnerID: "tenant", UserID: "tenant-user"},
		})))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg.TowerURL = towerURL
	cfg.Token = serverAdminToken
	cfg.Name = "exporting-server"
	cfg.StateFile = filepath.Join(t.TempDir(), "server.state.json")
	cfg.WSListen = "127.0.0.1:0"
	// One transport only: with WebRTC open the exporting client may attach over it.
	cfg.DisableWebRTC = true
	startServerAgentCfg(t, ctx, cfg)

	startExporter(t, ctx, towerURL, tenantToken, "exporter", echoAddr, "")

	// The tunnel id is not known up front, so wait for the one socket to appear. That can
	// take a full reconcile interval, since nothing pushes another client's tunnel to
	// this server.
	var sock string
	waitUntilSocket(t, func() bool {
		entries, err := os.ReadDir(exportDir)
		if err != nil {
			return false
		}
		for _, e := range entries {
			info, err := e.Info()
			if err != nil || info.Mode()&fs.ModeSocket == 0 {
				continue
			}
			if filepath.Ext(e.Name()) == ".sock" {
				sock = filepath.Join(exportDir, e.Name())
				return true
			}
		}
		return false
	}, "the server to export the tunnel as a socket in "+exportDir)

	// The socket existing does not mean the tunnel is ready. See roundTripSocket.
	roundTripSocket(t, sock, []byte("through the server's export dir"))
}

// writeJSON writes a config file, so a test exercises the json tags a deployment writes.
func writeJSON(t *testing.T, path string, body any) {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
}

// tenantToken is the exporting client's credential, distinct from the server's admin one.
const tenantToken = "tenant-token"
