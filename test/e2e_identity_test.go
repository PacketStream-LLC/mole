package e2e

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/molesdk"
)

// TestIdentityPersistence verifies a client using a StateFile reuses the same
// tower-issued ID across reconnects.
func TestIdentityPersistence(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})
	stateFile := filepath.Join(t.TempDir(), "persist.state.json")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	first := connectSDK(t, ctx, molesdk.Options{TowerURL: towerURL, Token: token, StateFile: stateFile})
	id1 := first.ID()
	if id1 == "" {
		t.Fatal("expected non-empty id on first connect")
	}
	_ = first.Close()

	second := connectSDK(t, ctx, molesdk.Options{TowerURL: towerURL, Token: token, StateFile: stateFile})
	defer second.Close()
	id2 := second.ID()
	if id1 != id2 {
		t.Fatalf("identity not reused: first=%s second=%s", id1, id2)
	}
}

// TestAuthFailure verifies connecting with an invalid or empty token fails
// clearly (the REST register call is rejected with a 401-equivalent error).
func TestAuthFailure(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cases := []struct{ name, token string }{
		{"invalid token", "wrong-token"},
		{"empty token", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := molesdk.Connect(ctx, molesdk.Options{
				TowerURL:  towerURL,
				Token:     tc.token,
				StateFile: filepath.Join(t.TempDir(), "bad.state.json"),
			})
			if err == nil {
				t.Fatalf("expected auth failure for %s", tc.name)
			}
			if !strings.Contains(err.Error(), "401") {
				t.Fatalf("expected 401-equivalent error, got: %v", err)
			}
		})
	}
}
