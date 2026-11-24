package e2e

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/pires/go-proxyproto"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/towerclient"
	"github.com/PacketStream-LLC/mole/internal/transport"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/molesdk"
	"github.com/PacketStream-LLC/mole/pkg/tower"
)

// startProxyProtocolEcho is a tunnel target that requires a PROXY protocol header on
// every connection, reports it, and echoes what follows.
func startProxyProtocolEcho(t *testing.T) (string, <-chan *proxyproto.Header) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	headers := make(chan *proxyproto.Header, 4)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				r := bufio.NewReader(conn)
				h, err := proxyproto.Read(r)
				if err != nil {
					headers <- nil
					return
				}
				headers <- h
				_, _ = io.Copy(conn, r)
			}()
		}
	}()
	return ln.Addr().String(), headers
}

// startProxyProtocolExporter runs an exporter whose "echo" tunnel sends its target a
// PROXY protocol header of the given version.
func startProxyProtocolExporter(t *testing.T, ctx context.Context, towerURL, token, target string, version protocol.ProxyProtocolVersion) {
	t.Helper()
	cfg := config.ClientConfig{
		TowerURL:  towerURL,
		Token:     token,
		Name:      "exporter",
		StateFile: filepath.Join(t.TempDir(), "exporter.state.json"),
	}
	authorize := auth.BearerAuthorizer(token)
	registerClientAs(t, ctx, cfg, authorize)
	if _, err := towerclient.NewREST(towerURL, authorize).CreateTunnel(ctx, protocol.CreateTunnelRequest{
		ClientID:      clientIDFromState(t, cfg.StateFile),
		Name:          "echo",
		Target:        target,
		Mode:          string(molesdk.ModeRelayed),
		ProxyProtocol: version,
	}); err != nil {
		t.Fatalf("provision tunnel: %v", err)
	}
	startClientCfg(t, ctx, cfg)
}

func receiveHeader(t *testing.T, headers <-chan *proxyproto.Header) *proxyproto.Header {
	t.Helper()
	select {
	case h := <-headers:
		if h == nil {
			t.Fatal("the target got no PROXY protocol header")
		}
		return h
	case <-time.After(10 * time.Second):
		t.Fatal("the target was never connected")
	}
	return nil
}

// A tunnel's target is sent the end user's address and the server address the user
// reached, in the PROXY protocol version the tunnel asks for.
func TestProxyProtocolCarriesTheEndUser(t *testing.T) {
	t.Parallel()
	for _, version := range []protocol.ProxyProtocolVersion{protocol.ProxyProtocolV1, protocol.ProxyProtocolV2} {
		t.Run(version, func(t *testing.T) {
			t.Parallel()
			const token = "test-token"
			target, headers := startProxyProtocolEcho(t)
			towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			tcpPort := freePortNumber(t)
			startServerAgentCfg(t, ctx, config.ServerConfig{
				TowerURL:         towerURL,
				Token:            token,
				Name:             "server",
				StateFile:        filepath.Join(t.TempDir(), "server.state.json"),
				TCPListen:        "127.0.0.1:" + tcpPort,
				PublicIPOverride: "127.0.0.1",
				DisableWebRTC:    true,
			})
			waitForServerTransports(t, ctx, towerURL, token, "server", transport.NameTCP)
			startProxyProtocolExporter(t, ctx, towerURL, token, target, version)

			consumer := connectSDK(t, ctx, molesdk.Options{
				TowerURL:  towerURL,
				Token:     token,
				StateFile: filepath.Join(t.TempDir(), "consumer.state.json"),
			})
			defer consumer.Close()
			tunnelID := waitForTunnel(t, ctx, consumer, "echo")
			conn := dialTunnel(t, ctx, consumer, tunnelID)
			defer conn.Close()
			roundTrip(t, conn, []byte("bytes after the header reach the target intact"))

			h := receiveHeader(t, headers)
			wantVersion := map[protocol.ProxyProtocolVersion]byte{protocol.ProxyProtocolV1: 1, protocol.ProxyProtocolV2: 2}[version]
			if h.Version != wantVersion || h.Command != proxyproto.PROXY || h.TransportProtocol != proxyproto.TCPv4 {
				t.Fatalf("header %+v, want a v%d PROXY over TCPv4", h, wantVersion)
			}
			src, dst := h.SourceAddr.(*net.TCPAddr), h.DestinationAddr.(*net.TCPAddr)
			// The consumer's own end of its connection to the server.
			if want := conn.LocalAddr().String(); src.String() != want {
				t.Errorf("source %s, want the consumer's address %s", src, want)
			}
			if want := "127.0.0.1:" + tcpPort; dst.String() != want {
				t.Errorf("destination %s, want the server address the consumer reached %s", dst, want)
			}
		})
	}
}

// Through the mesh, the target still learns the end user and the server the user
// entered at. The hop between the two servers is the mesh's own and stays out of it.
func TestProxyProtocolHidesTheMesh(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	target, headers := startProxyProtocolEcho(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// The topology of TestMeshReachesATunnelExportedThroughAnotherServer: B (TCP only)
	// holds the exporter, A (websocket only) is where a websocket-only consumer enters.
	startServerAgentCfg(t, ctx, config.ServerConfig{
		TowerURL:         towerURL,
		Token:            token,
		Name:             "server-b",
		StateFile:        filepath.Join(t.TempDir(), "server-b.state.json"),
		TCPListen:        "127.0.0.1:" + freePortNumber(t),
		PublicIPOverride: "127.0.0.1",
		DisableWebRTC:    true,
	})
	waitForServerTransports(t, ctx, towerURL, token, "server-b", transport.NameTCP)
	startProxyProtocolExporter(t, ctx, towerURL, token, target, protocol.ProxyProtocolV2)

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
	receiveHeader(t, headers)

	wsPort := freePortNumber(t)
	startServerAgentCfg(t, ctx, config.ServerConfig{
		TowerURL:         towerURL,
		Token:            token,
		Name:             "server-a",
		StateFile:        filepath.Join(t.TempDir(), "server-a.state.json"),
		WSListen:         "127.0.0.1:" + wsPort,
		PublicIPOverride: "127.0.0.1",
		DisableWebRTC:    true,
	})
	waitForServerTransports(t, ctx, towerURL, token, "server-a", transport.NameWebSocket)

	consumer := connectSDK(t, ctx, molesdk.Options{
		TowerURL:       towerURL,
		Token:          token,
		StateFile:      filepath.Join(t.TempDir(), "consumer.state.json"),
		DialTransports: []string{transport.NameWebSocket},
	})
	defer consumer.Close()
	conn := dialTunnel(t, ctx, consumer, tunnelID)
	defer conn.Close()
	roundTrip(t, conn, []byte("consumer -> server a -> server b -> exporter"))

	h := receiveHeader(t, headers)
	src, dst := h.SourceAddr.(*net.TCPAddr), h.DestinationAddr.(*net.TCPAddr)
	if want := conn.LocalAddr().String(); src.String() != want {
		t.Errorf("source %s, want the consumer's address %s", src, want)
	}
	if want := "127.0.0.1:" + wsPort; dst.String() != want {
		t.Errorf("destination %s, want server-a's %s where the consumer entered, not the hop to server-b", dst, want)
	}
}

// A front proxy that accepted the user's connection itself -- dialing a
// tunnel in-process -- names the user it connects for. Signed in as an admin it is
// believed: the target's PROXY header and the traffic statistics carry the user, not
// the proxy. An ordinary consumer naming someone is not.
func TestFrontProxyNamesTheEndUser(t *testing.T) {
	t.Parallel()
	const admin = "test-token"
	user := netip.MustParseAddrPort("203.0.113.7:51234")
	reached := netip.MustParseAddrPort("198.51.100.1:443")

	for _, tc := range []struct {
		name    string
		trusted bool
	}{{"admin proxy", true}, {"ordinary consumer", false}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			target, headers := startProxyProtocolEcho(t)
			towerURL := startTower(t, config.TowerConfig{BootstrapToken: admin})

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			startServerAgentCfg(t, ctx, config.ServerConfig{
				TowerURL:         towerURL,
				Token:            admin,
				Name:             "server",
				StateFile:        filepath.Join(t.TempDir(), "server.state.json"),
				TCPListen:        "127.0.0.1:" + freePortNumber(t),
				PublicIPOverride: "127.0.0.1",
				DisableWebRTC:    true,
				TrafficReport:    trafficReportEvery,
			})
			waitForServerTransports(t, ctx, towerURL, admin, "server", transport.NameTCP)

			// The exporter and the consumer share one owner, so an ordinary consumer can
			// reach the tunnel at all.
			token := admin
			if !tc.trusted {
				var out protocol.CreateTokenResponse
				if status := apiPostJSONInto(t, ctx, towerURL, admin, "/v1/tokens",
					protocol.CreateTokenRequest{Label: "tenant", OwnerID: "owner-a"}, &out); status != http.StatusCreated {
					t.Fatalf("mint a non-admin token: status %d", status)
				}
				token = out.Value
			}
			startProxyProtocolExporter(t, ctx, towerURL, token, target, protocol.ProxyProtocolV2)

			consumer := connectSDK(t, ctx, molesdk.Options{
				TowerURL:  towerURL,
				Token:     token,
				StateFile: filepath.Join(t.TempDir(), "consumer.state.json"),
			})
			defer consumer.Close()
			tunnelID := waitForTunnel(t, ctx, consumer, "echo")

			var conn net.Conn
			waitFor(t, func() bool {
				c, err := consumer.DialFrom(ctx, tunnelID, user, reached)
				if err != nil {
					return false
				}
				conn = c
				return true
			}, "a dial on behalf of the end user")
			defer conn.Close()
			pump(t, conn, 64)

			h := receiveHeader(t, headers)
			wantSrc, wantDst := user.String(), reached.String()
			if !tc.trusted {
				// The consumer's own connection, whatever it claimed.
				wantSrc, wantDst = conn.LocalAddr().String(), conn.RemoteAddr().String()
			}
			if h.SourceAddr.String() != wantSrc || h.DestinationAddr.String() != wantDst {
				t.Fatalf("target was told %s -> %s, want %s -> %s", h.SourceAddr, h.DestinationAddr, wantSrc, wantDst)
			}

			wantIP := netip.MustParseAddrPort(wantSrc).Addr().String()
			waitForTraffic(t, ctx, towerURL, admin, url.Values{"group_by": {"src_ip"}},
				func(r protocol.TrafficResponse) bool {
					return len(r.Rows) == 1 && r.Rows[0].SrcIP == wantIP && r.Rows[0].BytesUp == 64
				})
		})
	}
}

// startProxyHeaderLB is an L4 load balancer in front of upstream that opens every
// connection with a PROXY v2 header naming client.
func startProxyHeaderLB(t *testing.T, upstream string, client netip.AddrPort) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			in, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer in.Close()
				out, err := net.Dial("tcp", upstream)
				if err != nil {
					return
				}
				defer out.Close()
				vip := netip.MustParseAddrPort(ln.Addr().String())
				if err := transport.WriteProxyHeader(out, 2, client, vip); err != nil {
					return
				}
				go func() { _, _ = io.Copy(out, in) }()
				_, _ = io.Copy(in, out)
			}()
		}
	}()
	return ln.Addr().String()
}

// A server whose websocket listener sits behind an L4 load balancer takes the client
// from the balancer's PROXY header: the tunnel's target, and the traffic statistics,
// see that client rather than the balancer.
func TestServerBehindProxyProtocolBalancer(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	client := netip.MustParseAddrPort("203.0.113.9:4321")
	target, headers := startProxyProtocolEcho(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	wsPort := freePortNumber(t)
	lb := startProxyHeaderLB(t, "127.0.0.1:"+wsPort, client)
	startServerAgentCfg(t, ctx, config.ServerConfig{
		TowerURL:        towerURL,
		Token:           token,
		Name:            "server",
		StateFile:       filepath.Join(t.TempDir(), "server.state.json"),
		WSListen:        "127.0.0.1:" + wsPort,
		WSAdvertiseURL:  "ws://" + lb + "/data",
		WSProxyProtocol: true,
		DisableWebRTC:   true,
		TrafficReport:   trafficReportEvery,
	})
	waitForServerTransports(t, ctx, towerURL, token, "server", transport.NameWebSocket)
	startProxyProtocolExporter(t, ctx, towerURL, token, target, protocol.ProxyProtocolV2)

	consumer := connectSDK(t, ctx, molesdk.Options{
		TowerURL:  towerURL,
		Token:     token,
		StateFile: filepath.Join(t.TempDir(), "consumer.state.json"),
	})
	defer consumer.Close()
	tunnelID := waitForTunnel(t, ctx, consumer, "echo")
	conn := dialTunnel(t, ctx, consumer, tunnelID)
	defer conn.Close()
	pump(t, conn, 64)

	h := receiveHeader(t, headers)
	if h.SourceAddr.String() != client.String() || h.DestinationAddr.String() != lb {
		t.Fatalf("target was told %s -> %s, want the balancer's client %s -> %s", h.SourceAddr, h.DestinationAddr, client, lb)
	}
	waitForTraffic(t, ctx, towerURL, token, url.Values{"group_by": {"src_ip"}},
		func(r protocol.TrafficResponse) bool {
			return len(r.Rows) == 1 && r.Rows[0].SrcIP == client.Addr().String()
		})
}

// Servers sharing one public URL behind the balancer forward a connection meant for
// another server to it directly. That peer's listener requires a PROXY header too, so
// the forwarding server writes one -- naming the balancer's client, not itself.
func TestSharedURLForwardKeepsTheClient(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	client := netip.MustParseAddrPort("203.0.113.9:4321")
	target, headers := startProxyProtocolEcho(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// The balancer only ever reaches A.
	portA, portB := freePortNumber(t), freePortNumber(t)
	lb := startProxyHeaderLB(t, "127.0.0.1:"+portA, client)
	for name, port := range map[string]string{"server-a": portA, "server-b": portB} {
		startServerAgentCfg(t, ctx, config.ServerConfig{
			TowerURL:        towerURL,
			Token:           token,
			Name:            name,
			StateFile:       filepath.Join(t.TempDir(), name+".state.json"),
			WSListen:        "127.0.0.1:" + port,
			WSAdvertiseURL:  "ws://" + lb + "/data",
			PeerURL:         "ws://127.0.0.1:" + port + "/data",
			WSProxyProtocol: true,
			DisableWebRTC:   true,
		})
		waitForServerTransports(t, ctx, towerURL, token, name, transport.NameWebSocket)
	}
	// A takes no new work, so everything is served by B -- through A's forward.
	a, _ := serverIDByName(t, ctx, towerURL, token, "server-a")
	if status := apiPutJSONInto(t, ctx, towerURL, token, "/v1/servers/"+a.ID+"/maintenance",
		protocol.SetServerMaintenanceRequest{Maintenance: true}, nil); status != http.StatusOK {
		t.Fatalf("maintenance on server-a: status %d", status)
	}
	startProxyProtocolExporter(t, ctx, towerURL, token, target, protocol.ProxyProtocolV2)

	consumer := connectSDK(t, ctx, molesdk.Options{
		TowerURL:  towerURL,
		Token:     token,
		StateFile: filepath.Join(t.TempDir(), "consumer.state.json"),
	})
	defer consumer.Close()
	tunnelID := waitForTunnel(t, ctx, consumer, "echo")
	conn := dialTunnel(t, ctx, consumer, tunnelID)
	defer conn.Close()
	pump(t, conn, 64)

	if h := receiveHeader(t, headers); h.SourceAddr.String() != client.String() {
		t.Fatalf("target was told the client is %s, want the balancer's %s", h.SourceAddr, client)
	}
}

// A tower behind an L4 balancer serves a request that opens with a PROXY header and
// refuses one that does not; a list of trusted proxies that does not parse stops it
// starting.
func TestTowerBehindProxyProtocolBalancer(t *testing.T) {
	t.Parallel()
	if _, err := tower.New(config.TowerConfig{
		Database:       filepath.Join(t.TempDir(), "tower.db"),
		TrustedProxies: []string{"gateway"},
	}); err == nil {
		t.Fatal("a tower started with a trusted proxy that is not an IP or CIDR")
	}

	addr := freePort(t)
	srv, err := tower.New(config.TowerConfig{
		Listen:        addr,
		Database:      filepath.Join(t.TempDir(), "tower.db"),
		ProxyProtocol: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Listen() }()
	t.Cleanup(func() { _ = srv.Shutdown(context.Background()) })
	waitReachable(t, addr)

	get := func(withHeader bool) (int, error) {
		conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
		if err != nil {
			return 0, err
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
		if withHeader {
			if err := transport.WriteProxyHeader(conn, 1, netip.MustParseAddrPort("203.0.113.9:4321"),
				netip.MustParseAddrPort(addr)); err != nil {
				return 0, err
			}
		}
		if _, err := io.WriteString(conn, "GET /health HTTP/1.1\r\nHost: tower\r\nConnection: close\r\n\r\n"); err != nil {
			return 0, err
		}
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			return 0, err
		}
		_ = resp.Body.Close()
		return resp.StatusCode, nil
	}
	if status, err := get(true); err != nil || status != http.StatusOK {
		t.Fatalf("a request behind the balancer got %d, %v", status, err)
	}
	// Refused: the connection is dropped, or answered 400 by the HTTP server that
	// could not read a request out of it -- never served.
	if status, err := get(false); err == nil && status == http.StatusOK {
		t.Fatal("a request without a PROXY header was served")
	}
}
