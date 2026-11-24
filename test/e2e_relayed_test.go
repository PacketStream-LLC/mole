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

// TestRelayedModeRoutesThroughServer verifies the always-available path: the exporting
// client holds one outbound session to the server, the consumer dials the server, and
// the server opens a stream back DOWN the held session and bridges the two.
//
// The tower brokers the server's endpoint, because that is the only address in play --
// the exporting client has none.
func TestRelayedModeRoutesThroughServer(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// The server is the only listener; the exporting client dials it and holds the
	// session, listening on nothing itself.
	startServerAgent(t, ctx, towerURL, token, "server")
	startExporter(t, ctx, towerURL, token, "exporter", echoAddr, molesdk.ModeRelayed)

	consumer := connectSDK(t, ctx, molesdk.Options{
		TowerURL:  towerURL,
		Token:     token,
		StateFile: filepath.Join(t.TempDir(), "consumer.state.json"),
	})
	defer consumer.Close()

	tunnelID := waitForTunnel(t, ctx, consumer, "echo")

	// The server's RPC channel must be registered with the tower before a
	// relayed broker can pick it; dialTunnel retries to absorb that race.
	conn := dialTunnel(t, ctx, consumer, tunnelID)
	defer conn.Close()
	roundTrip(t, conn, []byte("hello over the server"))
}

// TestRelayedModeWildcardBindWithPublicIP covers the normal server deployment: bind
// every interface, and state separately what consumers should dial. This asserts
// bytes actually flow over the advertised address rather than the bound one.
func TestRelayedModeWildcardBindWithPublicIP(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startExporter(t, ctx, towerURL, token, "exporter", echoAddr, molesdk.ModeRelayed)

	// Bind the wildcard on a fixed port, then state the public host explicitly. In a
	// real deployment that would be the routable address; here it has to be dialable
	// from the test process, and the point is that it is stated rather than guessed
	// from the bind.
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

// TestRelayedModeOverRawTCP proves the transport abstraction is real: the same
// relayed tunnel carries bytes over raw TCP instead of websocket, negotiated by the
// tower, with nothing above the transport aware of the difference.
//
// Raw TCP has no URL and no path, so if any layer above the transport still assumed
// websocket addressing, this would fail.
func TestRelayedModeOverRawTCP(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startExporter(t, ctx, towerURL, token, "exporter", echoAddr, molesdk.ModeRelayed)

	// Configure ONLY raw TCP, so the session has no choice but to run over it. Leaving
	// a listen address unset closes that transport, but WebRTC needs no address and is
	// therefore open unless it is turned off.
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
			// Exactly one endpoint, and it must be the TCP one.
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

// TestRelayedModeOverWebRTC carries a relayed tunnel over WebRTC end to end: ICE
// negotiated through the tower's signaling relay, bytes over an SCTP data channel.
//
// WebRTC is enabled exclusively so nothing can quietly fall back to websocket. It also
// binds no port and is given no public IP, which is the point -- an agent that cannot
// accept an inbound connection is exactly what this transport is for.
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

// TestRelayedModeWildcardBindDegradesToWebRTC covers what happens when the
// address-based transports cannot be advertised.
//
// A wildcard bind with no public IP is undiscoverable, so websocket and tcp both
// refuse rather than advertise a loopback address no remote peer could use. WebRTC
// binds nothing -- it is reached by signaling -- so the server still comes up on WebRTC
// alone. Degrading to a transport that works beats refusing to start, and the failure
// is still visible: the address-based transports are absent rather than wrong.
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
		// A wildcard with no public IP override: websocket cannot advertise anything a
		// remote peer could dial, so it drops out.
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
	// Crucially nothing advertised loopback, which would be reachable only from this
	// host and would fail for every real consumer.
	for _, ep := range endpoints {
		if strings.Contains(ep.Address, "127.0.0.1") {
			t.Errorf("endpoint %v fell back to loopback", ep)
		}
	}
}

// TestNoServerMeansNoPath verifies that with no server connected there is no path
// to a tunnel at all, and the broker says so rather than inventing one.
//
// This is stricter than it used to be. Previously a tunnel could be dialed "directly"
// at the exporting client's advertised address, so a missing server only affected
// relayed tunnels. Now the exporter has no address to fall back to: without a server to
// hold its session, nothing can reach it.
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

// TestForgedAttachIsRejected pins the authorization on the new reverse path.
//
// A server's address is public -- it is the one component with a routable address -- so
// anything that can reach it could otherwise claim to be an exporting client and start
// receiving that client's consumers. Attaching therefore requires a token the TOWER
// issued, and the server takes the client id from the tower's message rather than from
// the attacher. This connects straight to the server's listener and tries to attach with
// no token and with a made-up one.
func TestForgedAttachIsRejected(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startServerAgent(t, ctx, towerURL, token, "server")

	// Find the server's websocket listener the way any peer would.
	//
	// Specifically the websocket one: a server advertises WebRTC too, and that endpoint
	// cannot be dialed without a signaling channel through the tower -- which is exactly
	// what this test does not have, since it is impersonating an exporter rather than
	// being one.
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
				// A closed connection is also a rejection, and an acceptable one.
				return
			}
			if ack.OK {
				t.Error("the server accepted an unauthorized attach: anything that can " +
					"reach it could impersonate an exporting client")
			}
		})
	}
}

// TestPeerToPeerCarriesBytesDirectly proves the "direct" mode is real: with WebRTC
// enabled on both ends, ICE negotiates a path between two agents that BOTH listen on
// nothing, and the bytes flow over it.
//
// Neither peer has an address here. The server exists only because the exporter attaches
// to one, and the tower relays only the ICE handshake -- once the data channel is up,
// neither is in the byte path.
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

	// Prove it really went peer-to-peer rather than quietly falling back. Every
	// transport presents the same Session semantics, so success alone cannot tell the
	// two apart -- but the underlying connection can: a WebRTC data channel reports the
	// UDP address ICE selected, whereas the server here has WebRTC off, so a relayed
	// session would ride a TCP socket to it.
	if got := conn.LocalAddr().Network(); got != "udp" {
		t.Errorf("byte path ran over %q, want the ICE pair's \"udp\": the session fell back "+
			"to the server instead of negotiating peer-to-peer", got)
	}
}

// TestPeerToPeerFallsBackToRelayed is the fallback contract: a tunnel asking for
// peer-to-peer on an agent where WebRTC cannot negotiate must still carry bytes.
//
// The exporting client turns the peer-to-peer path OFF, so it never answers such an
// offer. The tunnel still requests "direct" mode. A tunnel that connects beats one that
// would have been faster, so the session has to end up on the server rather than
// failing -- and the bytes must actually flow.
func TestPeerToPeerFallsBackToRelayed(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// A websocket-only server, so "carried by the server" is observable: with WebRTC
	// open the server would offer it too, and a session reaching the server over a
	// WebRTC data channel is indistinguishable at the socket from a peer-to-peer one.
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
	// Mode "direct" (peer-to-peer requested) but the path is turned off on this
	// exporter, so ICE can never negotiate.
	startExporterNoP2P(t, ctx, towerURL, token, "exporter", echoAddr, molesdk.ModeDirect)

	consumer := connectSDK(t, ctx, molesdk.Options{
		TowerURL:  towerURL,
		Token:     token,
		StateFile: filepath.Join(t.TempDir(), "consumer.state.json"),
	})
	defer consumer.Close()

	tunnelID := waitForTunnel(t, ctx, consumer, "echo")

	// The tunnel still reports the mode it asked for: falling back is a per-session
	// decision, not a rewrite of the tunnel's configuration.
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

	// And it really did fall back, rather than a peer-to-peer path coming up after all:
	// the byte path must NOT be a WebRTC data channel.
	if got := conn.LocalAddr().Network(); got == transport.NameWebRTC {
		t.Errorf("byte path ran over %q, but this exporter never enabled the "+
			"peer-to-peer path, so the server should have carried it", got)
	}
}
