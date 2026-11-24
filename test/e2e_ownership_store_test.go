package e2e

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/molesdk"
	"github.com/PacketStream-LLC/mole/pkg/ownership"
	"github.com/PacketStream-LLC/mole/pkg/tower"
)

// externalStore is a stand-in for a vendor ownership store backed by an external
// authorization service: the resource -> owner relation lives entirely in its own
// state, never in the tower's owner_id columns. It exists to prove the seam is
// genuinely replaceable, i.e. that the tower asks the store rather than querying
// its own tables.
type externalStore struct {
	mu sync.Mutex
	// owners maps "<kind>/<id>" to the owning owner id.
	owners map[string]string
	// names maps a client id to its name, for search filtering.
	names map[string]string
	// calls counts the ownership questions asked, proving the tower routes
	// through this store instead of its own database.
	calls int
}

func newExternalStore() *externalStore {
	return &externalStore{owners: map[string]string{}, names: map[string]string{}}
}

func key(kind ownership.Kind, id string) string { return string(kind) + "/" + id }

func (s *externalStore) Register(_ context.Context, r ownership.Resource) error {
	if r.OwnerID == "" {
		return fmt.Errorf("externalStore: owner id required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// A tunnel inherits its owner from the client that exports it, which this
	// store flattens at registration time.
	owner := r.OwnerID
	if r.Kind == ownership.KindTunnel && r.Parent != nil {
		if parentOwner, ok := s.owners[key(r.Parent.Kind, r.Parent.ID)]; ok {
			owner = parentOwner
		}
	}
	s.owners[key(r.Kind, r.ID)] = owner
	if r.Kind == ownership.KindClient {
		s.names[r.ID] = r.Name
	}
	return nil
}

func (s *externalStore) Unregister(_ context.Context, kind ownership.Kind, ids ...string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range ids {
		delete(s.owners, key(kind, id))
	}
	return nil
}

func (s *externalStore) IsOwnedBy(_ context.Context, ownerID string, kind ownership.Kind, id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if ownerID == "" {
		return false, nil
	}
	return s.owners[key(kind, id)] == ownerID, nil
}

func (s *externalStore) ListOwnedClients(_ context.Context, ownerID string, q ownership.SearchParams) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if ownerID == "" {
		return nil, nil
	}
	var ids []string
	for k, owner := range s.owners {
		id, ok := strings.CutPrefix(k, string(ownership.KindClient)+"/")
		if !ok || owner != ownerID {
			continue
		}
		if q.Query != "" && !strings.Contains(s.names[id], q.Query) {
			continue
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func (s *externalStore) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

var _ ownership.Store = (*externalStore)(nil)

// TestExternalOwnershipStore verifies the ownership seam: with a vendor store
// injected, the tower records resources there and enforces reach from it, while
// the tower's own owner_id columns are never consulted. Owner isolation must hold
// exactly as it does with the default store.
func TestExternalOwnershipStore(t *testing.T) {
	t.Parallel()
	const tokenA, tokenB = "owner-a-token", "owner-b-token"
	resolver := localResolver(t, map[string]auth.Principal{
		tokenA:           {OwnerID: "project-a", UserID: "a"},
		tokenB:           {OwnerID: "project-b", UserID: "b"},
		serverAdminToken: serverAdmin(),
	})
	store := newExternalStore()

	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{},
		tower.WithResolver(resolver), tower.WithOwnership(store))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// The exporting client has no listen address, so a server is what carries the bytes.
	startServerAgent(t, ctx, towerURL, serverAdminToken, "server")
	startExporter(t, ctx, towerURL, tokenA, "exporter-a", echoAddr, "")

	consumerA := connectSDK(t, ctx, molesdk.Options{
		TowerURL: towerURL, Token: tokenA,
		StateFile: filepath.Join(t.TempDir(), "consumer-a.json"),
	})
	defer consumerA.Close()
	tunnelID := waitForTunnel(t, ctx, consumerA, "echo")

	if store.callCount() == 0 {
		t.Fatal("tower never consulted the injected ownership store")
	}

	// The owner reaches its own tunnel through the external store.
	if _, err := consumerA.GetTunnel(ctx, tunnelID); err != nil {
		t.Fatalf("owner A GetTunnel: %v", err)
	}

	// A different owner must not, even though both rows live in the same tower
	// database with the same owner_id column semantics.
	consumerB := connectSDK(t, ctx, molesdk.Options{
		TowerURL: towerURL, Token: tokenB,
		StateFile: filepath.Join(t.TempDir(), "consumer-b.json"),
	})
	defer consumerB.Close()
	if _, err := consumerB.GetTunnel(ctx, tunnelID); err == nil {
		t.Fatal("owner B reached owner A's tunnel via the external store")
	} else if !strings.Contains(err.Error(), "404") {
		t.Fatalf("expected 404 for owner B, got: %v", err)
	}

	// Tunnel reach is gated by the same store.
	conn := dialTunnel(t, ctx, consumerA, tunnelID)
	defer conn.Close()
	roundTrip(t, conn, []byte("hello through external ownership"))
}
