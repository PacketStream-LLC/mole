package e2e

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/molesdk"
	"github.com/PacketStream-LLC/mole/pkg/tower"
	"github.com/gofiber/fiber/v3"
)

// projectHeader stands in for a vendor-defined request value that core knows nothing
// about.
const projectHeader = "X-Test-Project-Id"

// projectResolver models a project-scoped deployment: the token identifies the user, the
// header names the project, and the resolved owner is the project. admins are the tokens
// treated as deployment operators.
func projectResolver(t *testing.T, members map[string][]string, admins ...string) auth.Resolver {
	t.Helper()
	isAdmin := make(map[string]bool, len(admins))
	for _, a := range admins {
		isAdmin[a] = true
	}
	return func(c fiber.Ctx) (auth.Principal, error) {
		user := auth.TokenFromRequest(c)
		if user == "" {
			return auth.Principal{}, auth.ErrUnauthenticated
		}
		if isAdmin[user] {
			return auth.Principal{OwnerID: "ops", UserID: user, Admin: true}, nil
		}
		projects, ok := members[user]
		if !ok {
			return auth.Principal{}, auth.ErrUnauthenticated
		}
		project := strings.TrimSpace(c.Get(projectHeader))
		if project == "" {
			// Without a project there is no owner to resolve.
			return auth.Principal{}, auth.ErrForbidden
		}
		for _, p := range projects {
			if p == project {
				return auth.Principal{OwnerID: project, UserID: user}, nil
			}
		}
		return auth.Principal{}, auth.ErrForbidden
	}
}

// projectAuthorizer attaches the user's token and the selected project to every request,
// including the RPC handshake.
func projectAuthorizer(token, project string) (auth.AuthorizeHook, *int32Counter) {
	calls := &int32Counter{}
	return auth.ChainAuthorizers(
		auth.BearerAuthorizer(token),
		func(_ context.Context, req *http.Request) error {
			calls.inc()
			req.Header.Set(projectHeader, project)
			return nil
		},
	), calls
}

type int32Counter struct {
	mu sync.Mutex
	n  int
}

func (c *int32Counter) inc() {
	c.mu.Lock()
	c.n++
	c.mu.Unlock()
}

func (c *int32Counter) get() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}

// TestAuthorizeHookProjectScope checks that a vendor hook can attach a request value the
// tower's resolver scopes ownership by, and that the token alone reaches nothing.
func TestAuthorizeHookProjectScope(t *testing.T) {
	t.Parallel()
	const userA, userB, operator = "user-a", "user-b", "ops-admin"
	const projectOne, projectTwo = "project-one", "project-two"

	resolver := projectResolver(t, map[string][]string{
		userA: {projectOne},
		userB: {projectTwo},
	}, operator)
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{}, tower.WithResolver(resolver))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// The server authenticates through the same hook, with the operator credential
	// because registering a server requires admin.
	serverAuth, _ := projectAuthorizer(operator, projectOne)
	startServerAgentWithAuth(t, ctx, towerURL, serverAuth, "server-p1")

	exporterAuth, _ := projectAuthorizer(userA, projectOne)
	startExporterWithAuth(t, ctx, towerURL, exporterAuth, "exporter-p1", echoAddr)

	consumerAuth, calls := projectAuthorizer(userA, projectOne)
	consumer := connectSDK(t, ctx, molesdk.Options{
		TowerURL:  towerURL,
		Authorize: consumerAuth,
		StateFile: filepath.Join(t.TempDir(), "consumer-p1.json"),
	})
	defer consumer.Close()

	tunnelID := waitForTunnel(t, ctx, consumer, "echo")
	if calls.get() == 0 {
		t.Fatal("AuthorizeHook was never invoked")
	}

	conn := dialTunnel(t, ctx, consumer, tunnelID)
	defer conn.Close()
	roundTrip(t, conn, []byte("hello project-scoped"))

	// A member of another project must not reach project-one's tunnel.
	otherAuth, _ := projectAuthorizer(userB, projectTwo)
	other := connectSDK(t, ctx, molesdk.Options{
		TowerURL:  towerURL,
		Authorize: otherAuth,
		StateFile: filepath.Join(t.TempDir(), "consumer-p2.json"),
	})
	defer other.Close()
	if _, err := other.GetTunnel(ctx, tunnelID); err == nil {
		t.Fatal("a member of project-two reached project-one's tunnel")
	}

	// Claiming a project you are not a member of is forbidden.
	forgedAuth, _ := projectAuthorizer(userB, projectOne)
	if _, err := molesdk.Connect(ctx, molesdk.Options{
		TowerURL:  towerURL,
		Authorize: forgedAuth,
		StateFile: filepath.Join(t.TempDir(), "forged.json"),
	}); err == nil {
		t.Fatal("user-b registered against project-one without membership")
	}

	// Without the hook there is no project header, so the resolver cannot scope the
	// caller.
	if _, err := molesdk.Connect(ctx, molesdk.Options{
		TowerURL:  towerURL,
		Token:     userA,
		StateFile: filepath.Join(t.TempDir(), "nohook.json"),
	}); err == nil {
		t.Fatal("a bare token registered without the project hook")
	}
}
