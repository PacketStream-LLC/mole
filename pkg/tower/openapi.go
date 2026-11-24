package tower

import (
	"encoding/json"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humafiber"
	"github.com/gofiber/fiber/v3"
)

// Provider returns the name of the auth provider supplying this tower's resolver
// and ownership store.
func (s *Server) Provider() string { return s.activeProvider }

// OpenAPI returns the tower's OpenAPI 3.1 document as indented JSON.
//
// It registers the routes against a throwaway app purely to build the schema, so
// no database, no provider and no listener are needed. The admin UI generates its
// API types from this output, which keeps the client's view of the API and the
// server's implementation from drifting.
func OpenAPI() ([]byte, error) {
	// A zero Server is enough: registration only reads the handler signatures to
	// derive schemas, it never invokes them.
	s := &Server{}
	api := humafiber.New(fiber.New(), huma.DefaultConfig("Mole Tower", "0.1.0"))
	registerAllRoutes(s, api)
	return json.MarshalIndent(api.OpenAPI(), "", "  ")
}

// registerAllRoutes wires every API group onto api.
//
// It is shared by the live app and the OpenAPI dump so the two cannot disagree. They
// used to hold separate lists, and a group added to one was silently missing from the
// other -- which does not fail a build or a test, it just leaves the generated client
// unable to call an endpoint that exists.
//
// Every group is registered unconditionally. The document describes the API surface;
// whether a particular deployment can serve a group is a runtime question, answered
// with 501 by the handlers themselves.
func registerAllRoutes(s *Server, api huma.API) {
	s.registerAuthRoutes(api)
	s.registerRoutes(api)
	s.registerManagementRoutes(api)
	s.registerUserRoutes(api)
	s.registerTokenRoutes(api)
	s.registerTunnelRoutes(api)
	s.registerTrafficRoutes(api)
}
