package e2e

import (
	"context"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PacketStream-LLC/mole/internal/agent"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/molesdk"
)

// idleCuttingProxy forwards to target and drops any connection that carries no bytes
// for idle, the way Cloudflare or an ingress drops a quiet WebSocket. It returns the
// proxy's base URL.
func idleCuttingProxy(t *testing.T, target string, idle time.Duration) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			in, err := ln.Accept()
			if err != nil {
				return
			}
			out, err := net.Dial("tcp", target)
			if err != nil {
				_ = in.Close()
				continue
			}
			var last atomic.Int64
			last.Store(time.Now().UnixNano())
			var once sync.Once
			closeBoth := func() { once.Do(func() { _ = in.Close(); _ = out.Close() }) }
			pipe := func(dst io.Writer, src io.Reader) {
				buf := make([]byte, 32<<10)
				for {
					n, err := src.Read(buf)
					if n > 0 {
						last.Store(time.Now().UnixNano())
						if _, werr := dst.Write(buf[:n]); werr != nil {
							break
						}
					}
					if err != nil {
						break
					}
				}
				closeBoth()
			}
			go pipe(out, in)
			go pipe(in, out)
			go func() {
				for range time.Tick(idle / 4) {
					if time.Since(time.Unix(0, last.Load())) > idle {
						closeBoth()
						return
					}
				}
			}()
		}
	}()
	return "http://" + ln.Addr().String()
}

// An agent behind a proxy that cuts idle connections stays connected, because it
// pings. Without the keepalive an idle daemon was dropped about once a minute.
//
// Not parallel: it shortens the package-wide keepalive interval.
func TestKeepaliveSurvivesIdleCuttingProxy(t *testing.T) {
	old := agent.KeepaliveInterval
	agent.KeepaliveInterval = 200 * time.Millisecond
	t.Cleanup(func() { agent.KeepaliveInterval = old })

	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})
	proxyURL := idleCuttingProxy(t, strings.TrimPrefix(towerURL, "http://"), time.Second)

	c, err := molesdk.Connect(context.Background(), molesdk.Options{TowerURL: proxyURL, Token: token})
	if err != nil {
		t.Fatalf("connect through proxy: %v", err)
	}
	defer c.Close()

	select {
	case <-c.Closed():
		t.Fatal("the idle-cutting proxy dropped the agent: it sent no keepalive")
	case <-time.After(4 * time.Second):
	}
}
