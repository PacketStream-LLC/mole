package e2e

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/transport"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/molesdk"
)

// TestMeshOverWebRTCUsesThePeerBind forwards a session from one server to another
// over WebRTC with both servers' peer side bound to loopback only, and expects it to
// carry bytes.
//
// It proves a bound peer side still connects end to end, not which addresses were
// used: a host may route loopback to its other addresses, so a wrongly chosen side can
// connect too. Which side a peer gets is pinned by TestWebRTCBindsByPeerRole and
// TestOpenPassesBothWebRTCBinds.
func TestMeshOverWebRTCUsesThePeerBind(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	loopbackPeers := config.ServerWebRTCConfig{Peer: config.WebRTCPeerConfig{Bind: []string{"127.0.0.1"}}}

	// B speaks only WebRTC and holds the exporter.
	startServerAgentCfg(t, ctx, config.ServerConfig{
		TowerURL:  towerURL,
		Token:     token,
		Name:      "server-b",
		StateFile: filepath.Join(t.TempDir(), "server-b.state.json"),
		WebRTC:    loopbackPeers,
	})
	waitForServerTransports(t, ctx, towerURL, token, "server-b", transport.NameWebRTC)
	startExporter(t, ctx, towerURL, token, "exporter", echoAddr, molesdk.ModeRelayed)

	pinner := connectSDK(t, ctx, molesdk.Options{
		TowerURL:  towerURL,
		Token:     token,
		StateFile: filepath.Join(t.TempDir(), "pinner.state.json"),
	})
	defer pinner.Close()
	tunnelID := waitForTunnel(t, ctx, pinner, "echo")
	pin := dialTunnel(t, ctx, pinner, tunnelID)
	roundTrip(t, pin, []byte("pin the exporter to server b"))
	_ = pin.Close()

	// A speaks only websocket to clients (its WebRTC is for servers), so a
	// websocket-only consumer enters there and has to be forwarded to B -- over WebRTC,
	// the only transport B has.
	startServerAgentCfg(t, ctx, config.ServerConfig{
		TowerURL:         towerURL,
		Token:            token,
		Name:             "server-a",
		StateFile:        filepath.Join(t.TempDir(), "server-a.state.json"),
		WSListen:         ":" + freePortNumber(t),
		PublicIPOverride: "127.0.0.1",
		WebRTC: config.ServerWebRTCConfig{
			Peer:   loopbackPeers.Peer,
			Client: config.WebRTCClientConfig{Disable: true},
		},
	})
	waitForServerTransports(t, ctx, towerURL, token, "server-a", transport.NameWebRTC, transport.NameWebSocket)

	consumer := connectSDK(t, ctx, molesdk.Options{
		TowerURL:       towerURL,
		Token:          token,
		StateFile:      filepath.Join(t.TempDir(), "consumer.state.json"),
		DialTransports: []string{transport.NameWebSocket},
	})
	defer consumer.Close()
	conn := dialTunnel(t, ctx, consumer, tunnelID)
	defer conn.Close()
	roundTrip(t, conn, []byte("consumer -> server a -(webrtc, loopback)-> server b -> exporter"))
}

// TestServersCanCloseClientFacingWebRTC runs two servers that keep WebRTC for each
// other only.
//
// A client is never handed their WebRTC endpoint: the exporter and a consumer that
// prefers WebRTC both land on TCP. A websocket-only consumer entering at A still
// reaches the exporter on B, forwarded between the servers.
func TestServersCanCloseClientFacingWebRTC(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	peersOnly := config.ServerWebRTCConfig{Client: config.WebRTCClientConfig{Disable: true}}

	tcpPort := freePortNumber(t)
	startServerAgentCfg(t, ctx, config.ServerConfig{
		TowerURL:         towerURL,
		Token:            token,
		Name:             "server-b",
		StateFile:        filepath.Join(t.TempDir(), "server-b.state.json"),
		TCPListen:        ":" + tcpPort,
		PublicIPOverride: "127.0.0.1",
		WebRTC:           peersOnly,
	})
	waitForServerTransports(t, ctx, towerURL, token, "server-b", transport.NameWebRTC, transport.NameTCP)
	if ep := serverEndpoint(t, ctx, towerURL, token, "server-b", transport.NameWebRTC); ep.Audience != protocol.RoleServer {
		t.Fatalf("server-b advertises webrtc for %q, want servers only", ep.Audience)
	}
	startExporter(t, ctx, towerURL, token, "exporter", echoAddr, molesdk.ModeRelayed)

	// This consumer can dial WebRTC and prefers it, so landing on TCP means it was
	// never offered B's WebRTC endpoint.
	onB := connectSDK(t, ctx, molesdk.Options{
		TowerURL:  towerURL,
		Token:     token,
		StateFile: filepath.Join(t.TempDir(), "consumer-any.state.json"),
	})
	defer onB.Close()
	tunnelID := waitForTunnel(t, ctx, onB, "echo")
	direct := dialTunnel(t, ctx, onB, tunnelID)
	roundTrip(t, direct, []byte("a client comes in over tcp"))
	if got := portOf(t, direct.RemoteAddr().String()); got != tcpPort {
		t.Fatalf("the consumer reached server-b at %s, want its tcp port %s", direct.RemoteAddr(), tcpPort)
	}
	_ = direct.Close()

	startServerAgentCfg(t, ctx, config.ServerConfig{
		TowerURL:         towerURL,
		Token:            token,
		Name:             "server-a",
		StateFile:        filepath.Join(t.TempDir(), "server-a.state.json"),
		WSListen:         ":" + freePortNumber(t),
		PublicIPOverride: "127.0.0.1",
		WebRTC:           peersOnly,
	})
	waitForServerTransports(t, ctx, towerURL, token, "server-a", transport.NameWebRTC, transport.NameWebSocket)

	consumer := connectSDK(t, ctx, molesdk.Options{
		TowerURL:       towerURL,
		Token:          token,
		StateFile:      filepath.Join(t.TempDir(), "consumer-ws.state.json"),
		DialTransports: []string{transport.NameWebSocket},
	})
	defer consumer.Close()
	conn := dialTunnel(t, ctx, consumer, tunnelID)
	defer conn.Close()
	roundTrip(t, conn, []byte("consumer -> server a -> server b -> exporter"))
}
