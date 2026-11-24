package e2e

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/towerclient"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/tower"
)

func TestReregistrationKeepsCreationTime(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})
	ctx := context.Background()
	rest := towerclient.NewREST(towerURL, auth.BearerAuthorizer(token))

	srv, err := rest.RegisterServer(ctx, protocol.RegisterServerRequest{Name: "edge"})
	if err != nil {
		t.Fatalf("register server: %v", err)
	}
	before := serverCreatedAt(t, ctx, towerURL, token, srv.ID)

	time.Sleep(1100 * time.Millisecond)
	again, err := rest.RegisterServer(ctx, protocol.RegisterServerRequest{ID: srv.ID, Name: "edge-renamed"})
	if err != nil {
		t.Fatalf("re-register server: %v", err)
	}
	if again.ID != srv.ID {
		t.Fatalf("re-registering changed the server id: %s then %s", srv.ID, again.ID)
	}
	if after := serverCreatedAt(t, ctx, towerURL, token, srv.ID); after != before {
		t.Errorf("server created_at changed on re-registration: %s then %s", before, after)
	}
}

func TestServerCannotInventItsOwnID(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})
	ctx := context.Background()
	rest := towerclient.NewREST(towerURL, auth.BearerAuthorizer(token))

	_, err := rest.RegisterServer(ctx, protocol.RegisterServerRequest{ID: "invented-by-the-server", Name: "impostor"})
	if !towerclient.NotFound(err) {
		t.Fatalf("want a 404 for an id the tower never issued, got: %v", err)
	}
}

func TestServerReregistrationStaysOwnerless(t *testing.T) {
	t.Parallel()
	resolver := localResolver(t, map[string]auth.Principal{
		"ops-a": {OwnerID: "owner-a", UserID: "a", Admin: true},
		"ops-b": {OwnerID: "owner-b", UserID: "b", Admin: true},
	})
	towerURL := startTower(t, config.TowerConfig{}, tower.WithResolver(resolver))
	ctx := context.Background()

	srv, err := towerclient.NewREST(towerURL, auth.BearerAuthorizer("ops-a")).
		RegisterServer(ctx, protocol.RegisterServerRequest{Name: "edge"})
	if err != nil {
		t.Fatalf("register server: %v", err)
	}
	if _, err := towerclient.NewREST(towerURL, auth.BearerAuthorizer("ops-b")).
		RegisterServer(ctx, protocol.RegisterServerRequest{ID: srv.ID, Name: "edge"}); err != nil {
		t.Fatalf("re-register server as another admin: %v", err)
	}

	list, status := apiGet[protocol.ListServersResponse](t, ctx, towerURL, "ops-a", "/v1/servers")
	if status != http.StatusOK {
		t.Fatalf("GET /v1/servers: status %d", status)
	}
	// Servers belong to no owner, whichever admin's scope registered them, and
	// re-registering under another admin's scope must not give it one.
	for _, s := range list.Servers {
		if s.ID == srv.ID && s.OwnerID != "" {
			t.Fatalf("re-registration gave the server owner %q", s.OwnerID)
		}
	}
}

func TestConcurrentTunnelCreatesKeepNamesUnique(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})
	ctx := context.Background()
	rest := towerclient.NewREST(towerURL, auth.BearerAuthorizer(token))

	client, err := rest.RegisterClient(ctx, protocol.RegisterClientRequest{Name: "laptop"})
	if err != nil {
		t.Fatalf("register client: %v", err)
	}

	const racers = 8
	var wg sync.WaitGroup
	statuses := make(chan int, racers)
	for range racers {
		wg.Go(func() {
			_, err := rest.CreateTunnel(ctx, protocol.CreateTunnelRequest{ClientID: client.ID, Name: "web", Target: "127.0.0.1:80"})
			var se *towerclient.StatusError
			switch {
			case err == nil:
				statuses <- http.StatusCreated
			case errors.As(err, &se):
				statuses <- se.Status
			default:
				t.Errorf("create tunnel: %v", err)
			}
		})
	}
	wg.Wait()
	close(statuses)

	created := 0
	for status := range statuses {
		switch status {
		case http.StatusCreated:
			created++
		case http.StatusConflict:
		default:
			t.Errorf("concurrent create returned %d, want 201 or 409", status)
		}
	}
	if created != 1 {
		t.Fatalf("%d concurrent creates of one name succeeded, want exactly 1", created)
	}
}

func serverCreatedAt(t *testing.T, ctx context.Context, towerURL, token, serverID string) string {
	t.Helper()
	list, status := apiGet[protocol.ListServersResponse](t, ctx, towerURL, token, "/v1/servers")
	if status != http.StatusOK {
		t.Fatalf("GET /v1/servers: status %d", status)
	}
	for _, s := range list.Servers {
		if s.ID == serverID {
			return s.CreatedAt
		}
	}
	t.Fatalf("server %s is not listed", serverID)
	return ""
}
