package tower

import (
	"encoding/json"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humafiber"
	"github.com/gofiber/fiber/v3"
)

// Provider returns the name of the active auth provider.
func (s *Server) Provider() string { return s.activeProvider }

// OpenAPI returns the tower's OpenAPI 3.1 document as indented JSON. It needs no
// database, provider or listener. The admin UI generates its API types from it.
func OpenAPI() ([]byte, error) {
	// Registration only reads handler signatures and never invokes them, so a zero
	// Server is enough.
	s := &Server{}
	api := humafiber.New(fiber.New(), huma.DefaultConfig("Mole Tower", "0.1.0"))
	registerAllRoutes(s, api)
	return json.MarshalIndent(api.OpenAPI(), "", "  ")
}

// registerAllRoutes is shared by the live app and the OpenAPI dump so the two cannot
// disagree. Every group is registered unconditionally; a deployment that cannot
// serve one answers 501.
func registerAllRoutes(s *Server, api huma.API) {
	s.registerAuthRoutes(api)
	s.registerRoutes(api)
	s.registerManagementRoutes(api)
	s.registerUserRoutes(api)
	s.registerTokenRoutes(api)
	s.registerTunnelRoutes(api)
	s.registerTrafficRoutes(api)
	s.registerZeroRatingRoutes(api)
}
