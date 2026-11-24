// Package database opens the tower's backing store on any of the engines mole
// supports: SQLite, PostgreSQL and MySQL/MariaDB.
//
// The engine is inferred from the DSN rather than configured separately. A DSN
// already names its engine -- "postgres://..." cannot mean anything else -- and a
// second setting could only ever agree with it or contradict it. There is no
// meaningful way to resolve a contradiction, so the option to create one is not
// offered.
//
// SQLite remains the default and needs no scheme: a bare path is the documented
// SQLite DSN, which keeps every existing deployment and `--database mole.db`
// working untouched.
package database

import (
	"fmt"
	"net/url"
	"strings"

	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Engine identifies a supported database backend.
type Engine string

// Parse determines the engine a DSN names and returns the DSN to hand its driver.
//
// A scheme selects the engine. Anything without one is a SQLite path, which is what
// makes `--database /data/mole-tower.db` keep working.
//
// The returned DSN is the driver's preferred form, which is not always the input:
// the MySQL driver takes a Go DSN ("user:pass@tcp(host)/db"), not a URL, so a
// mysql:// URL is translated. Postgres accepts its URL form directly.
func Parse(dsn string) (Engine, string, error) {
	trimmed := strings.TrimSpace(dsn)
	if trimmed == "" {
		return "", "", fmt.Errorf("database: empty DSN")
	}

	scheme, rest, found := strings.Cut(trimmed, "://")
	if !found {
		// No scheme: a SQLite path or one of its special forms (":memory:").
		return SQLite, trimmed, nil
	}

	switch strings.ToLower(scheme) {
	case "sqlite", "sqlite3", "file":
		// file: is SQLite's own URI form and must keep its prefix, since that is
		// what tells SQLite to parse query parameters at all.
		if strings.EqualFold(scheme, "file") {
			return SQLite, trimmed, nil
		}
		return SQLite, rest, nil
	case "postgres", "postgresql":
		// Normalized so the driver sees the scheme it documents.
		return Postgres, "postgres://" + rest, nil
	case "mysql", "mariadb":
		converted, err := mysqlDSN(rest)
		if err != nil {
			return "", "", err
		}
		return MySQL, converted, nil
	default:
		return "", "", fmt.Errorf(
			"database: unsupported DSN scheme %q; use sqlite://, postgres:// or mysql:// (or a bare path for SQLite)", scheme)
	}
}

const (
	SQLite   Engine = "sqlite"
	Postgres Engine = "postgres"
	MySQL    Engine = "mysql"
)

// Open opens dsn on whichever engine it names and returns a GORM handle.
//
// Callers own their own migrations: the tower and the local auth provider keep
// separate table sets and may share one database, so neither may migrate the
// other's tables.
func Open(dsn string) (*gorm.DB, error) {
	engine, target, err := Parse(dsn)
	if err != nil {
		return nil, err
	}

	var dialector gorm.Dialector
	switch engine {
	case SQLite:
		dialector = sqlite.Open(sqliteDSN(target))
	case Postgres:
		dialector = postgres.Open(target)
	case MySQL:
		dialector = mysql.Open(target)
	default:
		return nil, fmt.Errorf("database: unsupported engine %q", engine)
	}

	db, err := gorm.Open(dialector, &gorm.Config{
		Logger:         logger.Default.LogMode(logger.Silent),
		TranslateError: true,
	})
	if err != nil {
		// The DSN can carry a password, so it is not echoed. The engine and the
		// driver's own message are enough to act on.
		return nil, fmt.Errorf("database: open %s: %w", engine, err)
	}
	return db, nil
}

var sqliteConcurrencyDefaults = [][2]string{
	{"_journal_mode", "WAL"},
	{"_busy_timeout", "5000"},
	{"_txlock", "immediate"},
}

func sqliteDSN(target string) string {
	path, query, _ := strings.Cut(target, "?")
	params, err := url.ParseQuery(query)
	if err != nil {
		return target
	}
	for _, kv := range sqliteConcurrencyDefaults {
		if !params.Has(kv[0]) {
			params.Set(kv[0], kv[1])
		}
	}
	return path + "?" + params.Encode()
}
