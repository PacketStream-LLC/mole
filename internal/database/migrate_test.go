package database

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/PacketStream-LLC/mole/internal/model"
	"gorm.io/gorm"
)

// The auth provider's tables are redeclared here because pkg/auth/local depends on this
// package. drift_test.go checks that they mirror the originals.
type token struct {
	ID      uint   `gorm:"primaryKey"`
	Value   string `gorm:"uniqueIndex;size:191"`
	OwnerID string `gorm:"index;size:191"`
	UserID  string `gorm:"index;size:191"`
	Admin   bool
	Label   string `gorm:"size:191"`
}

type user struct {
	ID           string `gorm:"primaryKey;size:64"`
	Username     string `gorm:"uniqueIndex;size:191"`
	PasswordHash string `gorm:"size:255"`
	Admin        bool
}

type session struct {
	ID        string `gorm:"primaryKey;size:64"`
	TokenHash string `gorm:"uniqueIndex;size:64"`
	UserID    string `gorm:"index;size:64"`
	ExpiresAt time.Time
}

func allTables() []any {
	return append(model.AllModels(), &token{}, &user{}, &session{})
}

func TestMigrateSQLite(t *testing.T) {
	t.Parallel()
	dsn := filepath.Join(t.TempDir(), "migrate.db")
	db, err := Open(dsn)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	assertSchemaUsable(t, db)
}

// TestMigrateServerEngines runs the schema on Postgres and MySQL/MariaDB when a DSN is
// supplied, and skips without one so `go test ./...` needs no external server. CI
// supplies the DSNs (see deploy/test/docker-compose.db.yml). These engines fail in ways
// SQLite cannot: timestamps that will not scan, index limits, stricter types.
func TestMigrateServerEngines(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, env string }{
		{"postgres", "MOLE_TEST_POSTGRES_DSN"},
		{"mysql", "MOLE_TEST_MYSQL_DSN"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dsn := os.Getenv(tc.env)
			if dsn == "" {
				// MOLE_TEST_REQUIRE_DB turns a missing DSN into a failure, so a misconfigured CI
				// workflow cannot pass while checking nothing.
				if os.Getenv("MOLE_TEST_REQUIRE_DB") != "" {
					t.Fatalf("%s is not set but MOLE_TEST_REQUIRE_DB is: the %s engine was meant to be tested", tc.env, tc.name)
				}
				t.Skipf("%s not set; skipping %s migration test", tc.env, tc.name)
			}
			db, err := Open(dsn)
			if err != nil {
				t.Fatalf("Open %s: %v", tc.name, err)
			}
			// Drop first so a reused CI database does not hide a migration that only succeeds
			// against an existing schema.
			_ = db.Migrator().DropTable(allTables()...)
			assertSchemaUsable(t, db)
		})
	}
}

// assertSchemaUsable migrates the schema and then round-trips rows. AutoMigrate
// succeeding does not prove a timestamp survives, which a missing parseTime breaks.
func assertSchemaUsable(t *testing.T, db *gorm.DB) {
	t.Helper()

	if err := db.AutoMigrate(allTables()...); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	// Idempotent: a restart re-runs this against an existing schema.
	if err := db.AutoMigrate(allTables()...); err != nil {
		t.Fatalf("AutoMigrate (second run): %v", err)
	}

	// Postgres and MySQL enforce the foreign key to the tunnel's client. SQLite does not.
	if err := db.Create(&model.Client{ID: "cli-1", OwnerID: "o", Name: "cli"}).Error; err != nil {
		t.Fatalf("create client: %v", err)
	}
	want := model.Tunnel{ID: "tun-1", ClientID: "cli-1", Name: "web", Target: "127.0.0.1:80", Mode: "relayed"}
	if err := db.Create(&want).Error; err != nil {
		t.Fatalf("create tunnel: %v", err)
	}

	var got model.Tunnel
	if err := db.Where("id = ?", want.ID).First(&got).Error; err != nil {
		t.Fatalf("read tunnel: %v", err)
	}
	if got.Name != want.Name || got.Mode != want.Mode || got.Target != want.Target {
		t.Errorf("round trip = %+v, want name/mode/target from %+v", got, want)
	}
	// A zero timestamp means the column did not scan, which is what a MySQL DSN without
	// parseTime produces, without an error.
	if got.CreatedAt.IsZero() {
		t.Error("CreatedAt is zero after round trip: timestamps are not scanning")
	}

	// The unique index has to be enforced and not merely accepted as DDL.
	if err := db.Create(&token{Value: "dup", OwnerID: "o"}).Error; err != nil {
		t.Fatalf("create token: %v", err)
	}
	if err := db.Create(&token{Value: "dup", OwnerID: "o"}).Error; err == nil {
		t.Error("duplicate token value was accepted: the unique index is not enforced")
	}
}
