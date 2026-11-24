// Package memory provides an in-memory, map-backed auth Resolver. It maps a
// static set of bearer tokens to Principals with no database, which makes it
// convenient for tests, local development and small standalone deployments that
// want to model multiple distinct owners without provisioning storage.
//
// Like the other resolvers under pkg/auth/*, it is kept separate from the
// vendor-independent auth seam (github.com/PacketStream-LLC/mole/pkg/auth) so each
// implementation is easy to find and edit on its own.
package memory

import (
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/gofiber/fiber/v3"
)

// NewResolver returns a Resolver backed by a static token->Principal map. The
// token is read from the Authorization bearer header, falling back to the
// "token" query parameter for websocket clients. A token absent from the map is
// rejected with ErrUnauthenticated. The supplied map is copied so later mutation
// of the caller's map does not affect the resolver.
func NewResolver(tokens map[string]auth.Principal) auth.Resolver {
	m := make(map[string]auth.Principal, len(tokens))
	for k, v := range tokens {
		m[k] = v
	}
	return func(c fiber.Ctx) (auth.Principal, error) {
		value := auth.TokenFromRequest(c)
		if value == "" {
			return auth.Principal{}, auth.ErrUnauthenticated
		}
		p, ok := m[value]
		if !ok {
			return auth.Principal{}, auth.ErrUnauthenticated
		}
		return p, nil
	}
}
