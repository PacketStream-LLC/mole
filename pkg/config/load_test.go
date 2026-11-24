package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// TestLoadRoleExplicitMissingErrors verifies that an explicitly requested config
// path that does not exist is an error.
func TestLoadRoleExplicitMissingErrors(t *testing.T) {
	cfg := DefaultClient()
	err := LoadRole(filepath.Join(t.TempDir(), "nope.json"), ClientConfigPaths(), &cfg)
	if err == nil {
		t.Fatal("expected error for explicit missing config path, got nil")
	}
}

// TestLoadRoleDefaultMissingSkipped verifies a missing default path is silently
// skipped, leaving defaults intact.
func TestLoadRoleDefaultMissingSkipped(t *testing.T) {
	cfg := DefaultClient()
	// Use a default path that certainly does not exist.
	missingDefault := filepath.Join(t.TempDir(), "absent-default.json")
	if err := LoadRole("", []string{missingDefault}, &cfg); err != nil {
		t.Fatalf("LoadRole with missing default should not error: %v", err)
	}
	if cfg.TowerURL != DefaultClient().TowerURL {
		t.Fatalf("defaults not preserved: TowerURL=%q", cfg.TowerURL)
	}
}

// A []string field tagged for env must actually be settable from env. Before slice
// support these were silently ignored, which reads as "the variable had no effect".
func TestLoadRoleParsesStringSliceFromEnv(t *testing.T) {
	cases := map[string][]string{
		"stun:a.example:3478":                          {"stun:a.example:3478"},
		"stun:a.example:3478,turn:b.example:3478":      {"stun:a.example:3478", "turn:b.example:3478"},
		"stun:a.example:3478 turn:b.example:3478":      {"stun:a.example:3478", "turn:b.example:3478"},
		"stun:a.example:3478, turn:b.example:3478":     {"stun:a.example:3478", "turn:b.example:3478"},
		" stun:a.example:3478 ,, turn:b.example:3478 ": {"stun:a.example:3478", "turn:b.example:3478"},
	}
	for raw, want := range cases {
		t.Run(raw, func(t *testing.T) {
			t.Setenv("MOLE_CLIENT_ICE_SERVERS", raw)
			cfg := DefaultClient()
			if err := LoadRole("", nil, &cfg); err != nil {
				t.Fatalf("LoadRole: %v", err)
			}
			if len(cfg.ICEServers) != len(want) {
				t.Fatalf("ICEServers = %v, want %v", cfg.ICEServers, want)
			}
			for i, v := range want {
				if cfg.ICEServers[i] != v {
					t.Errorf("ICEServers = %v, want %v", cfg.ICEServers, want)
				}
			}
		})
	}
}

// Every tunnel-transport option must be settable from the environment alone, so a
// container needs no flags at all.
func TestTransportOptionsComeFromEnv(t *testing.T) {
	t.Setenv("MOLE_SERVER_WS_LISTEN", ":9100")
	t.Setenv("MOLE_SERVER_WS_ADVERTISE_URL", "wss://relay.example.com/data")
	t.Setenv("MOLE_SERVER_TCP_LISTEN", ":9200")
	t.Setenv("MOLE_SERVER_DISABLE_WEBRTC", "true")
	t.Setenv("MOLE_SERVER_PUBLIC_IP_OVERRIDE", "203.0.113.9")
	t.Setenv("MOLE_SERVER_OAUTH_TOKEN_URL", "https://issuer.example/token")
	t.Setenv("MOLE_SERVER_OAUTH_CLIENT_ID", "server-client")
	t.Setenv("MOLE_SERVER_OAUTH_CLIENT_SECRET", "server-secret")
	t.Setenv("MOLE_SERVER_OAUTH_AUDIENCE", "https://tower.example")

	cfg := DefaultServer()
	if err := LoadRole("", nil, &cfg); err != nil {
		t.Fatalf("LoadRole: %v", err)
	}
	if cfg.WSListen != ":9100" {
		t.Errorf("WSListen = %q, want :9100", cfg.WSListen)
	}
	if cfg.WSAdvertiseURL != "wss://relay.example.com/data" {
		t.Errorf("WSAdvertiseURL = %q", cfg.WSAdvertiseURL)
	}
	if cfg.TCPListen != ":9200" {
		t.Errorf("TCPListen = %q, want :9200", cfg.TCPListen)
	}
	if !cfg.DisableWebRTC {
		t.Error("DisableWebRTC should be true")
	}
	if cfg.PublicIPOverride != "203.0.113.9" {
		t.Errorf("PublicIPOverride = %q, want 203.0.113.9", cfg.PublicIPOverride)
	}
	if cfg.OAuthTokenURL != "https://issuer.example/token" || cfg.OAuthClientID != "server-client" ||
		cfg.OAuthClientSecret != "server-secret" || cfg.OAuthAudience != "https://tower.example" {
		t.Errorf("OAuth server config was not loaded from environment: %+v", cfg)
	}
}

// The same options must be settable from a config file, so a deployment can ship one
// file instead of a long command line.
func TestTransportOptionsComeFromFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.json")
	body := `{"ws_listen":":9100","ws_advertise_url":"wss://relay.example.com/data",` +
		`"tcp_listen":":9200","disable_webrtc":true,` +
		`"public_ip_override":"203.0.113.9","ice_servers":["stun:a.example:3478"]}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := DefaultServer()
	if err := LoadRole(path, nil, &cfg); err != nil {
		t.Fatalf("LoadRole: %v", err)
	}
	if cfg.WSListen != ":9100" || cfg.TCPListen != ":9200" {
		t.Errorf("listen addresses = %q/%q, want :9100/:9200", cfg.WSListen, cfg.TCPListen)
	}
	if cfg.WSAdvertiseURL != "wss://relay.example.com/data" {
		t.Errorf("WSAdvertiseURL = %q", cfg.WSAdvertiseURL)
	}
	if !cfg.DisableWebRTC {
		t.Error("DisableWebRTC should be true")
	}
	if cfg.PublicIPOverride != "203.0.113.9" {
		t.Errorf("PublicIPOverride = %q", cfg.PublicIPOverride)
	}
	if len(cfg.ICEServers) != 1 || cfg.ICEServers[0] != "stun:a.example:3478" {
		t.Errorf("ICEServers = %v", cfg.ICEServers)
	}
}

// A server must be usable with no configuration at all, so the default opens the
// transport that works through proxies on a publishable port.
func TestDefaultServerListensOnWebsocket(t *testing.T) {
	cfg := DefaultServer()
	if cfg.WSListen == "" {
		t.Error("the default server should open the websocket transport")
	}
	if cfg.TCPListen != "" {
		t.Error("tcp needs its own published port, so it must be opt-in")
	}
	// WebRTC is the exception among the transports: it needs no address configured
	// because it binds no port, so there is nothing for an operator to get right and no
	// reason to make them ask for it.
	if cfg.DisableWebRTC {
		t.Error("the webrtc transport should be open by default")
	}
}

// A client must listen on NOTHING, and there must be no way to ask it to.
//
// This is the guard on the inversion. The old default advertised "127.0.0.1:0" -- a
// loopback address, reachable only from the client's own machine, handed to consumers
// as if it were routable. It only ever worked because tests shared a network namespace.
// A client is reachable now by dialing out and holding the session, so the honest
// default is no listener at all.
func TestClientHasNoListenConfiguration(t *testing.T) {
	// The listen fields must not exist on a ClientConfig at all: leaving them present
	// but ignored would be an invitation to set one and expect it to work.
	for _, name := range []string{"WSListen", "TCPListen", "PublicIPOverride"} {
		if _, found := reflect.TypeOf(ClientConfig{}).FieldByName(name); found {
			t.Errorf("ClientConfig still has %s: a client never listens, so there must "+
				"be no way to configure one", name)
		}
	}

	// Nor may any of it arrive from the environment.
	for _, key := range []string{
		"MOLE_CLIENT_WS_LISTEN",
		"MOLE_CLIENT_TCP_LISTEN",
		"MOLE_CLIENT_PUBLIC_IP_OVERRIDE",
	} {
		t.Setenv(key, ":7100")
	}
	cfg := DefaultClient()
	if err := LoadRole("", nil, &cfg); err != nil {
		t.Fatalf("LoadRole: %v", err)
	}

	// The peer-to-peer path is available by default and still binds nothing, which is
	// why it is not a listener: both peers dial out and ICE negotiates between them.
	if cfg.DisableWebRTC {
		t.Error("the peer-to-peer path should be available by default")
	}
}

// TestLoadRoleReadsFileThenEnv verifies file values load and env overrides win.
func TestLoadRoleReadsFileThenEnv(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "client.json")
	if err := os.WriteFile(path, []byte(`{"tower_url":"http://file:8080","name":"from-file"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("MOLE_TOWER_URL", "http://env:9090")

	cfg := DefaultClient()
	if err := LoadRole(path, ClientConfigPaths(), &cfg); err != nil {
		t.Fatalf("LoadRole: %v", err)
	}
	// Env override wins over the file value.
	if cfg.TowerURL != "http://env:9090" {
		t.Errorf("TowerURL = %q, want env override", cfg.TowerURL)
	}
	// File value with no env override is retained.
	if cfg.Name != "from-file" {
		t.Errorf("Name = %q, want from-file", cfg.Name)
	}
}

// allow_ingress is unset unless given, which allows ingress, and only an explicit
// value -- from the environment or the file -- turns it off.
func TestAllowIngressDefaultsToAllowed(t *testing.T) {
	cfg := DefaultServer()
	if err := LoadRole("", nil, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.AllowIngress != nil || !cfg.IngressAllowed() {
		t.Fatalf("unset allow_ingress = %v, IngressAllowed = %v", cfg.AllowIngress, cfg.IngressAllowed())
	}

	t.Setenv("MOLE_SERVER_ALLOW_INGRESS", "false")
	cfg = DefaultServer()
	if err := LoadRole("", nil, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.AllowIngress == nil || cfg.IngressAllowed() {
		t.Fatalf("MOLE_SERVER_ALLOW_INGRESS=false gave %v", cfg.AllowIngress)
	}

	path := filepath.Join(t.TempDir(), "server.json")
	if err := os.WriteFile(path, []byte(`{"allow_ingress": false}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MOLE_SERVER_ALLOW_INGRESS", "")
	cfg = DefaultServer()
	if err := LoadRole(path, nil, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.IngressAllowed() {
		t.Fatal(`{"allow_ingress": false} in the file still allowed ingress`)
	}
}
