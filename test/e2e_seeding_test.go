package e2e

// Initial seeding.
//
// A configured seed token is LIVE. Removing the flag or the environment variable is what
// retires it -- not the tower deciding, on the operator's behalf, that it is no longer
// needed. A credential that silently stopped working while still configured would be a
// setting that lies about itself.
//
// It is never written to the token table either, so nothing outlives the configuration:
// stop passing the value and it is gone, with no row to clean up and no other agent
// broken by its removal.

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PacketStream-LLC/mole/pkg/auth/local"
	"github.com/PacketStream-LLC/mole/pkg/config"
)

// authenticates reports whether a bearer token is accepted by an authenticated
// endpoint. /v1/clients requires a credential, so a 401 means the token is not live.
func authenticates(t *testing.T, towerURL, token string) bool {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, towerURL+"/v1/clients", nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /v1/clients: %v", err)
	}
	defer resp.Body.Close()
	return resp.StatusCode != http.StatusUnauthorized
}

// On a fresh instance with no admin, the seed token is the way in.
func TestSeedTokenWorksWhenNoAdminExists(t *testing.T) {
	t.Parallel()
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: "seed-me"})
	if !authenticates(t, towerURL, "seed-me") {
		t.Fatal("the seed token must authenticate on an instance with no admin")
	}
}

// A configured seed token keeps working after an admin exists.
//
// This is the behaviour an operator can predict: the option is set, so the credential
// works. Retiring it is done by removing it, which is a decision the deployment makes
// rather than one the tower makes for it.
func TestSeedTokenStaysLiveWhileConfigured(t *testing.T) {
	t.Parallel()
	towerURL := startTower(t, config.TowerConfig{
		BootstrapToken:         "seed-me",
		BootstrapAdmin:         "operator",
		BootstrapAdminPassword: "operator-password",
	})
	if !authenticates(t, towerURL, "seed-me") {
		t.Fatal("a configured seed token must stay live even once an admin account exists")
	}
}

// Creating an admin through the API does not revoke the credential that created it.
//
// A server may well be authenticating with the same value, so pulling it out from under
// the caller mid-run would break a working deployment as a side effect of provisioning.
func TestSeedTokenSurvivesCreatingAnAdmin(t *testing.T) {
	t.Parallel()
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: "seed-me"})

	body := strings.NewReader(`{"username":"operator","password":"hunter2-longer","admin":true}`)
	req, err := http.NewRequest(http.MethodPost, towerURL+"/v1/users", body)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer seed-me")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /v1/users: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/users: status = %d, want 201", resp.StatusCode)
	}

	if !authenticates(t, towerURL, "seed-me") {
		t.Fatal("creating an admin revoked the credential that created it")
	}
}

// Removing the configuration is what retires the token, and it takes effect on the next
// start with the same database.
func TestRemovingTheConfiguredTokenRetiresIt(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "tower.db")

	first := startTower(t, config.TowerConfig{Database: dbPath, BootstrapToken: "seed-me"})
	if !authenticates(t, first, "seed-me") {
		t.Fatal("the seed token must authenticate while configured")
	}

	// Same database, no seed token configured: the value is not a credential any more.
	second := startTower(t, config.TowerConfig{Database: dbPath})
	if authenticates(t, second, "seed-me") {
		t.Fatal("the seed token still authenticates after being removed from the configuration")
	}
}

// The seed credential is never written to the database.
//
// That is what makes removing the option sufficient. A stored row would keep working
// after the value was removed, so retiring it would mean deleting the row -- which
// silently breaks any agent configured with the same value.
func TestSeedTokenIsNeverPersisted(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "tower.db")
	startTower(t, config.TowerConfig{Database: dbPath, BootstrapToken: "seed-me"})

	db, err := local.OpenDB(dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	var n int64
	if err := db.Model(&local.Token{}).Where("value = ?", "seed-me").Count(&n).Error; err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 0 {
		t.Fatalf("the seed token was written to the token table (%d rows); it must be in-memory only", n)
	}
}
