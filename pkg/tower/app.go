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

var fastWSUpgrader = websocket.FastHTTPUpgrader{
	CheckOrigin: func(ctx *fasthttp.RequestCtx) bool { return true },
}

func (s *Server) buildApp() *fiber.App {
	app := fiber.New(s.fiberConfig())
	app.Use(logger.New(logger.Config{Next: skipRequestLog}))
	app.Get("/", handleStatus)
	app.Get("/health", handleStatus)
	app.Get("/install.sh", s.handleInstallScript)
	app.Get("/install.ps1", s.handleInstallPowerShell)

	// CORS is needed only when the UI is served from another origin, such as the Vite
	// dev server. New refuses wildcard origins because these endpoints are credentialed.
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

	// Raw upgrades, so not in the OpenAPI document.
	app.Get("/v1/clients/:id/rpc", s.handleRPC("client"))
	app.Get("/v1/servers/:id/rpc", s.handleRPC("server"))

	// Mounted last so every API route wins over the UI.
	s.mountUI(app)

	return app
}

func handleStatus(c fiber.Ctx) error {
	return c.JSON(fiber.Map{"status": "ok"})
}

func skipRequestLog(c fiber.Ctx) bool {
	return c.Path() == "/health"
}

func (s *Server) fiberConfig() fiber.Config {
	return fiber.Config{
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 30 * time.Second,
		IdleTimeout:  120 * time.Second,
		// Behind an ingress the client is in a header, believed only from the listed
		// proxies. fiber reads X-Forwarded-For from the right, past those proxies, as
		// transport.forwardedClient does.
		TrustProxy:         len(s.cfg.TrustedProxies) > 0,
		TrustProxyConfig:   fiber.TrustProxyConfig{Proxies: s.cfg.TrustedProxies},
		ProxyHeader:        cmp.Or(s.cfg.ProxyHeader, fiber.HeaderXForwardedFor),
		EnableIPValidation: true,
	}
}
