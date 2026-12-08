// Command e2ectl is the container-level end-to-end verifier. It connects to a tower as a
// consumer (server role when MOLE_E2E_ROLE=server), dials the tunnel named
// MOLE_E2E_TUNNEL (default "echo") and round-trips bytes, exiting non-zero on failure.
//
// Credentials come from MOLE_USERNAME/MOLE_PASSWORD or MOLE_TOKEN. With
// MOLE_E2E_TENANT_USER set it also provisions that account (needs MOLE_E2E_ADMIN_TOKEN)
// and requires that it cannot reach the same tunnel.
package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/towerclient"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/molesdk"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "e2ectl: FAIL:", err)
		os.Exit(1)
	}
	fmt.Println("e2ectl: PASS")
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func run() error {
	towerURL := env("MOLE_TOWER_URL", "http://tower:8080")
	tunnelName := env("MOLE_E2E_TUNNEL", "echo")
	role := molesdk.RoleClient
	if env("MOLE_E2E_ROLE", "client") == "server" {
		role = molesdk.RoleServer
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	token, err := credential(ctx, towerURL)
	if err != nil {
		return err
	}

	// Retry until the tower is reachable and the exporter has registered its tunnel.
	c, err := connect(ctx, molesdk.Options{TowerURL: towerURL, Token: token, Name: "e2ectl", Role: role})
	if err != nil {
		return fmt.Errorf("connect tower %s: %w", towerURL, err)
	}
	defer c.Close()

	tunnelID, err := waitForTunnel(ctx, c, tunnelName)
	if err != nil {
		return err
	}
	fmt.Printf("e2ectl: found tunnel %q id=%s\n", tunnelName, tunnelID)

	conn, err := dial(ctx, c, tunnelID)
	if err != nil {
		return fmt.Errorf("dial tunnel %s: %w", tunnelID, err)
	}
	defer conn.Close()

	msg := []byte("hello mole e2e")
	if _, err := conn.Write(msg); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	buf := make([]byte, len(msg))
	if _, err := io.ReadFull(conn, buf); err != nil {
		return fmt.Errorf("read: %w", err)
	}
	if string(buf) != string(msg) {
		return fmt.Errorf("echo mismatch: got %q want %q", buf, msg)
	}
	fmt.Printf("e2ectl: round-trip OK (%d bytes)\n", len(msg))

	if tenant := strings.TrimSpace(os.Getenv("MOLE_E2E_TENANT_USER")); tenant != "" {
		return checkTenantDenied(ctx, towerURL, tenant, tunnelID)
	}
	return nil
}

// checkTenantDenied asserts that an unrelated account cannot reach the tunnel this run
// used.
func checkTenantDenied(ctx context.Context, towerURL, tenant, tunnelID string) error {
	password := env("MOLE_E2E_TENANT_PASSWORD", "e2e-tenant-password")
	if err := provisionUser(ctx, towerURL, tenant, password); err != nil {
		return err
	}
	rest := towerclient.NewREST(towerURL, nil)
	resp, err := rest.SignIn(ctx, tenant, password)
	if err != nil {
		return fmt.Errorf("sign in as %s: %w", tenant, err)
	}

	// A tenant session must not register a server: that would grant it reach over every
	// other owner's tunnels.
	if _, err := molesdk.Connect(ctx, molesdk.Options{
		TowerURL: towerURL, Token: resp.Token, Name: "e2ectl-tenant-server",
		Role: molesdk.RoleServer,
	}); err == nil {
		return fmt.Errorf("tenant %s registered a server", tenant)
	}
	fmt.Printf("e2ectl: tenant %s cannot register a server, as expected\n", tenant)

	tc, err := molesdk.Connect(ctx, molesdk.Options{
		TowerURL: towerURL, Token: resp.Token, Name: "e2ectl-tenant",
	})
	if err != nil {
		return fmt.Errorf("connect as %s: %w", tenant, err)
	}
	defer tc.Close()

	if _, err := tc.GetTunnel(ctx, tunnelID); err == nil {
		return fmt.Errorf("tenant %s read tunnel %s, which it does not own", tenant, tunnelID)
	}
	if _, err := tc.Dial(ctx, tunnelID); err == nil {
		return fmt.Errorf("tenant %s dialed tunnel %s, which it does not own", tenant, tunnelID)
	}
	fmt.Printf("e2ectl: tenant %s cannot reach tunnel %s, as expected\n", tenant, tunnelID)
	return nil
}

// provisionUser creates an account using an admin token. An existing account is not an
// error, so a rerun works.
func provisionUser(ctx context.Context, towerURL, user, password string) error {
	admin := strings.TrimSpace(os.Getenv("MOLE_E2E_ADMIN_TOKEN"))
	if admin == "" {
		return fmt.Errorf("checking tenant isolation needs MOLE_E2E_ADMIN_TOKEN")
	}
	rest := towerclient.NewREST(towerURL, auth.BearerAuthorizer(admin))
	var lastErr error
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		_, err := rest.CreateUser(ctx, protocol.CreateUserRequest{Username: user, Password: password})
		if err == nil {
			fmt.Printf("e2ectl: provisioned account %s\n", user)
			return nil
		}
		// 400 means the account already exists.
		if strings.Contains(err.Error(), "status 400") {
			return nil
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	return fmt.Errorf("provision account %s: %w", user, lastErr)
}

// credential returns the bearer token to use: from a password sign-in when a username is
// supplied, otherwise MOLE_TOKEN.
func credential(ctx context.Context, towerURL string) (string, error) {
	user := strings.TrimSpace(os.Getenv("MOLE_USERNAME"))
	if user == "" {
		return os.Getenv("MOLE_TOKEN"), nil
	}
	rest := towerclient.NewREST(towerURL, nil)
	// The tower may still be starting.
	var lastErr error
	for {
		resp, err := rest.SignIn(ctx, user, os.Getenv("MOLE_PASSWORD"))
		if err == nil {
			fmt.Printf("e2ectl: signed in as %s\n", user)
			return resp.Token, nil
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("sign in as %s: %w (last: %v)", user, ctx.Err(), lastErr)
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// connect retries molesdk.Connect until the tower accepts the agent.
func connect(ctx context.Context, opts molesdk.Options) (*molesdk.Client, error) {
	var lastErr error
	for {
		c, err := molesdk.Connect(ctx, opts)
		if err == nil {
			return c, nil
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("%w (last: %v)", ctx.Err(), lastErr)
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// waitForTunnel polls the tower until a tunnel with the given name appears.
func waitForTunnel(ctx context.Context, c *molesdk.Client, name string) (string, error) {
	for {
		tunnels, err := c.ListTunnels(ctx, "")
		if err == nil {
			for _, t := range tunnels {
				if t.Name == name {
					return t.ID, nil
				}
			}
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("tunnel %q not found: %w", name, ctx.Err())
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// dial retries Client.Dial until the exporting client is ready to serve.
func dial(ctx context.Context, c *molesdk.Client, tunnelID string) (net.Conn, error) {
	var lastErr error
	for {
		nc, derr := c.Dial(ctx, tunnelID)
		if derr == nil {
			return nc, nil
		}
		lastErr = derr
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("%w (last: %v)", ctx.Err(), lastErr)
		case <-time.After(500 * time.Millisecond):
		}
	}
}
