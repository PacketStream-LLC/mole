// Command e2ectl is the container-level end-to-end verifier. It connects to a
// mole tower as a consumer (client role by default, server role when
// MOLE_E2E_ROLE=server), finds the tunnel named MOLE_E2E_TUNNEL ("echo" by
// default), dials it through the directly brokered tunnel connection and asserts a
// byte round-trip. It exits 0 on success and non-zero on any failure, so a
// docker-compose run can gate on its exit code.
//
// Credentials come from MOLE_USERNAME/MOLE_PASSWORD (a password sign-in, which is how
// a real client authenticates) or from MOLE_TOKEN.
//
// MOLE_E2E_TENANT_USER additionally checks OWNERSHIP ISOLATION after the round-trip
// succeeds: it provisions that unrelated account (needing MOLE_E2E_ADMIN_TOKEN) and
// requires that it can NOT reach the same tunnel. It runs in this process rather than
// a second container so it cannot be stranded by compose teardown ordering.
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

	// 1. Connect to the tower, retrying until it is reachable and the exporter
	//    has had time to register its tunnel.
	c, err := connect(ctx, molesdk.Options{TowerURL: towerURL, Token: token, Name: "e2ectl", Role: role})
	if err != nil {
		return fmt.Errorf("connect tower %s: %w", towerURL, err)
	}
	defer c.Close()

	// 2. Find the named tunnel.
	tunnelID, err := waitForTunnel(ctx, c, tunnelName)
	if err != nil {
		return err
	}
	fmt.Printf("e2ectl: found tunnel %q id=%s\n", tunnelName, tunnelID)

	// 3. Dial it and assert a byte round-trip through the echo target.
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

// checkTenantDenied asserts that an unrelated account cannot reach the tunnel this
// run just used. Ownership isolation is only demonstrated by the case that must fail.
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

	// A tenant session must not register a server: that would grant it reach over
	// every other owner's tunnels.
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

// provisionUser creates an account using an admin token. It tolerates an existing
// account so a rerun is idempotent.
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
		// 400 means the account is already there, which is success for our purposes.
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

// credential resolves the bearer token to use: a password sign-in when a username is
// supplied (the flow a real client uses), otherwise a pre-issued MOLE_TOKEN.
func credential(ctx context.Context, towerURL string) (string, error) {
	user := strings.TrimSpace(os.Getenv("MOLE_USERNAME"))
	if user == "" {
		return os.Getenv("MOLE_TOKEN"), nil
	}
	rest := towerclient.NewREST(towerURL, nil)
	// The tower may still be starting, so retry the sign-in rather than failing on a
	// cold start.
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
