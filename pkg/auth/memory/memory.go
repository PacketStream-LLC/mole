// Package memory provides an auth Resolver backed by a static map of bearer tokens,
// for tests and local development.
package memory

import (
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/gofiber/fiber/v3"
)

// NewResolver returns a Resolver backed by a static token to Principal map. An
// unknown token is rejected with ErrUnauthenticated. The map is copied.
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
