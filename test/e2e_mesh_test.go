package e2e

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/server"
	"github.com/PacketStream-LLC/mole/internal/transport"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/molesdk"
)

// TestMeshReachesATunnelExportedThroughAnotherServer is the mesh: a consumer brokered
// to server A reaches a tunnel whose exporting client holds its session to server B,
// with A forwarding and the bytes really crossing both servers.
//
// The topology is what makes this provable rather than merely plausible, so it is worth
// stating plainly:
//
//   - Server B listens on RAW TCP only.
//   - Server A listens on WEBSOCKET only.
//   - The exporting client attaches to B, because B is the only server that exists when
//     it starts.
//   - The consumer is restricted to dialing WEBSOCKET only, so it CANNOT dial B at all.
//
// The test then asserts, in order: that this consumer has no path while B is the only
// server (a single-hop design's whole answer, and it fails here), and that adding A
// gives it one. A single-hop implementation cannot pass the second assertion after
// passing the first, because there is no transport the consumer and B share.
func TestMeshReachesATunnelExportedThroughAnotherServer(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 1. Server B, raw TCP only. Leaving a listen address unset closes that transport;
	// WebRTC needs no address, so it is turned off explicitly. The topology is the whole
	// proof here -- each server must offer exactly one transport, or the consumer could
	// reach B directly and nothing would be forwarded.
	tcpPort := freePortNumber(t)
	startServerAgentCfg(t, ctx, config.ServerConfig{
		TowerURL:         towerURL,
		Token:            token,
		Name:             "server-b",
		StateFile:        filepath.Join(t.TempDir(), "server-b.state.json"),
		TCPListen:        ":" + tcpPort,
		PublicIPOverride: "127.0.0.1",
		DisableWebRTC:    true,
	})
	waitForServerTransports(t, ctx, towerURL, token, "server-b", transport.NameTCP)

	// 2. The exporting client. B is the only server that exists, so B is what it
	// attaches to and holds its session to for the rest of the test.
	startExporter(t, ctx, towerURL, token, "exporter", echoAddr, molesdk.ModeRelayed)

	// 3. Prove the exporter really is attached to B, using a consumer that CAN dial
	// TCP. This is the ordinary single-hop path, and it is the setup step that pins
	// where the exporter's held session lives.
	onB := connectSDK(t, ctx, molesdk.Options{
		TowerURL:  towerURL,
		Token:     token,
		StateFile: filepath.Join(t.TempDir(), "consumer-tcp.state.json"),
	})
	defer onB.Close()
	tunnelID := waitForTunnel(t, ctx, onB, "echo")
	direct := dialTunnel(t, ctx, onB, tunnelID)
	roundTrip(t, direct, []byte("single hop, straight through the exporter's own server"))
	// B is the only server, so B serving this consumer means B holds the exporter's
	// session. That is the premise the rest of the test rests on.
	if got := portOf(t, direct.RemoteAddr().String()); got != tcpPort {
		t.Fatalf("the single-hop session went to port %s, want server-b's %s", got, tcpPort)
	}
	_ = direct.Close()

	// 4. A consumer that can only dial WEBSOCKET. B speaks only TCP, so there is no
	// transport these two share and no path at all right now.
	//
	// This assertion is the load-bearing one. It is what makes the success below
	// impossible to explain with a single hop.
	consumer := connectSDK(t, ctx, molesdk.Options{
		TowerURL:       towerURL,
		Token:          token,
		StateFile:      filepath.Join(t.TempDir(), "consumer-ws.state.json"),
		DialTransports: []string{transport.NameWebSocket},
	})
	defer consumer.Close()

	noPathCtx, noPathCancel := context.WithTimeout(ctx, 5*time.Second)
	defer noPathCancel()
	if _, err := consumer.Dial(noPathCtx, tunnelID); err == nil {
		t.Fatal("a websocket-only consumer reached a TCP-only server: the topology this " +
			"test depends on does not hold, so a mesh hop would not be proven below")
	} else if !strings.Contains(err.Error(), "no server") {
		t.Fatalf("expected a 'no server' denial while only server-b exists, got: %v", err)
	}

	// 5. Server A, websocket only. It shares websocket with the consumer and TCP with
	// server B, so it is the only thing that can join the two.
	wsPort := freePortNumber(t)
	startServerAgentCfg(t, ctx, config.ServerConfig{
		TowerURL:         towerURL,
		Token:            token,
		Name:             "server-a",
		StateFile:        filepath.Join(t.TempDir(), "server-a.state.json"),
		WSListen:         ":" + wsPort,
		PublicIPOverride: "127.0.0.1",
		DisableWebRTC:    true,
	})
	waitForServerTransports(t, ctx, towerURL, token, "server-a", transport.NameWebSocket)
	wsEndpoint := serverEndpoint(t, ctx, towerURL, token, "server-a", transport.NameWebSocket)

	// 6. The same consumer now reaches the tunnel, and the bytes flow.
	conn := dialTunnel(t, ctx, consumer, tunnelID)
	defer conn.Close()
	roundTrip(t, conn, []byte("hello across the mesh: consumer -> server a -> server b -> exporter"))

	// 7. And it entered through A rather than B, so the bytes crossed two servers.
	//
	// Success alone already implies it -- the exporter's held session is on B, and this
	// consumer provably cannot reach B -- but the socket says so directly: the port the
	// consumer is connected to is A's advertised websocket port, not B's TCP port.
	remotePort := portOf(t, conn.RemoteAddr().String())
	if want := portOf(t, wsEndpoint.Address); remotePort != want {
		t.Errorf("the consumer's session is to port %s, but server-a advertises %s (%s): "+
			"it did not enter through the forwarding server",
			remotePort, want, wsEndpoint.Address)
	}
	if remotePort == tcpPort {
		t.Errorf("the consumer connected straight to server-b on port %s, so nothing was "+
			"forwarded", tcpPort)
	}

	// And the exporter is still attached to B, not A. Without this the test could be
	// satisfied by the exporter having re-attached to A at some point, which would make
	// the path above a single hop after all.
	stillOnB := dialTunnel(t, ctx, onB, tunnelID)
	defer stillOnB.Close()
	roundTrip(t, stillOnB, []byte("the exporter is still held by server b"))
	if got := portOf(t, stillOnB.RemoteAddr().String()); got != tcpPort {
		t.Errorf("the exporter's server is now on port %s rather than server-b's %s: it "+
			"re-attached, so the forwarded path above may have been a single hop", got, tcpPort)
	}
}

func TestServerDrainReattachesExporterToAnotherServer(t *testing.T) {
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	type runningServer struct {
		name   string
		port   string
		cancel context.CancelFunc
	}
	servers := make([]runningServer, 0, 2)
	for _, name := range []string{"server-a", "server-b"} {
		serverContext, stopServer := context.WithCancel(ctx)
		port := freePortNumber(t)
		startServerAgentCfg(t, serverContext, config.ServerConfig{
			TowerURL:         towerURL,
			Token:            token,
			Name:             name,
			StateFile:        filepath.Join(t.TempDir(), name+".state.json"),
			WSListen:         ":" + port,
			PublicIPOverride: "127.0.0.1",
			DisableWebRTC:    true,
		})
		waitForServerTransports(t, ctx, towerURL, token, name, transport.NameWebSocket)
		servers = append(servers, runningServer{name: name, port: port, cancel: stopServer})
	}

	startExporter(t, ctx, towerURL, token, "draining-exporter", echoAddr, molesdk.ModeRelayed)
	consumer := connectSDK(t, ctx, molesdk.Options{
		TowerURL:  towerURL,
		Token:     token,
		StateFile: filepath.Join(t.TempDir(), "drain-consumer.state.json"),
	})
	defer consumer.Close()
	tunnelID := waitForTunnel(t, ctx, consumer, "echo")
	initial := dialTunnel(t, ctx, consumer, tunnelID)
	roundTrip(t, initial, []byte("before drain"))
	initialPort := portOf(t, initial.RemoteAddr().String())
	_ = initial.Close()

	var remainingPort string
	for _, server := range servers {
		if server.port == initialPort {
			server.cancel()
		} else {
			remainingPort = server.port
		}
	}
	if remainingPort == "" {
		t.Fatalf("initial attachment used unexpected port %s", initialPort)
	}

	waitFor(t, func() bool {
		attemptContext, stopAttempt := context.WithTimeout(ctx, time.Second)
		defer stopAttempt()
		connection, err := consumer.Dial(attemptContext, tunnelID)
		if err != nil {
			return false
		}
		defer connection.Close()
		if portOf(t, connection.RemoteAddr().String()) != remainingPort {
			return false
		}
		message := []byte("after drain")
		if _, err := connection.Write(message); err != nil {
			return false
		}
		response := make([]byte, len(message))
		if _, err := connection.Read(response); err != nil {
			return false
		}
		return string(response) == string(message)
	}, "exporter to reattach after server drain")
}

// waitForServerTransports waits until a named server advertises exactly the given
// transports, so a test that depends on a server offering ONLY one is not racing its
// announcement.
func waitForServerTransports(t *testing.T, ctx context.Context, towerURL, token, name string, want ...string) {
	t.Helper()
	waitFor(t, func() bool {
		list, _ := apiGet[protocol.ListServersResponse](t, ctx, towerURL, token, "/v1/servers")
		for _, s := range list.Servers {
			if s.Name != name || len(s.Endpoints) != len(want) {
				continue
			}
			for i, ep := range s.Endpoints {
				if ep.Transport != want[i] {
					return false
				}
			}
			return true
		}
		return false
	}, "server "+name+" to advertise exactly "+strings.Join(want, ","))
}

// serverEndpoint returns a named server's advertised endpoint for one transport.
func serverEndpoint(t *testing.T, ctx context.Context, towerURL, token, name, wantTransport string) protocol.Endpoint {
	t.Helper()
	list, _ := apiGet[protocol.ListServersResponse](t, ctx, towerURL, token, "/v1/servers")
	for _, s := range list.Servers {
		if s.Name != name {
			continue
		}
		for _, ep := range s.Endpoints {
			if ep.Transport == wantTransport {
				return ep
			}
		}
	}
	t.Fatalf("server %s advertises no %s endpoint", name, wantTransport)
	return protocol.Endpoint{}
}

// portOf extracts the port from an advertised address, which may be a bare host:port
// or a URL depending on the transport.
func portOf(t *testing.T, address string) string {
	t.Helper()
	idx := strings.LastIndex(address, ":")
	if idx < 0 {
		t.Fatalf("address %q has no port", address)
	}
	port := address[idx+1:]
	if slash := strings.Index(port, "/"); slash >= 0 {
		port = port[:slash]
	}
	return port
}

// TestServerDrainLosesNoStreams is the rolling-restart guarantee: while one of two
// servers drains, a stream already flowing through it keeps working, a NEW connection
// succeeds on the first attempt (no retry loop hiding an outage), and the draining
// server finishes as soon as its last stream ends rather than waiting out its timeout.
func TestServerDrainLosesNoStreams(t *testing.T) {
	const token = "test-token"
	const drainTimeout = 20 * time.Second
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	type runningServer struct {
		port   string
		cancel context.CancelFunc
		done   chan struct{}
	}
	servers := map[string]runningServer{}
	for _, name := range []string{"server-a", "server-b"} {
		serverContext, stopServer := context.WithCancel(ctx)
		port := freePortNumber(t)
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = server.New(config.ServerConfig{
				TowerURL:         towerURL,
				Token:            token,
				Name:             name,
				StateFile:        filepath.Join(t.TempDir(), name+".state.json"),
				WSListen:         ":" + port,
				PublicIPOverride: "127.0.0.1",
				DisableWebRTC:    true,
				DrainTimeout:     config.Duration(drainTimeout),
			}).Run(serverContext)
		}()
		waitForServerTransports(t, ctx, towerURL, token, name, transport.NameWebSocket)
		servers[port] = runningServer{port: port, cancel: stopServer, done: done}
	}
	defer func() {
		for _, s := range servers {
			s.cancel()
			<-s.done
		}
	}()

	startExporter(t, ctx, towerURL, token, "rolling-exporter", echoAddr, molesdk.ModeRelayed)
	consumer := connectSDK(t, ctx, molesdk.Options{
		TowerURL:  towerURL,
		Token:     token,
		StateFile: filepath.Join(t.TempDir(), "rolling-consumer.state.json"),
	})
	defer consumer.Close()
	tunnelID := waitForTunnel(t, ctx, consumer, "echo")

	held := dialTunnel(t, ctx, consumer, tunnelID)
	defer held.Close()
	roundTrip(t, held, []byte("before drain"))
	draining, ok := servers[portOf(t, held.RemoteAddr().String())]
	if !ok {
		t.Fatalf("stream went through an unknown server %s", held.RemoteAddr())
	}

	// The websocket port also answers the readiness probe a supervisor uses.
	healthStatus := func(port string) int {
		t.Helper()
		resp, err := http.Get("http://127.0.0.1:" + port + "/health")
		if err != nil {
			t.Fatalf("GET /health on %s: %v", port, err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if got := healthStatus(draining.port); got != http.StatusOK {
		t.Fatalf("/health before drain = %d, want 200", got)
	}

	drainStarted := time.Now()
	draining.cancel()

	// Draining: still listening (the held stream keeps it up) but no longer ready.
	waitFor(t, func() bool { return healthStatus(draining.port) == http.StatusServiceUnavailable },
		"draining server to report not ready")

	// New connections during the drain succeed on the first attempt.
	for i := range 5 {
		dialContext, stopDial := context.WithTimeout(ctx, 5*time.Second)
		conn, err := consumer.Dial(dialContext, tunnelID)
		stopDial()
		if err != nil {
			t.Fatalf("dial %d during drain failed: %v", i, err)
		}
		roundTrip(t, conn, []byte("during drain"))
		_ = conn.Close()
		time.Sleep(100 * time.Millisecond)
	}

	// The stream that was already flowing through the draining server still works.
	roundTrip(t, held, []byte("held across the drain"))

	// Once it ends, the draining server has nothing left to wait for.
	_ = held.Close()
	select {
	case <-draining.done:
		if elapsed := time.Since(drainStarted); elapsed >= drainTimeout {
			t.Fatalf("drain took %s, the full timeout, despite no streams remaining", elapsed)
		}
	case <-time.After(drainTimeout + 5*time.Second):
		t.Fatal("draining server never stopped")
	}

	// And the tunnel keeps working through the remaining server.
	after := dialTunnel(t, ctx, consumer, tunnelID)
	defer after.Close()
	roundTrip(t, after, []byte("after drain"))
	if portOf(t, after.RemoteAddr().String()) == draining.port {
		t.Fatal("a stream after the drain went through the stopped server")
	}
}
