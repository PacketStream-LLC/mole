package e2e

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/transport"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/molesdk"
)

// TestRelayedModeRoutesThroughServer checks the relayed path: the exporting client holds
// one outbound session to the server, the consumer dials the server, and the server opens
// a stream down the held session and bridges the two.
func TestRelayedModeRoutesThroughServer(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startServerAgent(t, ctx, towerURL, token, "server")
	startExporter(t, ctx, towerURL, token, "exporter", echoAddr, molesdk.ModeRelayed)

	consumer := connectSDK(t, ctx, molesdk.Options{
		TowerURL:  towerURL,
		Token:     token,
		StateFile: filepath.Join(t.TempDir(), "consumer.state.json"),
	})
	defer consumer.Close()

	tunnelID := waitForTunnel(t, ctx, consumer, "echo")

	// The server's RPC channel must be registered with the tower before a relayed broker
	// can pick it; dialTunnel retries to absorb that race.
	conn := dialTunnel(t, ctx, consumer, tunnelID)
	defer conn.Close()
	roundTrip(t, conn, []byte("hello over the server"))
}

// TestRelayedModeWildcardBindWithPublicIP binds every interface and states separately
// what consumers should dial, then checks bytes flow over the advertised address.
func TestRelayedModeWildcardBindWithPublicIP(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startExporter(t, ctx, towerURL, token, "exporter", echoAddr, molesdk.ModeRelayed)

	port := freePortNumber(t)
	startServerAgentCfg(t, ctx, config.ServerConfig{
		TowerURL:  towerURL,
		Token:     token,
		Name:      "server-wildcard",
		StateFile: filepath.Join(t.TempDir(), "server-wildcard.state.json"),
		WSListen:  ":" + port,
		// A bare host: the port comes from the bind.
		PublicIPOverride: "127.0.0.1",
	})

	consumer := connectSDK(t, ctx, molesdk.Options{
		TowerURL:  towerURL,
		Token:     token,
		StateFile: filepath.Join(t.TempDir(), "consumer.state.json"),
	})
	defer consumer.Close()

	tunnelID := waitForTunnel(t, ctx, consumer, "echo")
	conn := dialTunnel(t, ctx, consumer, tunnelID)
	defer conn.Close()
	roundTrip(t, conn, []byte("hello through a wildcard-bound server"))
}

// TestRelayedModeOverRawTCP carries the same relayed tunnel over raw TCP, which has no
// URL and no path, so it fails if a layer above the transport assumes websocket
// addressing.
func TestRelayedModeOverRawTCP(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startExporter(t, ctx, towerURL, token, "exporter", echoAddr, molesdk.ModeRelayed)

	// Only raw TCP is configured. An unset listen address closes that transport; WebRTC
	// needs no address, so it is turned off explicitly.
	tcpPort := freePortNumber(t)
	startServerAgentCfg(t, ctx, config.ServerConfig{
		TowerURL:         towerURL,
		Token:            token,
		Name:             "server-tcp",
		StateFile:        filepath.Join(t.TempDir(), "server-tcp.state.json"),
		TCPListen:        ":" + tcpPort,
		PublicIPOverride: "127.0.0.1",
		DisableWebRTC:    true,
	})

	waitFor(t, func() bool {
		list, _ := apiGet[protocol.ListServersResponse](t, ctx, towerURL, token, "/v1/servers")
		for _, s := range list.Servers {
			if s.Name != "server-tcp" {
				continue
			}
			// One endpoint, and it must be the TCP one.
			return len(s.Endpoints) == 1 && s.Endpoints[0].Transport == transport.NameTCP
		}
		return false
	}, "the server to advertise only its raw TCP endpoint")

	consumer := connectSDK(t, ctx, molesdk.Options{
		TowerURL:  towerURL,
		Token:     token,
		StateFile: filepath.Join(t.TempDir(), "consumer.state.json"),
	})
	defer consumer.Close()

	tunnelID := waitForTunnel(t, ctx, consumer, "echo")
	conn := dialTunnel(t, ctx, consumer, tunnelID)
	defer conn.Close()
	roundTrip(t, conn, []byte("hello over raw tcp, no path in sight"))
}

// TestRelayedModeOverWebRTC carries a relayed tunnel over WebRTC: ICE negotiated through
// the tower's signaling relay, bytes over an SCTP data channel. WebRTC is the only
// transport enabled so nothing can fall back to websocket.
func TestRelayedModeOverWebRTC(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startExporter(t, ctx, towerURL, token, "exporter", echoAddr, molesdk.ModeRelayed)

	startServerAgentCfg(t, ctx, config.ServerConfig{
		TowerURL:  towerURL,
		Token:     token,
		Name:      "server-webrtc",
		StateFile: filepath.Join(t.TempDir(), "server-webrtc.state.json"),
	})

	waitFor(t, func() bool {
		list, _ := apiGet[protocol.ListServersResponse](t, ctx, towerURL, token, "/v1/servers")
		for _, s := range list.Servers {
			if s.Name != "server-webrtc" {
				continue
			}
			return len(s.Endpoints) == 1 && s.Endpoints[0].Transport == transport.NameWebRTC
		}
		return false
	}, "the server to advertise only its webrtc endpoint")

	consumer := connectSDK(t, ctx, molesdk.Options{
		TowerURL:  towerURL,
		Token:     token,
		StateFile: filepath.Join(t.TempDir(), "consumer.state.json"),
	})
	defer consumer.Close()

	tunnelID := waitForTunnel(t, ctx, consumer, "echo")
	conn := dialTunnel(t, ctx, consumer, tunnelID)
	defer conn.Close()
	roundTrip(t, conn, []byte("hello over webrtc, negotiated through the tower"))
}

// TestRelayedModeWildcardBindDegradesToWebRTC checks that a wildcard bind with no public
// IP, which websocket and tcp refuse to advertise, still brings the server up on WebRTC
// alone.
func TestRelayedModeWildcardBindDegradesToWebRTC(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startServerAgentCfg(t, ctx, config.ServerConfig{
		TowerURL:  towerURL,
		Token:     token,
		Name:      "server-wildcard-only",
		StateFile: filepath.Join(t.TempDir(), "server-wildcard-only.state.json"),
		// A wildcard with no public IP override, so websocket drops out.
		WSListen: "0.0.0.0:0",
	})

	var endpoints []protocol.Endpoint
	waitFor(t, func() bool {
		list, _ := apiGet[protocol.ListServersResponse](t, ctx, towerURL, token, "/v1/servers")
		for _, s := range list.Servers {
			if s.Name == "server-wildcard-only" && len(s.Endpoints) > 0 {
				endpoints = s.Endpoints
				return true
			}
		}
		return false
	}, "the server to advertise a webrtc endpoint")

	if len(endpoints) != 1 {
		t.Fatalf("expected only the webrtc endpoint, got %v", endpoints)
	}
	if endpoints[0].Transport != transport.NameWebRTC {
		t.Errorf("advertised %q, want %q: the address-based transports cannot be "+
			"advertised from a wildcard bind", endpoints[0].Transport, transport.NameWebRTC)
	}
	// A loopback address would be reachable only from this host.
	for _, ep := range endpoints {
		if strings.Contains(ep.Address, "127.0.0.1") {
			t.Errorf("endpoint %v fell back to loopback", ep)
		}
	}
}

// TestNoServerMeansNoPath checks that with no server connected the broker reports no path
// to a tunnel: the exporter has no address of its own to fall back to.
func TestNoServerMeansNoPath(t *testing.T) {
	t.Parallel()
	consumer, tunnelID := setupSingleOwnerNoServer(t, context.Background(), molesdk.ModeRelayed)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if _, err := consumer.Dial(ctx, tunnelID); err == nil {
		t.Fatal("a dial should fail when no server is available")
	} else if !strings.Contains(err.Error(), "no server") {
		t.Fatalf("expected a 'no server' denial, got: %v", err)
	}
}

// TestForgedAttachIsRejected connects straight to the server's listener and tries to
// attach as an exporting client with no token and with a made-up one. Attaching requires
// a token the tower issued, because the server's address is public.
func TestForgedAttachIsRejected(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startServerAgent(t, ctx, towerURL, token, "server")

	// The websocket endpoint: the WebRTC one cannot be dialed without a signaling channel
	// through the tower.
	var endpoint protocol.Endpoint
	waitFor(t, func() bool {
		list, _ := apiGet[protocol.ListServersResponse](t, ctx, towerURL, token, "/v1/servers")
		for _, s := range list.Servers {
			if s.Name != "server" {
				continue
			}
			for _, ep := range s.Endpoints {
				if ep.Transport == transport.NameWebSocket {
					endpoint = ep
					return true
				}
			}
		}
		return false
	}, "the server to advertise its websocket listener")

	tr, err := transport.Get(endpoint.Transport)
	if err != nil {
		t.Fatalf("get transport %q: %v", endpoint.Transport, err)
	}

	for _, tc := range []struct{ name, attachToken string }{
		{"no token at all", ""},
		{"a made-up token", "not-a-token-the-tower-issued"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sess, err := tr.Dial(ctx, transport.DialConfig{Address: endpoint.Address})
			if err != nil {
				t.Fatalf("dial server: %v", err)
			}
			defer sess.Close()

			stream, err := sess.Open(ctx)
			if err != nil {
				t.Fatalf("open stream: %v", err)
			}
			defer stream.Close()

			if err := transport.WriteStreamHello(stream, protocol.StreamHello{
				Kind:        protocol.StreamKindAttach,
				AttachToken: tc.attachToken,
			}); err != nil {
				t.Fatalf("write attach hello: %v", err)
			}
			ack, err := transport.ReadStreamHelloAck(stream)
			if err != nil {
				// A closed connection is also a rejection.
				return
			}
			if ack.OK {
				t.Error("the server accepted an unauthorized attach: anything that can " +
					"reach it could impersonate an exporting client")
			}
		})
	}
}

// TestPeerToPeerCarriesBytesDirectly checks "direct" mode: with WebRTC enabled on both
// ends, ICE negotiates a path between two agents that listen on nothing. The tower relays
// only the ICE handshake.
func TestPeerToPeerCarriesBytesDirectly(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startServerAgent(t, ctx, towerURL, token, "server")
	startExporterP2P(t, ctx, towerURL, token, "exporter", echoAddr, molesdk.ModeDirect)

	consumer := connectSDK(t, ctx, molesdk.Options{
		TowerURL:  towerURL,
		Token:     token,
		StateFile: filepath.Join(t.TempDir(), "consumer.state.json"),
	})
	defer consumer.Close()

	tunnelID := waitForTunnel(t, ctx, consumer, "echo")
	conn := dialTunnel(t, ctx, consumer, tunnelID)
	defer conn.Close()
	roundTrip(t, conn, []byte("hello peer-to-peer, no server in the byte path"))

	// Success alone cannot tell peer-to-peer from a relayed fallback. A WebRTC data
	// channel reports the UDP address ICE selected, while a relayed session would ride a
	// TCP socket to the server, which has WebRTC off.
	if got := conn.LocalAddr().Network(); got != "udp" {
		t.Errorf("byte path ran over %q, want the ICE pair's \"udp\": the session fell back "+
			"to the server instead of negotiating peer-to-peer", got)
	}
}

// TestPeerToPeerFallsBackToRelayed checks that a "direct" tunnel on an exporter with the
// peer-to-peer path turned off still carries bytes, through the server.
func TestPeerToPeerFallsBackToRelayed(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// A websocket-only server: a session reaching the server over WebRTC would look the
	// same at the socket as a peer-to-peer one.
	wsPort := freePortNumber(t)
	startServerAgentCfg(t, ctx, config.ServerConfig{
		TowerURL:         towerURL,
		Token:            token,
		Name:             "server",
		StateFile:        filepath.Join(t.TempDir(), "server.state.json"),
		WSListen:         ":" + wsPort,
		PublicIPOverride: "127.0.0.1",
		DisableWebRTC:    true,
	})
	// Mode "direct", but the peer-to-peer path is off on this exporter.
	startExporterNoP2P(t, ctx, towerURL, token, "exporter", echoAddr, molesdk.ModeDirect)

	consumer := connectSDK(t, ctx, molesdk.Options{
		TowerURL:  towerURL,
		Token:     token,
		StateFile: filepath.Join(t.TempDir(), "consumer.state.json"),
	})
	defer consumer.Close()

	tunnelID := waitForTunnel(t, ctx, consumer, "echo")

	// The tunnel still reports the mode it asked for: falling back is per session.
	info, err := consumer.GetTunnel(ctx, tunnelID)
	if err != nil {
		t.Fatalf("get tunnel: %v", err)
	}
	if info.Mode != molesdk.ModeDirect {
		t.Errorf("tunnel mode = %q, want %q: the request should survive a fallback",
			info.Mode, molesdk.ModeDirect)
	}

	conn := dialTunnel(t, ctx, consumer, tunnelID)
	defer conn.Close()
	roundTrip(t, conn, []byte("peer-to-peer was unavailable, the server carried it anyway"))

	// The byte path must not be a WebRTC data channel.
	if got := conn.LocalAddr().Network(); got == transport.NameWebRTC {
		t.Errorf("byte path ran over %q, but this exporter never enabled the "+
			"peer-to-peer path, so the server should have carried it", got)
	}
}
