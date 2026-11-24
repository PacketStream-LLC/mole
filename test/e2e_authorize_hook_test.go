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

// projectHeader stands in for a vendor-defined request value. Core knows nothing
// about it: the client attaches it through an AuthorizeHook and the tower reads it
// in its Resolver, so the name lives only in vendor code (here, the test).
const projectHeader = "X-Test-Project-Id"

// projectResolver models a project-scoped deployment: the bearer token identifies
// the USER, the header names the PROJECT to act on, and the resolved owner is the
// project. A user may only act on projects they are a member of.
//
// This is the shape that mole core must support without knowing the header name --
// the same shape a project-scoped distribution implements against its own services.
// admins are the tokens this resolver treats as deployment operators. A server is
// registered with one, since registering one requires admin.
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
			// A project-scoped deployment cannot resolve an owner without knowing
			// which project the caller is acting on.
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

// projectAuthorizer is the client-side counterpart: it attaches the user's token
// and the selected project to every request, including the RPC handshake.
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

// TestAuthorizeHookProjectScope verifies the client-side auth seam: a vendor hook
// can attach a request value that the tower's resolver uses to scope ownership,
// with no vendor concept present in mole core. It also pins the negative case --
// without the hook the same token cannot reach anything, which is what makes the
// hook load-bearing rather than decorative.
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

	// The server carries the bytes, and authenticates through the same vendor hook: a
	// deployment with no static token still has to be able to run one. It uses the
	// operator credential, since registering a server requires admin.
	serverAuth, _ := projectAuthorizer(operator, projectOne)
	startServerAgentWithAuth(t, ctx, towerURL, serverAuth, "server-p1")

	// The exporter acts on project-one and registers a tunnel there.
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

	// A real tunnel works end to end under the project-scoped principal.
	conn := dialTunnel(t, ctx, consumer, tunnelID)
	defer conn.Close()
	roundTrip(t, conn, []byte("hello project-scoped"))

	// A member of a DIFFERENT project must not reach project-one's tunnel, even
	// though the tower authenticated their token successfully.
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

	// Claiming a project you are not a member of is forbidden, not merely empty.
	forgedAuth, _ := projectAuthorizer(userB, projectOne)
	if _, err := molesdk.Connect(ctx, molesdk.Options{
		TowerURL:  towerURL,
		Authorize: forgedAuth,
		StateFile: filepath.Join(t.TempDir(), "forged.json"),
	}); err == nil {
		t.Fatal("user-b registered against project-one without membership")
	}

	// Without the hook there is no project header, so the resolver cannot scope the
	// caller at all: the token alone is not enough.
	if _, err := molesdk.Connect(ctx, molesdk.Options{
		TowerURL:  towerURL,
		Token:     userA,
		StateFile: filepath.Join(t.TempDir(), "nohook.json"),
	}); err == nil {
		t.Fatal("a bare token registered without the project hook")
	}
}
