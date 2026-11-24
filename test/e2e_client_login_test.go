package e2e

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/towerclient"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/molesdk"
)

// TestClientLoginOwnsItsTunnels is the credential story a client actually uses: it
// signs in with a username and password, and the resulting session is what owns the
// tunnels it exports. Two users must not see each other's.
func TestClientLoginOwnsItsTunnels(t *testing.T) {
	t.Parallel()
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{
		BootstrapToken:         serverAdminToken,
		BootstrapAdmin:         "operator",
		BootstrapAdminPassword: "operator-password",
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	rest := towerclient.NewREST(towerURL, nil)

	// A client discovers HOW to authenticate before it has any credential.
	methods, err := rest.ClientAuthMethods(ctx)
	if err != nil {
		t.Fatalf("auth methods: %v", err)
	}
	if !hasMethod(methods.Methods, "password") {
		t.Fatalf("a local tower must advertise password sign-in, got %+v", methods.Methods)
	}

	// The operator creates two ordinary accounts through the API, using its own
	// session. This is the admin path: minting accounts requires admin.
	operatorToken := signIn(t, ctx, rest, "operator", "operator-password")
	adminREST := towerclient.NewREST(towerURL, auth.BearerAuthorizer(operatorToken))
	createUser(t, ctx, towerURL, operatorToken, "alice", "alice-password")
	createUser(t, ctx, towerURL, operatorToken, "bob", "bob-password")

	if _, err := adminREST.TowerInfo(ctx); err != nil {
		t.Fatalf("operator info: %v", err)
	}

	// A server carries the bytes, on a token the operator mints for it.
	//
	// It cannot reuse the seed token: this instance was provisioned with an admin
	// account, so the seed credential is already retired. Minting a per-server token is
	// what a provisioned deployment does, and it is revocable on its own.
	serverToken := createToken(t, ctx, towerURL, operatorToken, "server-1")
	startServerAgent(t, ctx, towerURL, serverToken, "server")

	// Alice's session is her client's credential.
	aliceToken := signIn(t, ctx, rest, "alice", "alice-password")
	startExporter(t, ctx, towerURL, aliceToken, "alice-exporter", echoAddr, "")

	alice := connectSDK(t, ctx, molesdk.Options{
		TowerURL: towerURL, Token: aliceToken,
		StateFile: filepath.Join(t.TempDir(), "alice.json"),
	})
	defer alice.Close()
	tunnelID := waitForTunnel(t, ctx, alice, "echo")

	// The tunnel is Alice's, and it carries bytes.
	conn := dialTunnel(t, ctx, alice, tunnelID)
	defer conn.Close()
	roundTrip(t, conn, []byte("hello as alice"))

	// Bob signs in with his own password and must not see it.
	bobToken := signIn(t, ctx, rest, "bob", "bob-password")
	bob := connectSDK(t, ctx, molesdk.Options{
		TowerURL: towerURL, Token: bobToken,
		StateFile: filepath.Join(t.TempDir(), "bob.json"),
	})
	defer bob.Close()
	if _, err := bob.GetTunnel(ctx, tunnelID); err == nil {
		t.Fatal("bob read alice's tunnel")
	}

	// A user session is not an admin credential, so bob cannot register a server.
	if _, err := molesdk.Connect(ctx, molesdk.Options{
		TowerURL: towerURL, Token: bobToken,
		StateFile: filepath.Join(t.TempDir(), "bob-server.json"),
		Role:      molesdk.RoleServer,
	}); err == nil {
		t.Fatal("a plain user session registered a server")
	}

	// Signing out revokes the session, so the credential stops working.
	if err := towerclient.NewREST(towerURL, auth.BearerAuthorizer(bobToken)).SignOut(ctx); err != nil {
		t.Fatalf("sign out: %v", err)
	}
	if _, err := towerclient.NewREST(towerURL, auth.BearerAuthorizer(bobToken)).TowerInfo(ctx); err == nil {
		t.Fatal("a signed-out session still authenticated")
	}
}

// TestSignInRejectsBadCredentials pins that a wrong password yields no token, with
// the same answer as an unknown user.
func TestSignInRejectsBadCredentials(t *testing.T) {
	t.Parallel()
	towerURL := startTower(t, config.TowerConfig{
		BootstrapAdmin:         "operator",
		BootstrapAdminPassword: "operator-password",
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	rest := towerclient.NewREST(towerURL, nil)
	if _, err := rest.SignIn(ctx, "operator", "wrong-password"); err == nil {
		t.Fatal("a wrong password produced a token")
	} else if !strings.Contains(err.Error(), "401") {
		t.Fatalf("expected 401, got: %v", err)
	}
	if _, err := rest.SignIn(ctx, "nobody", "wrong-password"); err == nil {
		t.Fatal("an unknown user produced a token")
	} else if !strings.Contains(err.Error(), "401") {
		t.Fatalf("expected 401, got: %v", err)
	}
}

func hasMethod(methods []protocol.AuthMethod, kind string) bool {
	for _, m := range methods {
		if m.Kind == kind {
			return true
		}
	}
	return false
}

func signIn(t *testing.T, ctx context.Context, rest *towerclient.REST, user, password string) string {
	t.Helper()
	resp, err := rest.SignIn(ctx, user, password)
	if err != nil {
		t.Fatalf("sign in as %s: %v", user, err)
	}
	if resp.Token == "" {
		t.Fatalf("sign in as %s returned no token", user)
	}
	return resp.Token
}

// createUser adds an account through the admin API.
func createUser(t *testing.T, ctx context.Context, towerURL, adminToken, user, password string) {
	t.Helper()
	status := apiPostJSON(t, ctx, towerURL, adminToken, "/v1/users",
		protocol.CreateUserRequest{Username: user, Password: password})
	if status != http.StatusCreated {
		t.Fatalf("create user %s: status %d", user, status)
	}
}

// createToken mints an admin agent token through the API and returns its value.
//
// Registering a server requires admin, so this is what an operator does for each
// server once the instance is provisioned and the seed credential is retired.
func createToken(t *testing.T, ctx context.Context, towerURL, adminToken, label string) string {
	t.Helper()
	var out protocol.CreateTokenResponse
	status := apiPostJSONInto(t, ctx, towerURL, adminToken, "/v1/tokens",
		protocol.CreateTokenRequest{Label: label, Admin: true}, &out)
	if status != http.StatusCreated {
		t.Fatalf("create token %s: status %d", label, status)
	}
	if out.Value == "" {
		t.Fatalf("create token %s returned no value", label)
	}
	return out.Value
}
