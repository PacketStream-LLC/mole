package e2e

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/towerclient"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/molesdk"
	"github.com/gorilla/websocket"
)

func TestHelloAcknowledgesCurrentProtocol(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	c, err := molesdk.Connect(ctx, molesdk.Options{TowerURL: towerURL, Token: token})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer c.Close()
}

func TestTowerRejectsUnsupportedProtocolVersion(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	rest := towerclient.NewREST(towerURL, auth.BearerAuthorizer(token))
	reg, err := rest.RegisterClient(ctx, protocol.RegisterClientRequest{Name: "legacy"})
	if err != nil {
		t.Fatalf("register: %v", err)
	}

	for _, version := range []int{0, protocol.ProtocolVersion + 1} {
		header := http.Header{"Authorization": {"Bearer " + token}}
		wsURL := "ws" + strings.TrimPrefix(towerURL, "http") + "/v1/clients/" + reg.ID + "/rpc"
		ws, _, err := websocket.DefaultDialer.DialContext(ctx, wsURL, header)
		if err != nil {
			t.Fatalf("dial rpc: %v", err)
		}
		payload, _ := json.Marshal(protocol.HelloPayload{Role: protocol.RoleClient, ID: reg.ID, ProtocolVersion: version})
		if err := ws.WriteJSON(protocol.Envelope{Type: protocol.MsgHello, ID: "hello-1", Payload: payload}); err != nil {
			t.Fatalf("send hello: %v", err)
		}
		_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
		var reply protocol.Envelope
		if err := ws.ReadJSON(&reply); err != nil {
			t.Fatalf("version %d: read reply: %v", version, err)
		}
		if reply.Type != protocol.MsgError || reply.ID != "hello-1" {
			t.Fatalf("version %d: got %s (id %q), want a correlated error", version, reply.Type, reply.ID)
		}
		if _, _, err := ws.ReadMessage(); err == nil {
			t.Fatalf("version %d: tower kept the socket open after rejecting the hello", version)
		}
		_ = ws.Close()
	}
}

func TestStaleStoredIdentityRecovers(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	stateFile := filepath.Join(t.TempDir(), "agent.state.json")
	if err := config.SaveState(stateFile, config.AgentState{ID: "00000000-0000-0000-0000-000000000000"}); err != nil {
		t.Fatalf("seed state: %v", err)
	}
	c, err := molesdk.Connect(ctx, molesdk.Options{TowerURL: towerURL, Token: token, StateFile: stateFile})
	if err != nil {
		t.Fatalf("connect with a stale id: %v", err)
	}
	defer c.Close()

	st, err := config.LoadState(stateFile)
	if err != nil {
		t.Fatalf("load state: %v", err)
	}
	if st.ID != c.ID() || st.ID == "00000000-0000-0000-0000-000000000000" {
		t.Fatalf("state holds %q, want the freshly issued %q", st.ID, c.ID())
	}
}
