package e2e

// Initial seeding. The seed token works until an admin account exists, and is never
// written to the token table.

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

func TestSeedTokenIsIgnoredOnceAnAdminExists(t *testing.T) {
	t.Parallel()
	towerURL := startTower(t, config.TowerConfig{
		BootstrapToken:         "seed-me",
		BootstrapAdmin:         "operator",
		BootstrapAdminPassword: "operator-password",
	})
	if authenticates(t, towerURL, "seed-me") {
		t.Fatal("the seed token still authenticates on an instance that has an admin")
	}
}

func TestCreatingAnAdminRetiresTheSeedToken(t *testing.T) {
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

	if authenticates(t, towerURL, "seed-me") {
		t.Fatal("the seed token still authenticates after it created an admin")
	}
}

// Removing the configuration retires the token on the next start with the same database.
func TestRemovingTheConfiguredTokenRetiresIt(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "tower.db")

	first := startTower(t, config.TowerConfig{Database: dbPath, BootstrapToken: "seed-me"})
	if !authenticates(t, first, "seed-me") {
		t.Fatal("the seed token must authenticate while configured")
	}

	second := startTower(t, config.TowerConfig{Database: dbPath})
	if authenticates(t, second, "seed-me") {
		t.Fatal("the seed token still authenticates after being removed from the configuration")
	}
}

// The seed credential is never written to the database, so removing the option is enough
// to retire it.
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
