package cli

// A stored login knows which tower it is for, and that is the only record of it:
// signing in writes no config file. So a command that starts from the built-in default
// must consult the stored session, or it looks for a credential belonging to a tower
// the user never signed in to -- and reports being signed out while a working one sits
// on disk.

import (
	"testing"

	"github.com/PacketStream-LLC/mole/pkg/config"
)

// storeSession writes a session for a tower, as `login` would.
func storeSession(t *testing.T, towerURL, token string) {
	t.Helper()
	store, err := newSessionStore()
	if err != nil {
		t.Fatalf("session store: %v", err)
	}
	if err := store.save(sessionCredentials{
		TowerURL: towerURL,
		Token:    token,
		Username: "alice",
	}); err != nil {
		t.Fatalf("save session: %v", err)
	}
}

// The bug this fixes: signing in to a remote tower and then running a command that
// starts from the 127.0.0.1 default reported "not signed in".
func TestStoredSessionSuppliesItsTowerURL(t *testing.T) {
	isolateCredentials(t)
	const remote = "http://192.0.2.10:8080"
	storeSession(t, remote, "mst_stored")

	cfg := config.DefaultClient()
	if cfg.TowerURL == remote {
		t.Fatal("the default tower URL must differ from the stored one for this test to mean anything")
	}

	applyStoredTowerURL(&cfg, false)
	if cfg.TowerURL != remote {
		t.Fatalf("tower URL = %q, want the stored login's %q", cfg.TowerURL, remote)
	}

	// And the token then resolves, which is the outcome that actually matters.
	if got := authorizedHeader(t, cfg, "Authorization"); got != "Bearer mst_stored" {
		t.Fatalf("authorization = %q, want the stored session's", got)
	}
}

// An explicit --tower is a statement of intent and must win, even over a stored
// session for somewhere else.
func TestExplicitTowerWinsOverStoredSession(t *testing.T) {
	isolateCredentials(t)
	storeSession(t, "http://stored.example.com", "mst_stored")

	cfg := config.DefaultClient()
	cfg.TowerURL = "http://explicit.example.com"
	applyStoredTowerURL(&cfg, true)

	if cfg.TowerURL != "http://explicit.example.com" {
		t.Fatalf("tower URL = %q, want the explicit one", cfg.TowerURL)
	}
	// A session for a different tower must NOT be sent to this one.
	if got := authorizedHeader(t, cfg, "Authorization"); got != "" {
		t.Fatal("a session for another tower was applied to an explicitly named one")
	}
}

// A tower URL from config or the environment is also explicit, so it is not replaced.
func TestConfiguredTowerWinsOverStoredSession(t *testing.T) {
	isolateCredentials(t)
	storeSession(t, "http://stored.example.com", "mst_stored")

	cfg := config.DefaultClient()
	cfg.TowerURL = "http://from-config.example.com"
	applyStoredTowerURL(&cfg, false)

	if cfg.TowerURL != "http://from-config.example.com" {
		t.Fatalf("tower URL = %q, want the configured value kept", cfg.TowerURL)
	}
}

// With no stored session the default is left alone, so a fresh install behaves as it
// always did.
func TestNoStoredSessionLeavesTheDefault(t *testing.T) {
	isolateCredentials(t)

	cfg := config.DefaultClient()
	want := cfg.TowerURL
	applyStoredTowerURL(&cfg, false)

	if cfg.TowerURL != want {
		t.Fatalf("tower URL = %q, want the default %q with no stored session", cfg.TowerURL, want)
	}
	if storedSessionTower() != "" {
		t.Error("storedSessionTower reported a tower with no session stored")
	}
}
