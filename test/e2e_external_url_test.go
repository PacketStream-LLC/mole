package e2e

// The tower's external URL.
//
// A tower cannot discover the address agents reach it at. Listen is a bind, and ":8080"
// names no host; behind a reverse proxy the scheme, host and port a client uses all
// belong to the proxy and appear on no local interface. So a deployment states it, and
// the tower reports it for the console and for anything generating a `--tower` value.

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/tower"
)

func TestExternalURLIsReported(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{
		BootstrapToken: token,
		ExternalURL:    "https://tower.example.com",
	})

	info, status := apiGet[protocol.TowerInfoResponse](t, context.Background(), towerURL, token, "/v1/info")
	if status != http.StatusOK {
		t.Fatalf("GET /v1/info: status %d", status)
	}
	if info.ExternalURL != "https://tower.example.com" {
		t.Fatalf("external_url = %q, want https://tower.example.com", info.ExternalURL)
	}
}

// Unset is valid: the console falls back to the origin it loaded from, which is right
// for a tower with a single name.
func TestExternalURLIsOptional(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	info, status := apiGet[protocol.TowerInfoResponse](t, context.Background(), towerURL, token, "/v1/info")
	if status != http.StatusOK {
		t.Fatalf("GET /v1/info: status %d", status)
	}
	if info.ExternalURL != "" {
		t.Fatalf("external_url = %q, want empty when unconfigured", info.ExternalURL)
	}
}

// A trailing slash is stripped so callers can join a path without doubling one.
func TestExternalURLTrailingSlashIsStripped(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{
		BootstrapToken: token,
		ExternalURL:    "https://tower.example.com/",
	})

	info, _ := apiGet[protocol.TowerInfoResponse](t, context.Background(), towerURL, token, "/v1/info")
	if info.ExternalURL != "https://tower.example.com" {
		t.Fatalf("external_url = %q, want the trailing slash stripped", info.ExternalURL)
	}
}

// A value that cannot be dialed is refused at startup rather than advertised.
//
// The failure mode this prevents is remote: an operator copies the address out of the
// console, it does not work, and nothing connects the two events. Failing at startup
// puts the error next to the mistake.
func TestExternalURLRejectsUndialableValues(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, url, wantErr string
	}{
		{"no scheme", "tower.example.com", "scheme"},
		{"wrong scheme", "ftp://tower.example.com", "scheme"},
		{"bind address", "http://0.0.0.0:8080", "bind address"},
		// A bare port parses with a Host of ":8080" but no hostname, so it lands on the
		// same check: it names a port to bind, not a host to reach.
		{"bare port", "http://:8080", "bind address"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := tower.New(config.TowerConfig{
				Listen:      "127.0.0.1:0",
				Database:    t.TempDir() + "/tower.db",
				ExternalURL: tc.url,
			})
			if err == nil {
				t.Fatalf("external_url %q was accepted; it cannot be dialed", tc.url)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error for %q = %v, want it to mention %q", tc.url, err, tc.wantErr)
			}
		})
	}
}
