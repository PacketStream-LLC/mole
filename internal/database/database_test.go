package database

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestParseSelectsEngine pins the DSN-to-engine mapping, including that a bare path
// stays SQLite -- every existing deployment passes one, so this is a compatibility
// guarantee, not a preference.
func TestParseSelectsEngine(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		dsn    string
		engine Engine
		target string
	}{
		{"bare path", "/data/mole-tower.db", SQLite, "/data/mole-tower.db"},
		{"relative path", "mole.db", SQLite, "mole.db"},
		{"in-memory", ":memory:", SQLite, ":memory:"},
		{"sqlite scheme stripped", "sqlite:///data/t.db", SQLite, "/data/t.db"},
		{"sqlite3 scheme stripped", "sqlite3:///data/t.db", SQLite, "/data/t.db"},
		// file: keeps its prefix: that prefix is what makes SQLite parse the query
		// string, so stripping it would silently drop options like ?cache=shared.
		{"file URI preserved", "file:/data/t.db?cache=shared", SQLite, "file:/data/t.db?cache=shared"},
		{"postgres", "postgres://u:p@db:5432/mole", Postgres, "postgres://u:p@db:5432/mole"},
		{"postgresql normalized", "postgresql://u:p@db/mole", Postgres, "postgres://u:p@db/mole"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			engine, target, err := Parse(tc.dsn)
			if err != nil {
				t.Fatalf("Parse(%q): %v", tc.dsn, err)
			}
			if engine != tc.engine {
				t.Errorf("engine = %q, want %q", engine, tc.engine)
			}
			if target != tc.target {
				t.Errorf("target = %q, want %q", target, tc.target)
			}
		})
	}
}

func TestSQLiteOpensForConcurrentWriters(t *testing.T) {
	t.Parallel()
	db, err := Open(filepath.Join(t.TempDir(), "tower.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	for pragma, want := range map[string]string{"journal_mode": "wal", "busy_timeout": "5000"} {
		var got string
		if err := db.Raw("PRAGMA " + pragma).Scan(&got).Error; err != nil {
			t.Fatalf("PRAGMA %s: %v", pragma, err)
		}
		if !strings.EqualFold(got, want) {
			t.Errorf("PRAGMA %s = %q, want %q", pragma, got, want)
		}
	}
}

func TestSQLiteDSNKeepsExplicitParams(t *testing.T) {
	t.Parallel()
	got := sqliteDSN("file:/data/t.db?cache=shared&_journal_mode=DELETE")
	for _, want := range []string{"file:/data/t.db?", "cache=shared", "_journal_mode=DELETE", "_busy_timeout=5000"} {
		if !strings.Contains(got, want) {
			t.Errorf("sqliteDSN = %q, missing %q", got, want)
		}
	}
	if strings.Contains(got, "_journal_mode=WAL") {
		t.Errorf("sqliteDSN = %q overrode an explicit journal mode", got)
	}
}

// TestParseRejectsBadDSN pins that an unusable DSN fails at startup with a message
// naming the supported schemes, rather than being passed to a driver that reports
// something less actionable.
func TestParseRejectsBadDSN(t *testing.T) {
	t.Parallel()
	for _, dsn := range []string{"", "   ", "mongodb://db/mole", "mysql://user@host"} {
		if _, _, err := Parse(dsn); err == nil {
			t.Errorf("Parse(%q) = nil error, want failure", dsn)
		}
	}
}

// TestMySQLDSNConversion pins the URL-to-Go-DSN translation, whose parameters are
// correctness requirements rather than tuning: without parseTime every timestamp
// column fails to scan.
func TestMySQLDSNConversion(t *testing.T) {
	t.Parallel()
	engine, got, err := Parse("mysql://mole:secret@mariadb:3306/moledb")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if engine != MySQL {
		t.Fatalf("engine = %q, want %q", engine, MySQL)
	}
	for _, want := range []string{
		"mole:secret@tcp(mariadb:3306)/moledb?",
		"parseTime=true",
		"loc=UTC",
		"charset=utf8mb4",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("DSN %q missing %q", got, want)
		}
	}
}

// TestMySQLDSNDefaultsAndOverrides pins that the port is defaulted and that an
// explicitly supplied parameter is not overwritten by ours.
func TestMySQLDSNDefaultsAndOverrides(t *testing.T) {
	t.Parallel()

	_, got, err := Parse("mysql://mole@mariadb/moledb")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !strings.Contains(got, "tcp(mariadb:3306)") {
		t.Errorf("DSN %q did not default the port to 3306", got)
	}
	if strings.Contains(got, ":@") {
		t.Errorf("DSN %q emitted an empty password separator", got)
	}

	_, got, err = Parse("mariadb://mole:p@h/db?loc=Local&charset=latin1")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !strings.Contains(got, "loc=Local") || strings.Contains(got, "loc=UTC") {
		t.Errorf("DSN %q overrode an explicit loc", got)
	}
	if !strings.Contains(got, "charset=latin1") {
		t.Errorf("DSN %q overrode an explicit charset", got)
	}
	// parseTime is still required for timestamps to scan, so it is filled in even
	// when other parameters were given.
	if !strings.Contains(got, "parseTime=true") {
		t.Errorf("DSN %q dropped parseTime", got)
	}
}
