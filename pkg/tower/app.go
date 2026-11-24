package tower

import (
	"cmp"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humafiber"
	"github.com/fasthttp/websocket"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/cors"
	"github.com/gofiber/fiber/v3/middleware/logger"
	"github.com/valyala/fasthttp"
)

// fastWSUpgrader upgrades fasthttp requests to websockets for the RPC channel.
var fastWSUpgrader = websocket.FastHTTPUpgrader{
	CheckOrigin: func(ctx *fasthttp.RequestCtx) bool { return true },
}

// buildApp constructs the fiber app, registers the huma REST API and the
// per-agent RPC websocket endpoints.
func (s *Server) buildApp() *fiber.App {
	app := fiber.New(s.fiberConfig())
	app.Use(logger.New(logger.Config{Next: skipRequestLog}))
	app.Get("/", handleStatus)
	app.Get("/health", handleStatus)

	// CORS is opt-in and explicit, and is only needed when the UI is served from a
	// different origin than the API: the Vite dev server, or a separately hosted
	// build. A tower with the UI embedded serves both from one origin and needs no
	// CORS at all. Wildcard origins are rejected on purpose: these endpoints are
	// credentialed, and "*" cannot be combined with credentials without letting any
	// site drive the API as the logged-in user.
	if len(s.cfg.CORSOrigins) > 0 {
		app.Use(cors.New(cors.Config{
			AllowOrigins:     s.cfg.CORSOrigins,
			AllowMethods:     []string{fiber.MethodGet, fiber.MethodPost, fiber.MethodPut, fiber.MethodPatch, fiber.MethodDelete, fiber.MethodOptions},
			AllowHeaders:     []string{"Authorization", "Content-Type"},
			AllowCredentials: true,
			MaxAge:           int((12 * time.Hour).Seconds()),
		}))
	}

	api := humafiber.New(app, huma.DefaultConfig("Mole Tower", "0.1.0"))
	api.UseMiddleware(s.authMiddleware(api))
	// Shared with the OpenAPI dump, so the document cannot omit a group the app serves.
	registerAllRoutes(s, api)

	// RPC websocket endpoints. These are raw upgrades and intentionally not
	// part of the OpenAPI document.
	app.Get("/v1/clients/:id/rpc", s.handleRPC("client"))
	app.Get("/v1/servers/:id/rpc", s.handleRPC("server"))

	// The admin UI is mounted last so every API route above wins over it. It is a
	// no-op unless the binary was built with -tags embedui.
	s.mountUI(app)

	return app
}

func handleStatus(c fiber.Ctx) error {
	return c.JSON(fiber.Map{"status": "ok"})
}

func skipRequestLog(c fiber.Ctx) bool {
	return c.Path() == "/health"
}

// fiberConfig is the tower's HTTP server configuration.
func (s *Server) fiberConfig() fiber.Config {
	return fiber.Config{
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 30 * time.Second,
		IdleTimeout:  120 * time.Second,
		// Behind an ingress the request comes from the gateway, and the client is in a
		// header, believed only from the proxies the operator listed. fiber reads
		// X-Forwarded-For from the right, past those proxies, as the server's websocket
		// listener does (transport.forwardedClient).
		TrustProxy:         len(s.cfg.TrustedProxies) > 0,
		TrustProxyConfig:   fiber.TrustProxyConfig{Proxies: s.cfg.TrustedProxies},
		ProxyHeader:        cmp.Or(s.cfg.ProxyHeader, fiber.HeaderXForwardedFor),
		EnableIPValidation: true,
	}
}
