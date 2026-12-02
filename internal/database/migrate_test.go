package database

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/PacketStream-LLC/mole/internal/model"
	"gorm.io/gorm"
)

// The auth provider's tables are redeclared here rather than imported from
// pkg/auth/local, which depends on this package and would form an import cycle. They
// must mirror the originals; the live migration is what would catch a drift.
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

// allTables returns every table mole migrates, tower and auth provider together.
func allTables() []any {
	return append(model.AllModels(), &token{}, &user{}, &session{})
}

// TestMigrateSQLite runs the full schema on SQLite, which needs no external server
// and so guards the default deployment on every run.
func TestMigrateSQLite(t *testing.T) {
	t.Parallel()
	dsn := filepath.Join(t.TempDir(), "migrate.db")
	db, err := Open(dsn)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	assertSchemaUsable(t, db)
}

// TestMigrateServerEngines runs the same schema on Postgres and MySQL/MariaDB when a
// DSN is supplied.
//
// It skips rather than fails without one: requiring a live server for `go test ./...`
// would make the default test run depend on external infrastructure. CI supplies the
// DSNs (see deploy/test/docker-compose.db.yml), which is where these must run,
// because the failures they catch -- timestamps that will not scan, per-engine index
// limits, stricter type enforcement -- cannot reproduce on SQLite.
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
				// Skipping is right locally but a silent pass in CI, where the whole
				// point of the job is that these ran. MOLE_TEST_REQUIRE_DB turns a
				// missing DSN into a failure so a misconfigured workflow cannot look
				// green while checking nothing.
				if os.Getenv("MOLE_TEST_REQUIRE_DB") != "" {
					t.Fatalf("%s is not set but MOLE_TEST_REQUIRE_DB is: the %s engine was meant to be tested", tc.env, tc.name)
				}
				t.Skipf("%s not set; skipping %s migration test", tc.env, tc.name)
			}
			db, err := Open(dsn)
			if err != nil {
				t.Fatalf("Open %s: %v", tc.name, err)
			}
			// Drop first so a reused CI database does not hide a migration that only
			// succeeds against an already-correct schema.
			_ = db.Migrator().DropTable(allTables()...)
			assertSchemaUsable(t, db)
		})
	}
}

// assertSchemaUsable migrates the schema and then exercises it: AutoMigrate
// succeeding proves the DDL is accepted, but not that a row survives a round trip
// with its timestamp intact, which is the failure mode a missing parseTime produces.
func assertSchemaUsable(t *testing.T, db *gorm.DB) {
	t.Helper()

	if err := db.AutoMigrate(allTables()...); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	// Idempotent: a restart re-runs this against an existing schema.
	if err := db.AutoMigrate(allTables()...); err != nil {
		t.Fatalf("AutoMigrate (second run): %v", err)
	}

	// The tunnel's client must exist first: Postgres and MySQL enforce the foreign key,
	// SQLite does not.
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
	// A zero timestamp means the column did not scan, which is what a MySQL DSN
	// without parseTime produces -- and it fails as a silent data fault, not an error.
	if got.CreatedAt.IsZero() {
		t.Error("CreatedAt is zero after round trip: timestamps are not scanning")
	}

	// The unique index has to be real, not merely accepted as DDL: a credential table
	// whose uniqueness is not enforced is a correctness problem, not a schema detail.
	if err := db.Create(&token{Value: "dup", OwnerID: "o"}).Error; err != nil {
		t.Fatalf("create token: %v", err)
	}
	if err := db.Create(&token{Value: "dup", OwnerID: "o"}).Error; err == nil {
		t.Error("duplicate token value was accepted: the unique index is not enforced")
	}
}
