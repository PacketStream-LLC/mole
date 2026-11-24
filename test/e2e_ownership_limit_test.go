package e2e

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/ownership"
	"github.com/PacketStream-LLC/mole/pkg/tower"
)

// limitedStore is an external ownership store that also bounds how many resources of
// each kind one owner may hold, the way a vendor store backed by a central quota
// service does. It counts from its own records, so the limit is enforced by the store
// and not by anything in the tower.
type limitedStore struct {
	*externalStore
	limits map[ownership.Kind]int

	mu     sync.Mutex
	checks map[ownership.Kind]int
}

func (s *limitedStore) CheckLimit(_ context.Context, ownerID string, kind ownership.Kind) error {
	s.mu.Lock()
	s.checks[kind]++
	s.mu.Unlock()

	limit, ok := s.limits[kind]
	if !ok {
		return nil
	}
	s.externalStore.mu.Lock()
	defer s.externalStore.mu.Unlock()
	held := 0
	for k, owner := range s.owners {
		if owner == ownerID && strings.HasPrefix(k, string(kind)+"/") {
			held++
		}
	}
	if held >= limit {
		return fmt.Errorf("%w: %s may hold at most %d %ss", ownership.ErrLimitExceeded, ownerID, limit, kind)
	}
	return nil
}

func (s *limitedStore) checkCount(kind ownership.Kind) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.checks[kind]
}

var _ ownership.Limiter = (*limitedStore)(nil)

// TestOwnershipStoreLimits verifies the tower consults a Limiter-capable store before
// creating a client or a tunnel: an owner at its limit is refused with 409 and nothing
// is created, an existing client still re-registers, and an admin is not limited.
func TestOwnershipStoreLimits(t *testing.T) {
	t.Parallel()
	const tokenA = "owner-a-token"
	resolver := localResolver(t, map[string]auth.Principal{
		tokenA:           {OwnerID: "project-a", UserID: "a"},
		serverAdminToken: serverAdmin(),
	})
	store := &limitedStore{
		externalStore: newExternalStore(),
		limits:        map[ownership.Kind]int{ownership.KindClient: 1, ownership.KindTunnel: 1},
		checks:        map[ownership.Kind]int{},
	}
	towerURL := startTower(t, config.TowerConfig{},
		tower.WithResolver(resolver), tower.WithOwnership(store))
	ctx := context.Background()

	var first protocol.RegisterClientResponse
	if status := apiPostJSONInto(t, ctx, towerURL, tokenA, "/v1/clients",
		protocol.RegisterClientRequest{Name: "first"}, &first); status != http.StatusOK {
		t.Fatalf("first client: status %d, want 200", status)
	}

	// The owner is now at its client limit: a NEW client is refused and not created.
	if status := apiPostJSON(t, ctx, towerURL, tokenA, "/v1/clients",
		protocol.RegisterClientRequest{Name: "second"}); status != http.StatusConflict {
		t.Fatalf("client over limit: status %d, want 409", status)
	}
	if n := clientCount(t, ctx, towerURL, tokenA); n != 1 {
		t.Fatalf("refused registration left a row behind: %d clients, want 1", n)
	}

	// Reconnecting is re-registration, which must not count as a new client.
	checksBefore := store.checkCount(ownership.KindClient)
	if status := apiPostJSON(t, ctx, towerURL, tokenA, "/v1/clients",
		protocol.RegisterClientRequest{ID: first.ID, Name: "first"}); status != http.StatusOK {
		t.Fatalf("re-registration at the limit: status %d, want 200", status)
	}
	if store.checkCount(ownership.KindClient) != checksBefore {
		t.Fatal("re-registration consulted the client limit")
	}

	tunnel := func(token, name string) int {
		return apiPostJSON(t, ctx, towerURL, token, "/v1/tunnels", protocol.CreateTunnelRequest{
			ClientID: first.ID, Name: name, Target: "127.0.0.1:9",
		})
	}
	if status := tunnel(tokenA, "one"); status != http.StatusCreated {
		t.Fatalf("first tunnel: status %d, want 201", status)
	}
	if status := tunnel(tokenA, "two"); status != http.StatusConflict {
		t.Fatalf("tunnel over limit: status %d, want 409", status)
	}

	// An admin acting on the owner's client is not held to the owner's limit.
	if status := tunnel(serverAdminToken, "three"); status != http.StatusCreated {
		t.Fatalf("admin tunnel past the limit: status %d, want 201", status)
	}
}
