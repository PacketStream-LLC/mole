package e2e

import (
	"context"
	"testing"
	"time"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/towerclient"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
)

// A tunnel added after a client registers but before its RPC opens has no socket to be
// pushed down, so the tower sends the assignment again on hello.
func TestClientLearnsATunnelAddedBeforeItsRPCOpens(t *testing.T) {
	const token = "test-token"
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})
	rest := towerclient.NewREST(towerURL, auth.BearerAuthorizer(token))

	registered, err := rest.RegisterClient(ctx, protocol.RegisterClientRequest{Name: "late"})
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	tun, err := rest.CreateTunnel(ctx, protocol.CreateTunnelRequest{
		ClientID: registered.ID, Name: "web", Target: "127.0.0.1:1",
	})
	if err != nil {
		t.Fatalf("create tunnel: %v", err)
	}

	got := make(chan protocol.AssignmentPayload, 1)
	h := towerclient.Handlers{}
	towerclient.On(h, protocol.MsgAssignment, func(a protocol.AssignmentPayload) { got <- a })
	rpc, err := towerclient.DialRPC(ctx, towerURL, protocol.RoleClient, registered.ID,
		auth.BearerAuthorizer(token), towerclient.HelloInfo{}, h)
	if err != nil {
		t.Fatalf("dial rpc: %v", err)
	}
	defer rpc.Close()

	select {
	case a := <-got:
		if len(a.Tunnels) != 1 || a.Tunnels[0].ID != tun.ID {
			t.Fatalf("assignment = %+v, want tunnel %s", a.Tunnels, tun.ID)
		}
	case <-ctx.Done():
		t.Fatal("no assignment after hello")
	}
}
