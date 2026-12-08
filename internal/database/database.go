// Package database opens the tower's backing store on SQLite, PostgreSQL or
// MySQL/MariaDB. The engine is inferred from the DSN's scheme; a bare path is SQLite.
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

// Parse determines the engine a DSN names and returns the DSN to hand its driver. A
// scheme selects the engine and anything without one is a SQLite path. A mysql:// URL
// is translated, because the MySQL driver takes a Go DSN ("user:pass@tcp(host)/db").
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
		// file: is SQLite's own URI form. The prefix is what makes SQLite parse query
		// parameters, so it is kept.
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

// Open opens dsn on whichever engine it names and returns a GORM handle. Callers run
// their own migrations: the tower and the local auth provider keep separate table sets
// and may share one database.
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
		// The DSN can carry a password, so it is not echoed.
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
