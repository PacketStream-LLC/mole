package database

import (
	"fmt"
	"net/url"
	"strings"
)

// mysqlDSN converts the URL form of a MySQL DSN into the Go form its driver
// requires, given everything after "mysql://".
//
// The driver takes "user:pass@tcp(host:port)/db?params" rather than a URL, so a
// mysql:// URL cannot be passed through. Accepting the URL form anyway is
// deliberate: every other engine here is configured with one, and Postgres and
// MariaDB sitting side by side in a compose file should not need two DSN grammars.
//
// Three parameters are set unless the caller overrides them. They are not stylistic:
//
//	parseTime=true    without it, DATETIME scans into []byte instead of time.Time
//	                  and every timestamp field fails to scan.
//	loc=UTC           timestamps are stored UTC; without this the driver interprets
//	                  them in the server's local zone and silently shifts them.
//	charset=utf8mb4   utf8 in MySQL is a three-byte subset that cannot store
//	                  four-byte characters, so a tunnel named with an emoji errors.
func mysqlDSN(rest string) (string, error) {
	u, err := url.Parse("mysql://" + rest)
	if err != nil {
		return "", fmt.Errorf("database: parse mysql DSN: %w", err)
	}

	host := u.Host
	if host == "" {
		host = "127.0.0.1:3306"
	} else if !strings.Contains(host, ":") {
		host += ":3306"
	}

	dbName := strings.TrimPrefix(u.Path, "/")
	if dbName == "" {
		return "", fmt.Errorf("database: mysql DSN names no database (expected mysql://user:pass@host/dbname)")
	}

	q := u.Query()
	for k, v := range map[string]string{
		"parseTime": "true",
		"loc":       "UTC",
		"charset":   "utf8mb4",
	} {
		if !q.Has(k) {
			q.Set(k, v)
		}
	}

	var cred string
	if u.User != nil {
		// Re-encoded rather than passed through: the driver parses this itself and
		// does not URL-decode, so a percent-escaped password would arrive wrong.
		name := u.User.Username()
		if pass, ok := u.User.Password(); ok {
			cred = name + ":" + pass + "@"
		} else if name != "" {
			cred = name + "@"
		}
	}

	return fmt.Sprintf("%stcp(%s)/%s?%s", cred, host, dbName, q.Encode()), nil
}
