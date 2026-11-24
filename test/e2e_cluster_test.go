package e2e

import (
	"context"
	"io"
	"net"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/molesdk"
)

// startClusterTowers starts n towers serving one deployment: one database, one valkey.
func startClusterTowers(t *testing.T, token string, n int) []string {
	t.Helper()
	mr := miniredis.RunT(t)
	db := filepath.Join(t.TempDir(), "tower.db")
	urls := make([]string, n)
	for i := range urls {
		urls[i] = startTower(t, config.TowerConfig{
			BootstrapToken: token,
			Database:       db,
			Valkey:         config.ValkeyConfig{InitAddress: []string{mr.Addr()}, KeyPrefix: "e2e"},
		})
	}
	return urls
}

// TestClusterBrokersAcrossTowers is the reason towers cluster: the agents of one
// session are spread over different towers, and the session still connects.
//
// The server is connected to tower A, the exporting client to tower B. The exporter
// can only attach through B asking A's server to expect it, and a consumer on either
// tower can only be brokered by its tower offering the session to a server or client
// held by the other one.
func TestClusterBrokersAcrossTowers(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towers := startClusterTowers(t, token, 2)
	a, b := towers[0], towers[1]

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startServerAgent(t, ctx, a, token, "server")
	startExporter(t, ctx, b, token, "exporter", echoAddr, molesdk.ModeRelayed)

	for i, towerURL := range towers {
		consumer := connectSDK(t, ctx, molesdk.Options{
			TowerURL:  towerURL,
			Token:     token,
			StateFile: filepath.Join(t.TempDir(), "consumer.state.json"),
		})
		tunnelID := waitForTunnel(t, ctx, consumer, "echo")
		conn := dialTunnel(t, ctx, consumer, tunnelID)
		roundTrip(t, conn, []byte("hello across towers"))
		conn.Close()
		consumer.Close()
		t.Logf("consumer on tower %d reached the tunnel", i)
	}
}

// TestClusterAgreesOnWhoIsConnected pins the symptom that started this: with two
// towers, a server connected to one was reported offline by the other, and which one
// answered decided what an operator saw.
func TestClusterAgreesOnWhoIsConnected(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	towers := startClusterTowers(t, token, 2)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startServerAgent(t, ctx, towers[0], token, "server-a")
	startServerAgent(t, ctx, towers[1], token, "server-b")

	deadline := time.Now().Add(15 * time.Second)
	for {
		agreed := true
		for _, towerURL := range towers {
			servers := listServers(t, ctx, towerURL, token)
			connected := 0
			for _, s := range servers {
				if s.Connected && len(s.Endpoints) > 0 {
					connected++
				}
			}
			if len(servers) != 2 || connected != 2 {
				agreed = false
			}
		}
		if agreed {
			return
		}
		if time.Now().After(deadline) {
			for i, towerURL := range towers {
				t.Logf("tower %d: %+v", i, listServers(t, ctx, towerURL, token))
			}
			t.Fatal("the towers do not both report both servers connected")
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// roundRobin is a TCP load balancer in front of the towers, as a Kubernetes Service is:
// every connection goes to the next tower in turn, so one agent's registration and its
// RPC socket, or two agents of one session, land on different towers.
func roundRobin(t *testing.T, towerURLs []string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	var next atomic.Uint64
	go func() {
		for {
			in, err := ln.Accept()
			if err != nil {
				return
			}
			target := strings.TrimPrefix(towerURLs[next.Add(1)%uint64(len(towerURLs))], "http://")
			go func() {
				defer in.Close()
				out, err := net.Dial("tcp", target)
				if err != nil {
					return
				}
				defer out.Close()
				go func() { _, _ = io.Copy(out, in) }()
				_, _ = io.Copy(in, out)
			}()
		}
	}()
	return "http://" + ln.Addr().String()
}

// TestClusterBehindALoadBalancer runs a whole relayed session with every agent talking
// to the towers through one round-robin address, the way they reach a tower deployment
// with several replicas. An RPC ticket issued by one tower is redeemed on another, and
// the server, the exporter and the consumer end up spread over both.
func TestClusterBehindALoadBalancer(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	lb := roundRobin(t, startClusterTowers(t, token, 2))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startServerAgent(t, ctx, lb, token, "server-1")
	startServerAgent(t, ctx, lb, token, "server-2")
	startExporter(t, ctx, lb, token, "exporter", echoAddr, molesdk.ModeRelayed)

	for i := 0; i < 4; i++ {
		consumer := connectSDK(t, ctx, molesdk.Options{
			TowerURL:  lb,
			Token:     token,
			StateFile: filepath.Join(t.TempDir(), "consumer.state.json"),
		})
		tunnelID := waitForTunnel(t, ctx, consumer, "echo")
		conn := dialTunnel(t, ctx, consumer, tunnelID)
		roundTrip(t, conn, []byte("hello through the load balancer"))
		conn.Close()
		consumer.Close()
	}
}

// TestClusterAttributesTrafficAcrossTowers brokers a session on one tower while the
// server carrying it reports to the other. The reporting tower only knows who the
// consumer was from the session the brokering tower recorded, so the consumer showing
// up in the statistics means that record crossed between them.
func TestClusterAttributesTrafficAcrossTowers(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towers := startClusterTowers(t, token, 2)
	a, b := towers[0], towers[1]

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startServerAgentCfg(t, ctx, config.ServerConfig{
		TowerURL:      b,
		Token:         token,
		Name:          "server",
		StateFile:     filepath.Join(t.TempDir(), "server.state.json"),
		WSListen:      "127.0.0.1:0",
		TrafficReport: trafficReportEvery,
	})
	startExporter(t, ctx, b, token, "exporter", echoAddr, molesdk.ModeRelayed)

	consumerState := filepath.Join(t.TempDir(), "consumer.state.json")
	consumer := connectSDK(t, ctx, molesdk.Options{TowerURL: a, Token: token, StateFile: consumerState})
	defer consumer.Close()
	tunnelID := waitForTunnel(t, ctx, consumer, "echo")
	conn := dialTunnel(t, ctx, consumer, tunnelID)
	pump(t, conn, 64<<10)
	_ = conn.Close()

	consumerID := clientIDFromState(t, consumerState)
	waitForTraffic(t, ctx, a, token, url.Values{"group_by": {"tunnel,consumer"}}, func(r protocol.TrafficResponse) bool {
		for _, row := range r.Rows {
			if row.TunnelID == tunnelID && row.ConsumerID == consumerID {
				return true
			}
		}
		return false
	})
}
