package e2e

// UDP tunnels: one datagram in is one datagram out, relayed and peer to peer, and each
// sender on an exported port has a flow of its own.

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/PacketStream-LLC/mole/internal/agent"
	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/towerclient"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/molesdk"
)

// startUDPEcho answers every datagram with the sender's own port and what it sent, so a
// test can tell which of the exporter's sockets it came through.
func startUDPEcho(t *testing.T) string {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	go func() {
		buf := make([]byte, 65535)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			_, port, _ := net.SplitHostPort(from.String())
			_, _ = pc.WriteTo([]byte(port+"|"+string(buf[:n])), from)
		}
	}()
	return pc.LocalAddr().String()
}

// setupUDP starts a tower, a server and an exporter with one UDP tunnel, and a consumer.
func setupUDP(t *testing.T, ctx context.Context, mode molesdk.Mode) (consumer *molesdk.Client, tunnelID, towerURL string) {
	t.Helper()
	const token = "test-token"
	towerURL = startTower(t, config.TowerConfig{BootstrapToken: token})
	startServerAgentCfg(t, ctx, config.ServerConfig{
		TowerURL: towerURL, Token: token, Name: "server", WSListen: "127.0.0.1:0",
		StateFile: filepath.Join(t.TempDir(), "server.state.json"), TrafficReport: trafficReportEvery,
	})
	cfg := config.ClientConfig{TowerURL: towerURL, Token: token, Name: "exporter", StateFile: filepath.Join(t.TempDir(), "exporter.state.json")}
	registerClientAs(t, ctx, cfg, auth.BearerAuthorizer(token))
	tun, err := towerclient.NewREST(towerURL, auth.BearerAuthorizer(token)).CreateTunnel(ctx, protocol.CreateTunnelRequest{
		ClientID: clientIDFromState(t, cfg.StateFile), Name: "echo", Target: startUDPEcho(t), Mode: string(mode), Protocol: "udp",
	})
	if err != nil {
		t.Fatal(err)
	}
	if tun.Protocol != protocol.ProtocolUDP {
		t.Fatalf("the tower recorded protocol %q", tun.Protocol)
	}
	startClientCfg(t, ctx, cfg)
	consumer = connectSDK(t, ctx, molesdk.Options{TowerURL: towerURL, Token: token, StateFile: filepath.Join(t.TempDir(), "consumer.state.json")})
	t.Cleanup(func() { _ = consumer.Close() })
	return consumer, tun.ID, towerURL
}

// ask sends one datagram and returns the answer's two parts, resending as a UDP client does.
func ask(t *testing.T, conn net.Conn, msg string) (port, echoed string) {
	t.Helper()
	buf := make([]byte, 65535)
	for range 20 {
		if _, err := conn.Write([]byte(msg)); err != nil {
			t.Fatalf("write: %v", err)
		}
		_ = conn.SetReadDeadline(time.Now().Add(time.Second))
		for {
			n, err := conn.Read(buf)
			if err != nil {
				break
			}
			port, echoed, _ = strings.Cut(string(buf[:n]), "|")
			if echoed == msg {
				return port, echoed
			}
		}
	}
	t.Fatalf("no answer to a datagram of %d bytes", len(msg))
	return "", ""
}

func TestUDPTunnelCarriesDatagrams(t *testing.T) {
	t.Parallel()
	for _, mode := range []molesdk.Mode{molesdk.ModeRelayed, molesdk.ModeDirect} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			consumer, id, _ := setupUDP(t, ctx, mode)
			conn := dialTunnel(t, ctx, consumer, id)
			defer conn.Close()
			if mode == molesdk.ModeDirect && conn.LocalAddr().Network() != "udp" {
				t.Errorf("a direct tunnel was carried over %q", conn.LocalAddr().Network())
			}
			for _, size := range []int{1, 1200, 8000} {
				ask(t, conn, string(bytes.Repeat([]byte("z"), size)))
			}
		})
	}
}

// A front proxy dials a UDP tunnel per sender on the sender's behalf, so mole records the
// sender. A TCP tunnel is refused before anything reaches its target.
func TestDialPacketFrom(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	consumer, id, towerURL := setupUDP(t, ctx, molesdk.ModeRelayed)
	src, dst := netip.MustParseAddrPort("203.0.113.7:40000"), netip.MustParseAddrPort("198.51.100.1:53")
	// Every stream of the session names src: the store keeps one address per session.
	var conn net.Conn
	waitFor(t, func() bool { // until the exporter is connected
		c, err := consumer.DialPacketFrom(ctx, id, src, dst)
		conn = c
		return err == nil
	}, "a datagram tunnel dialed for the sender")
	defer conn.Close()
	ask(t, conn, "hello")
	waitForTraffic(t, ctx, towerURL, "test-token", url.Values{"group_by": {"tunnel,src_ip"}}, func(r protocol.TrafficResponse) bool {
		for _, row := range r.Rows {
			if row.TunnelID == id && row.SrcIP == src.Addr().String() && row.BytesUp > 0 {
				return true
			}
		}
		return false
	})

	udp, err := consumer.GetTunnel(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	tcp, err := towerclient.NewREST(towerURL, auth.BearerAuthorizer("test-token")).CreateTunnel(ctx, protocol.CreateTunnelRequest{
		ClientID: udp.ClientID, Name: "web", Target: ln.Addr().String(), Mode: string(molesdk.ModeRelayed),
	})
	if err != nil {
		t.Fatal(err)
	}
	if c, err := consumer.DialPacketFrom(ctx, tcp.ID, src, dst); !errors.Is(err, molesdk.ErrNotUDP) {
		if c != nil {
			_ = c.Close()
		}
		t.Fatalf("a TCP tunnel was dialed for datagrams: %v", err)
	}
	accepted := make(chan struct{}, 1)
	go func() {
		if c, err := ln.Accept(); err == nil {
			_ = c.Close()
			accepted <- struct{}{}
		}
	}()
	select {
	case <-accepted:
		t.Error("the refused dial still opened a connection to the TCP tunnel's target")
	case <-time.After(500 * time.Millisecond):
	}
}

// Two senders on one exported port are two flows: the target sees two sources, and each
// gets its own answers. A flow nothing uses is ended, and the next datagram opens another.
func TestUDPExportGivesEachSenderItsOwnFlow(t *testing.T) {
	idle := agent.FlowIdle
	agent.FlowIdle = 1500 * time.Millisecond
	t.Cleanup(func() { agent.FlowIdle = idle })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	consumer, id, _ := setupUDP(t, ctx, molesdk.ModeRelayed)
	_ = dialTunnel(t, ctx, consumer, id).Close()

	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	exp := consumer.ExportPacket(ctx, id, pc)
	dial := func() net.Conn {
		c, err := net.Dial("udp", pc.LocalAddr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		return c
	}
	one, two := dial(), dial()
	first, _ := ask(t, one, "one")
	second, _ := ask(t, two, "two")
	if first == second {
		t.Fatal("two senders shared a flow")
	}
	if again, _ := ask(t, one, "one again"); again != first {
		t.Fatalf("a sender's flow moved from %s to %s while in use", first, again)
	}
	time.Sleep(4 * time.Second)
	if later, _ := ask(t, one, "one later"); later == first {
		t.Fatal("an idle flow was kept")
	}

	if err := exp.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := net.ListenPacket("udp", pc.LocalAddr().String()); err != nil {
		t.Fatalf("the port is still held after Close: %v", err)
	}
}

// What cannot work is refused: a PROXY header on datagrams, an unknown protocol, and a
// socket file, which is a stream, in the export directory.
func TestUDPTunnelLimits(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})
	dir := filepath.Join(socketDir(t), "export")
	cfg := config.ClientConfig{TowerURL: towerURL, Token: token, Name: "c", StateFile: filepath.Join(t.TempDir(), "c.state.json"), AutoExport: true, ExportDir: dir}
	registerClientAs(t, ctx, cfg, auth.BearerAuthorizer(token))
	rest := towerclient.NewREST(towerURL, auth.BearerAuthorizer(token))
	req := protocol.CreateTunnelRequest{ClientID: clientIDFromState(t, cfg.StateFile), Name: "dns", Target: "127.0.0.1:53", Protocol: "udp", ProxyProtocol: "v2"}
	if _, err := rest.CreateTunnel(ctx, req); err == nil {
		t.Error("a UDP tunnel took a PROXY protocol header")
	}
	bad := req
	bad.Protocol, bad.ProxyProtocol = "sctp", ""
	if _, err := rest.CreateTunnel(ctx, bad); err == nil {
		t.Error("an unknown protocol was accepted")
	}
	req.ProxyProtocol = ""
	udp, err := rest.CreateTunnel(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	v2 := protocol.ProxyProtocolV2
	if _, err := rest.UpdateTunnel(ctx, udp.ID, protocol.UpdateTunnelRequest{ProxyProtocol: &v2}); err == nil {
		t.Error("an edit gave a UDP tunnel a PROXY protocol header")
	}
	req.Name, req.Protocol = "web", "tcp"
	tcp, err := rest.CreateTunnel(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if tcp.Protocol != protocol.ProtocolTCP {
		t.Errorf("tcp was recorded as %q", tcp.Protocol)
	}
	startClientCfg(t, ctx, cfg)
	waitForSocket(t, dir, tcp.ID+".sock")
	if _, err := os.Stat(filepath.Join(dir, udp.ID+".sock")); err == nil {
		t.Error("a UDP tunnel got a stream socket")
	}
}
