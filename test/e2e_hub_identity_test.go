package e2e

// The tower keeps one RPC socket per client id. When a second agent connects as the same
// id (a duplicated state file), the displaced socket must be closed so that agent sees
// the drop.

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

func TestASecondSocketForOneClientIDDisplacesTheFirstVisibly(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Register once so the id exists, then connect twice as that id.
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
	// Connect returns once the hello is sent. Wait until the tower has registered the
	// socket, so the second connection displaces it instead of racing it.
	waitForConnectedClient(t, ctx, towerURL, token, clientID)

	second := connectSDK(t, ctx, molesdk.Options{
		TowerURL: towerURL, Token: token, StateFile: stateFile,
	})
	t.Cleanup(func() { _ = second.Close() })
	if second.ID() != clientID {
		t.Fatalf("second agent registered as %s, want the same %s", second.ID(), clientID)
	}

	// The drop travels back over the websocket, hence the short wait.
	select {
	case <-first.Closed():
	case <-time.After(10 * time.Second):
		t.Fatal("the displaced agent's connection stayed open; it believes it is reachable " +
			"while the tower can no longer reach it, and nothing reports the problem")
	}

	// The survivor is usable.
	if _, err := second.ListTunnels(ctx, ""); err != nil {
		t.Fatalf("the surviving agent cannot use its connection: %v", err)
	}
}

// Deleting a client drops the socket of the agent connected as it.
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
	// disconnect.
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
