package tower

import (
	"io"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"

	"github.com/PacketStream-LLC/mole/pkg/config"
)

// The tower takes the client as the server's websocket listener does: only from a
// trusted proxy, and X-Forwarded-For read from the right, so an address the client
// wrote itself on the left is never taken. fiber's TrustProxy does this; the test
// pins it, since the tower's request log depends on it.
func TestTowerResolvesTheClientFromTheRight(t *testing.T) {
	ip := func(cfg config.TowerConfig, xff ...string) string {
		t.Helper()
		s := &Server{cfg: cfg}
		app := fiber.New(s.fiberConfig())
		app.Get("/", func(c fiber.Ctx) error { return c.SendString(c.IP()) })
		req := httptest.NewRequest("GET", "/", nil)
		for _, v := range xff {
			header := cfg.ProxyHeader
			if header == "" {
				header = "X-Forwarded-For"
			}
			req.Header.Add(header, v)
		}
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		return string(body)
	}

	// app.Test's connection comes from 0.0.0.0, which plays the gateway here.
	gateway := []string{"0.0.0.0/32", "10.0.0.0/8"}
	cases := []struct {
		name string
		cfg  config.TowerConfig
		xff  []string
		want string
	}{
		{"the gateway's appended client", config.TowerConfig{TrustedProxies: gateway}, []string{"203.0.113.7"}, "203.0.113.7"},
		{"a forged entry left of it", config.TowerConfig{TrustedProxies: gateway}, []string{"198.51.100.66, 203.0.113.7"}, "203.0.113.7"},
		{"past a trusted hop", config.TowerConfig{TrustedProxies: gateway}, []string{"198.51.100.66, 203.0.113.7, 10.1.2.3"}, "203.0.113.7"},
		{"no trusted proxies", config.TowerConfig{}, []string{"203.0.113.7"}, "0.0.0.0"},
		{"not from a trusted proxy", config.TowerConfig{TrustedProxies: []string{"10.0.0.0/8"}}, []string{"203.0.113.7"}, "0.0.0.0"},
		{"Cloudflare's single address", config.TowerConfig{TrustedProxies: gateway, ProxyHeader: "CF-Connecting-IP"}, []string{"203.0.113.8"}, "203.0.113.8"},
	}
	for _, c := range cases {
		if got := ip(c.cfg, c.xff...); got != c.want {
			t.Errorf("%s: c.IP() = %q, want %q", c.name, got, c.want)
		}
	}
}
