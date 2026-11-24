package e2e

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/molesdk"
)

// A consumer that cannot reach the transport the tower picks falls back to the
// server's other endpoints. On dev a consumer behind NAT was handed WebRTC to a server
// in a pod, the data channel never opened, and every connection failed although the
// server's websocket was right there.
//
// Here the server's TCP endpoint, which a consumer prefers over websocket, names
// a host that cannot resolve; only the websocket one is reachable.
func TestConsumerFallsBackToAnotherEndpointOfTheServer(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	wsPort := freePortNumber(t)
	startServerAgentCfg(t, ctx, config.ServerConfig{
		TowerURL:         towerURL,
		Token:            token,
		Name:             "server",
		StateFile:        filepath.Join(t.TempDir(), "server.state.json"),
		WSListen:         "127.0.0.1:" + wsPort,
		WSAdvertiseURL:   "ws://127.0.0.1:" + wsPort + "/data",
		TCPListen:        "127.0.0.1:0",
		PublicIPOverride: "unreachable.invalid",
		DisableWebRTC:    true,
	})
	startExporter(t, ctx, towerURL, token, "exporter", echoAddr, molesdk.ModeRelayed)

	consumer := connectSDK(t, ctx, molesdk.Options{
		TowerURL:  towerURL,
		Token:     token,
		StateFile: filepath.Join(t.TempDir(), "consumer.state.json"),
	})
	t.Cleanup(func() { _ = consumer.Close() })
	tunnelID := waitForTunnel(t, ctx, consumer, "echo")

	conn := dialTunnel(t, ctx, consumer, tunnelID)
	defer conn.Close()
	roundTrip(t, conn, []byte("over the fallback"))
}
