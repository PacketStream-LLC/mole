// Command httpcheck is the HTTP-path end-to-end verifier. It performs HTTP GETs
// against one or more nginx reverse proxies (given as MOLE_HTTP_TARGETS, a
// comma-separated list of base URLs) and asserts each returns the deterministic
// origin body. Each proxy fronts a mole tunnel exposed locally as a Unix domain
// socket, so a 200 with the expected body proves the full path:
//
//	httporigin (no published port) -> mole tunnel -> UDS -> nginx -> httpcheck
//
// It exits 0 only when every target matches, so a docker-compose run can gate
// on its exit code.
package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// wantBody must match test/httporigin Body.
const wantBody = "mole-http-origin OK\n"

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "httpcheck: FAIL:", err)
		os.Exit(1)
	}
	fmt.Println("httpcheck: PASS")
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func run() error {
	raw := env("MOLE_HTTP_TARGETS", "http://client-nginx:80,http://server-nginx:80")
	var targets []string
	for _, t := range strings.Split(raw, ",") {
		if t = strings.TrimSpace(t); t != "" {
			targets = append(targets, t)
		}
	}
	if len(targets) == 0 {
		return fmt.Errorf("no targets configured")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	for _, t := range targets {
		if err := checkOne(ctx, t); err != nil {
			return fmt.Errorf("target %s: %w", t, err)
		}
		fmt.Printf("httpcheck: %s OK (body matched)\n", t)
	}
	return nil
}

// checkOne GETs the target, retrying until it returns the expected body or the
// context expires (the proxy + tunnel + exporting client may still be warming).
func checkOne(ctx context.Context, base string) error {
	client := &http.Client{Timeout: 5 * time.Second}
	var lastErr error
	for {
		body, err := get(ctx, client, base)
		if err == nil {
			if body == wantBody {
				return nil
			}
			lastErr = fmt.Errorf("body mismatch: got %q want %q", body, wantBody)
		} else {
			lastErr = err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w (last: %v)", ctx.Err(), lastErr)
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func get(ctx context.Context, client *http.Client, base string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/", nil)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("status %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return string(b), nil
}
