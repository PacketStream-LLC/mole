package e2e

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/PacketStream-LLC/mole/internal/agent"
	"github.com/PacketStream-LLC/mole/internal/client"
	"github.com/PacketStream-LLC/mole/internal/server"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/molesdk"
	"github.com/PacketStream-LLC/mole/pkg/tower"
)

// A tower restarting for a deploy drops every client at once. An exporting client
// reconnects under its own identity and keeps its tunnel reachable, and a consumer that
// was connected before rejoins and dials again; on dev both used to stay down until
// restarted by hand, the daemon by exiting and the consumer on a dead connection.
func TestClientsCarryOnAfterTheTowerRestarts(t *testing.T) {
	const token = "test-token"
	addr := freePort(t)
	cfg := config.TowerConfig{
		Listen:         addr,
		Database:       filepath.Join(t.TempDir(), "tower.db"),
		BootstrapToken: token,
		ServerGrace:    config.Duration(time.Minute),
	}
	startAt := func() *tower.Server {
		srv, err := tower.New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		go func() { _ = srv.Listen() }()
		waitReachable(t, addr)
		return srv
	}
	first := startAt()
	towerURL := "http://" + addr
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		_ = server.New(config.ServerConfig{
			TowerURL: towerURL, Token: token, Name: "server", Ephemeral: true,
			WSListen: "127.0.0.1:0", DisableWebRTC: true,
		}).Run(ctx)
	}()

	echoAddr := startEchoServer(t)
	exporterCfg := config.ClientConfig{
		TowerURL:      towerURL,
		Token:         token,
		Name:          "exporter",
		StateFile:     filepath.Join(t.TempDir(), "exporter.state.json"),
		DisableWebRTC: true,
	}
	provisionTunnel(t, ctx, exporterCfg, auth.BearerAuthorizer(token), "echo", echoAddr, molesdk.ModeRelayed)
	exited := make(chan error, 1)
	go func() { exited <- client.New(exporterCfg).Run(ctx) }()

	consumer := connectSDK(t, ctx, molesdk.Options{
		TowerURL:  towerURL,
		Token:     token,
		StateFile: filepath.Join(t.TempDir(), "consumer.state.json"),
	})
	t.Cleanup(func() { _ = consumer.Close() })
	tunnelID := waitForTunnel(t, ctx, consumer, "echo")
	before := dialTunnel(t, ctx, consumer, tunnelID)
	roundTrip(t, before, []byte("before the restart"))
	_ = before.Close()

	if err := first.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	second := startAt()
	defer func() { _ = second.Shutdown(context.Background()) }()

	select {
	case <-consumer.Closed():
	case <-time.After(10 * time.Second):
		t.Fatal("the consumer did not notice the tower going away")
	}
	rejoinCtx, cancelRejoin := context.WithTimeout(ctx, 20*time.Second)
	defer cancelRejoin()
	if err := consumer.Rejoin(rejoinCtx); err != nil {
		t.Fatalf("consumer rejoin: %v", err)
	}

	var after net.Conn
	waitFor(t, func() bool {
		conn, err := consumer.Dial(ctx, tunnelID)
		if err != nil {
			return false
		}
		after = conn
		return true
	}, "the tunnel to be reachable through the restarted tower")
	defer after.Close()
	roundTrip(t, after, []byte("after the restart"))

	select {
	case err := <-exited:
		t.Fatalf("the exporting client exited instead of reconnecting: %v", err)
	default:
	}
}

// Deleting a client still stops it. Its connection drops as on a restart, but the tower
// refuses its id on the way back in, so it does not carry on as a deleted identity.
func TestDeletedClientStopsInsteadOfReconnecting(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := config.ClientConfig{
		TowerURL:      towerURL,
		Token:         token,
		Name:          "doomed",
		StateFile:     filepath.Join(t.TempDir(), "doomed.state.json"),
		DisableWebRTC: true,
	}
	exited := make(chan error, 1)
	go func() { exited <- client.New(cfg).Run(ctx) }()

	var id string
	waitFor(t, func() bool {
		st, err := config.LoadState(cfg.StateFile)
		id = st.ID
		return err == nil && id != ""
	}, "the client to register")
	waitFor(t, func() bool { return listedClient(t, ctx, towerURL, token, id).Connected }, "the client to connect")

	if status := apiDelete(t, ctx, towerURL, token, "/v1/clients/"+id); status != 204 {
		t.Fatalf("DELETE client: status %d", status)
	}
	select {
	case err := <-exited:
		if !errors.Is(err, agent.ErrForgotten) {
			t.Fatalf("the client stopped with %v, want it told it was forgotten", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a deleted client kept running")
	}
}
