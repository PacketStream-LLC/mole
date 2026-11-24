package e2e

// One RPC socket per client id, and what happens to the loser.
//
// The tower reaches an agent by looking its id up in the hub, so two live sockets for one
// id would make "which one" depend on who connected last. The invariant is not the
// question -- what matters is the FAILURE MODE when it is about to be broken.
//
// It used to be silent: the newcomer replaced the entry, the displaced agent stayed
// connected believing it was reachable, and every tunnel it served went dark with nothing
// reporting a problem. This pins that the displaced socket is now closed, so the agent
// observes the drop and can act on it.
//
// The collision this used to happen through -- a consumer command borrowing the daemon's
// id -- is fixed at the source; see e2e_consumer_identity_test.go. This covers the case
// that remains genuinely possible: a duplicated state file, i.e. two processes both
// believing they are the same client.

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/molesdk"
)

// A second agent presenting the same client id displaces the first, and the first is
// told rather than left to believe it is still reachable.
func TestASecondSocketForOneClientIDDisplacesTheFirstVisibly(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Register once so the id exists, then connect twice AS that id -- what a copied
	// state file produces.
	stateFile := filepath.Join(t.TempDir(), "client.state.json")
	runClientOnce(t, ctx, config.ClientConfig{
		TowerURL:  towerURL,
		Token:     token,
		Name:      "shared-identity",
		StateFile: stateFile,
	})
	clientID := clientIDFromState(t, stateFile)

	first := connectSDK(t, ctx, molesdk.Options{
		TowerURL: towerURL, Token: token, StateFile: stateFile,
	})
	t.Cleanup(func() { _ = first.Close() })
	if first.ID() != clientID {
		t.Fatalf("first agent registered as %s, want the persisted %s", first.ID(), clientID)
	}
	// The hello is what registers a socket in the hub, and Connect returns once it has
	// been SENT. Waiting until the tower has processed it is what makes the second
	// connection below a genuine displacement rather than a race that could arrive first.
	waitForConnectedClient(t, ctx, towerURL, token, clientID)

	second := connectSDK(t, ctx, molesdk.Options{
		TowerURL: towerURL, Token: token, StateFile: stateFile,
	})
	t.Cleanup(func() { _ = second.Close() })
	if second.ID() != clientID {
		t.Fatalf("second agent registered as %s, want the same %s", second.ID(), clientID)
	}

	// The displaced socket is dropped, so the first agent can see it happened. A short
	// wait is needed only because the drop travels back over the websocket; this lands
	// in milliseconds when it works, and not at all when it does not.
	select {
	case <-first.Closed():
	case <-time.After(10 * time.Second):
		t.Fatal("the displaced agent's connection stayed open; it believes it is reachable " +
			"while the tower can no longer reach it, and nothing reports the problem")
	}

	// And the survivor is the one that is actually usable, rather than both being left
	// in a state where neither can be relied on.
	if _, err := second.ListTunnels(ctx, ""); err != nil {
		t.Fatalf("the surviving agent cannot use its connection: %v", err)
	}
}

// Deleting a client drops the socket of the agent connected as it.
//
// The tower has always intended this -- an agent must not keep operating on an identity
// that no longer exists -- and it goes through the same disconnect the displacement above
// does. It was silently ineffective for the same reason, so it is pinned here: nothing
// else notices, because a deleted client's agent looks idle either way.
func TestDeletingAClientDropsItsConnection(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	stateFile := filepath.Join(t.TempDir(), "client.state.json")
	runClientOnce(t, ctx, config.ClientConfig{
		TowerURL:  towerURL,
		Token:     token,
		Name:      "doomed",
		StateFile: stateFile,
	})
	clientID := clientIDFromState(t, stateFile)

	agent := connectSDK(t, ctx, molesdk.Options{
		TowerURL: towerURL, Token: token, StateFile: stateFile,
	})
	t.Cleanup(func() { _ = agent.Close() })

	// Deleting before the tower has the socket registered would find nothing to
	// disconnect and pass for the wrong reason.
	waitForConnectedClient(t, ctx, towerURL, token, clientID)

	if got := apiDelete(t, ctx, towerURL, token, "/v1/clients/"+clientID); got != http.StatusNoContent {
		t.Fatalf("delete client: status %d, want 204", got)
	}

	select {
	case <-agent.Closed():
	case <-time.After(10 * time.Second):
		t.Fatal("the deleted client's agent is still connected; it goes on operating as an " +
			"identity the tower no longer holds")
	}
}

// waitForConnectedClient waits until the tower reports a client's RPC socket as
// registered, which is later than the agent's Connect returning.
func waitForConnectedClient(t *testing.T, ctx context.Context, towerURL, token, clientID string) {
	t.Helper()
	waitFor(t, func() bool {
		list, _ := apiGet[protocol.ListClientsResponse](t, ctx, towerURL, token, "/v1/clients")
		for _, c := range list.Clients {
			if c.ID == clientID && c.Connected {
				return true
			}
		}
		return false
	}, "the tower to register the agent's connection")
}
