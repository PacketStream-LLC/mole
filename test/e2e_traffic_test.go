package e2e

import (
	"bytes"
	"context"
	"io"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/towerclient"
	"github.com/PacketStream-LLC/mole/internal/transport"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/molesdk"
)

// trafficReportEvery makes servers in these tests report quickly, so a test waits on
// the tower rather than on a 15-second timer.
const trafficReportEvery = config.Duration(200 * time.Millisecond)

// pump writes n bytes through an echo tunnel and reads them back, so n bytes cross the
// server in each direction.
func pump(t *testing.T, conn io.ReadWriter, n int) {
	t.Helper()
	payload := bytes.Repeat([]byte("m"), n)
	errc := make(chan error, 1)
	go func() {
		_, err := conn.Write(payload)
		errc <- err
	}()
	buf := make([]byte, n)
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("read back: %v", err)
	}
	if err := <-errc; err != nil {
		t.Fatalf("write: %v", err)
	}
}

// waitForTraffic polls the traffic API until check accepts the response.
func waitForTraffic(t *testing.T, ctx context.Context, towerURL, token string, params url.Values,
	check func(protocol.TrafficResponse) bool) protocol.TrafficResponse {
	t.Helper()
	rest := towerclient.NewREST(towerURL, auth.BearerAuthorizer(token))
	params.Set("from", time.Now().Add(-time.Hour).UTC().Format(time.RFC3339))
	params.Set("to", time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
	deadline := time.Now().Add(15 * time.Second)
	var last protocol.TrafficResponse
	for time.Now().Before(deadline) {
		resp, err := rest.QueryTraffic(ctx, params)
		if err != nil {
			t.Fatalf("query traffic: %v", err)
		}
		if check(resp) {
			return resp
		}
		last = resp
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("traffic never matched; last response: %+v", last)
	return last
}

// TestRelayedTrafficIsCounted sends a known number of bytes through a relayed tunnel
// and expects the tower to report exactly that many, in each direction, for the tunnel.
func TestRelayedTrafficIsCounted(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	const size = 1 << 20
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startServerAgentCfg(t, ctx, config.ServerConfig{
		TowerURL:      towerURL,
		Token:         token,
		Name:          "server",
		StateFile:     filepath.Join(t.TempDir(), "server.state.json"),
		WSListen:      "127.0.0.1:0",
		TrafficReport: trafficReportEvery,
	})
	startExporter(t, ctx, towerURL, token, "exporter", echoAddr, molesdk.ModeRelayed)

	consumer := connectSDK(t, ctx, molesdk.Options{
		TowerURL:  towerURL,
		Token:     token,
		StateFile: filepath.Join(t.TempDir(), "consumer.state.json"),
	})
	defer consumer.Close()
	tunnelID := waitForTunnel(t, ctx, consumer, "echo")

	conn := dialTunnel(t, ctx, consumer, tunnelID)
	pump(t, conn, size)
	_ = conn.Close()

	params := url.Values{"group_by": {"tunnel,leg"}}
	resp := waitForTraffic(t, ctx, towerURL, token, params, func(r protocol.TrafficResponse) bool {
		return len(r.Rows) == 1 && r.Rows[0].BytesUp >= size && r.Rows[0].BytesDown >= size
	})
	row := resp.Rows[0]
	if row.BytesUp != size || row.BytesDown != size {
		t.Fatalf("counted %d up / %d down, want exactly %d each", row.BytesUp, row.BytesDown, size)
	}
	if row.TunnelID != tunnelID || row.Leg != string(protocol.TrafficLegBoth) {
		t.Fatalf("row attributed to tunnel %q on segment %q, want %q on %q",
			row.TunnelID, row.Leg, tunnelID, protocol.TrafficLegBoth)
	}
}

// TestMeshedTrafficIsCountedOncePerSession forwards a session across two servers and
// expects the default query to count it once, from the consumer's side, while the
// per-server view shows each server carrying one client segment of it.
func TestMeshedTrafficIsCountedOncePerSession(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	const size = 256 << 10
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// The same topology as TestMeshReachesATunnelExportedThroughAnotherServer: B speaks
	// only TCP and holds the exporter; A speaks only websocket, as does the consumer, so
	// the session has to enter at A and be forwarded to B.
	startServerAgentCfg(t, ctx, config.ServerConfig{
		TowerURL:         towerURL,
		Token:            token,
		Name:             "server-b",
		StateFile:        filepath.Join(t.TempDir(), "server-b.state.json"),
		TCPListen:        ":" + freePortNumber(t),
		PublicIPOverride: "127.0.0.1",
		DisableWebRTC:    true,
		TrafficReport:    trafficReportEvery,
	})
	waitForServerTransports(t, ctx, towerURL, token, "server-b", transport.NameTCP)
	startExporter(t, ctx, towerURL, token, "exporter", echoAddr, molesdk.ModeRelayed)

	// Pin the exporter to B before A exists.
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

	startServerAgentCfg(t, ctx, config.ServerConfig{
		TowerURL:         towerURL,
		Token:            token,
		Name:             "server-a",
		StateFile:        filepath.Join(t.TempDir(), "server-a.state.json"),
		WSListen:         ":" + freePortNumber(t),
		PublicIPOverride: "127.0.0.1",
		DisableWebRTC:    true,
		TrafficReport:    trafficReportEvery,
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
	pump(t, conn, size)
	_ = conn.Close()

	// Every server's work: the meshed session shows up on both client segments.
	all := waitForTraffic(t, ctx, towerURL, token, url.Values{"group_by": {"leg"}, "leg": {"all"}},
		func(r protocol.TrafficResponse) bool {
			got := map[string]uint64{}
			for _, row := range r.Rows {
				got[row.Leg] = row.BytesDown
			}
			return got[string(protocol.TrafficLegConsumer)] == size && got[string(protocol.TrafficLegExporter)] == size
		})
	for _, row := range all.Rows {
		if row.Leg == string(protocol.TrafficLegConsumer) || row.Leg == string(protocol.TrafficLegExporter) {
			if row.BytesUp != size {
				t.Fatalf("segment %s carried %d up, want %d", row.Leg, row.BytesUp, size)
			}
		}
	}

	// The default view counts each session once: the pinning round trip on B alone,
	// plus the meshed session once rather than twice.
	pinBytes := uint64(len("pin the exporter to server b"))
	once := waitForTraffic(t, ctx, towerURL, token, url.Values{},
		func(r protocol.TrafficResponse) bool { return len(r.Rows) == 1 })
	if got, want := once.Rows[0].BytesUp, size+pinBytes; got != want {
		t.Fatalf("the default view counted %d up, want %d: a meshed session was counted twice or not at all", got, want)
	}
}

// The traffic API answers who reached a tunnel from where, and records a refused
// attempt with its reason.
func TestTrafficRecordsWhereFromAndDenials(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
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
		TrafficReport:    trafficReportEvery,
	})
	waitForServerTransports(t, ctx, towerURL, token, "server", transport.NameTCP)
	startExporter(t, ctx, towerURL, token, "exporter", echoAddr, molesdk.ModeRelayed)

	consumer := connectSDK(t, ctx, molesdk.Options{
		TowerURL:  towerURL,
		Token:     token,
		StateFile: filepath.Join(t.TempDir(), "consumer.state.json"),
	})
	defer consumer.Close()
	tunnelID := waitForTunnel(t, ctx, consumer, "echo")
	conn := dialTunnel(t, ctx, consumer, tunnelID)
	pump(t, conn, 1024)
	_ = conn.Close()

	// A stream presenting a ticket the tower never issued.
	tr, err := transport.Get(transport.NameTCP)
	if err != nil {
		t.Fatal(err)
	}
	sess, err := tr.Dial(ctx, transport.DialConfig{Address: "127.0.0.1:" + tcpPort})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	stream, err := sess.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := transport.WriteStreamHello(stream, protocol.StreamHello{
		SessionID: "forged", TunnelID: tunnelID, Ticket: "forged", SrcAddr: "203.0.113.9:1",
	}); err != nil {
		t.Fatal(err)
	}
	if ack, err := transport.ReadStreamHelloAck(stream); err != nil || ack.OK {
		t.Fatalf("a forged ticket was not refused: %+v, %v", ack, err)
	}

	resp := waitForTraffic(t, ctx, towerURL, token,
		url.Values{"group_by": {"tunnel,src_ip,dst_ip,protocol,deny_reason"}},
		func(r protocol.TrafficResponse) bool { return len(r.Rows) == 2 })
	for _, row := range resp.Rows {
		// The forged hello claimed 203.0.113.9; the server records the connection.
		if row.TunnelID != tunnelID || row.SrcIP != "127.0.0.1" || row.DstIP != "127.0.0.1" || row.Protocol != "tcp" {
			t.Fatalf("row %+v, want the tunnel reached from 127.0.0.1 over tcp", row)
		}
		switch row.DenyReason {
		case "":
			if row.BytesUp != 1024 || row.StreamsDenied != 0 {
				t.Fatalf("the consumer's session counted %+v", row)
			}
		case "invalid ticket":
			if row.StreamsDenied != 1 || row.BytesUp != 0 {
				t.Fatalf("the refused attempt counted %+v", row)
			}
		default:
			t.Fatalf("unexpected deny reason in %+v", row)
		}
	}
}
