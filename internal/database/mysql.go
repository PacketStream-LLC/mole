package database

import (
	"fmt"
	"net/url"
	"strings"
)

// mysqlDSN converts the URL form of a MySQL DSN, given everything after "mysql://",
// into the "user:pass@tcp(host:port)/db?params" form its driver requires. Three
// parameters are set unless the caller overrides them:
//
//	parseTime=true    without it DATETIME scans into []byte and every timestamp fails.
//	loc=UTC           timestamps are stored UTC; without it the driver reads them in
//	                  the server's local zone.
//	charset=utf8mb4   MySQL's utf8 cannot store four-byte characters such as emoji.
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
		// The driver does not URL-decode, so a percent-escaped password is decoded here.
		name := u.User.Username()
		if pass, ok := u.User.Password(); ok {
			cred = name + ":" + pass + "@"
		} else if name != "" {
			cred = name + "@"
		}
	}

	return fmt.Sprintf("%stcp(%s)/%s?%s", cred, host, dbName, q.Encode()), nil
}
