package e2e

import (
	"context"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/PacketStream-LLC/mole/internal/client"
	"github.com/PacketStream-LLC/mole/internal/server"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/molesdk"
	"github.com/PacketStream-LLC/mole/pkg/tower"
)

// startEchoServer starts a throwaway TCP echo server and returns its address.
func startEchoServer(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("echo listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}(conn)
		}
	}()
	return ln.Addr().String()
}

// freePort returns an available localhost port.
func freePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("free port: %v", err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

func waitReachable(t *testing.T, addr string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			_ = c.Close()
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("address %s not reachable in time", addr)
}

// TestEndToEnd verifies a byte round-trip from an SDK consumer to an exporting client
// that LISTENS ON NOTHING.
//
// This is the case the old design could not express. The exporting client below has no
// listen address, no public IP and no reachable port -- exactly the situation of an
// agent behind NAT, in a container, or on a laptop. It becomes reachable purely by
// dialing the server and holding that session open, and the server opens a stream back
// down it when the consumer arrives. The tower carries no bytes.
func TestEndToEnd(t *testing.T) {
	const bootstrapToken = "test-token"
	echoAddr := startEchoServer(t)
	towerAddr := freePort(t)
	towerURL := "http://" + towerAddr
	dir := t.TempDir()

	// 1. Start the tower.
	srv, err := tower.New(config.TowerConfig{
		Listen:         towerAddr,
		Database:       filepath.Join(dir, "tower.db"),
		BootstrapToken: bootstrapToken,
	})
	if err != nil {
		t.Fatalf("tower.New: %v", err)
	}
	go func() { _ = srv.Listen() }()
	t.Cleanup(func() { _ = srv.Shutdown(context.Background()) })
	waitReachable(t, towerAddr)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 2. Start a server. It is the only component that listens, so it is what both the
	// exporter and the consumer dial out to.
	srvCfg := config.ServerConfig{
		TowerURL:  towerURL,
		Token:     bootstrapToken,
		Name:      "test-server",
		StateFile: filepath.Join(dir, "server.state.json"),
		WSListen:  "127.0.0.1:0",
	}
	agent := server.New(srvCfg)
	go func() { _ = agent.Run(ctx) }()

	// 3. Provision an "echo" tunnel on the tower and start the client that serves it.
	//
	// The tunnel is defined against the client's tower-issued id, so the client is
	// told what to serve rather than declaring it.
	//
	// Note what is NOT set: no listen address, no public IP. There is no such field on
	// a ClientConfig, which is the point of this test -- under the old design this
	// client would have had to advertise a port for the consumer to dial.
	exportCfg := config.ClientConfig{
		TowerURL:  towerURL,
		Token:     bootstrapToken,
		Name:      "test-exporter",
		StateFile: filepath.Join(dir, "exporter.state.json"),
	}
	provisionTunnel(t, ctx, exportCfg, auth.BearerAuthorizer(bootstrapToken), "echo", echoAddr, "")
	c := client.New(exportCfg)
	go func() { _ = c.Run(ctx) }()

	// 4. Connect an SDK consumer (client role) and find the tunnel.
	consumer := dialClient(t, ctx, towerURL, bootstrapToken, filepath.Join(dir, "consumer.state.json"))
	defer consumer.Close()

	tunnelID := waitForTunnel(t, ctx, consumer, "echo")

	// 5. Dial the tunnel and round-trip bytes through the echo server.
	conn := dialTunnel(t, ctx, consumer, tunnelID)
	defer conn.Close()

	msg := []byte("hello mole")
	if _, err := conn.Write(msg); err != nil {
		t.Fatalf("write: %v", err)
	}
	buf := make([]byte, len(msg))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(buf) != string(msg) {
		t.Fatalf("echo mismatch: got %q want %q", buf, msg)
	}
}

func dialClient(t *testing.T, ctx context.Context, url, token, stateFile string) *molesdk.Client {
	t.Helper()
	var lastErr error
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		client, err := molesdk.Connect(ctx, molesdk.Options{TowerURL: url, Token: token, StateFile: stateFile})
		if err == nil {
			return client
		}
		lastErr = err
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("connect client: %v", lastErr)
	return nil
}

func waitForTunnel(t *testing.T, ctx context.Context, client *molesdk.Client, name string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		tunnels, err := client.ListTunnels(ctx, "")
		if err == nil {
			for _, tn := range tunnels {
				if tn.Name == name {
					return tn.ID
				}
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("tunnel not found in time")
	return ""
}

func dialTunnel(t *testing.T, ctx context.Context, client *molesdk.Client, tunnelID string) net.Conn {
	t.Helper()
	var lastErr error
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		conn, err := client.Dial(ctx, tunnelID)
		if err == nil {
			return conn
		}
		lastErr = fmt.Errorf("%w", err)
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("dial tunnel: %v", lastErr)
	return nil
}
