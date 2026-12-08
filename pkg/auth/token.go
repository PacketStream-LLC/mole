package auth

import (
	"strings"

	"github.com/gofiber/fiber/v3"
)

// TokenFromRequest returns the caller's bearer token: the Authorization header, or
// the "token" query parameter for websocket clients that cannot set headers.
func TokenFromRequest(c fiber.Ctx) string {
	if v := BearerToken(c.Get("Authorization")); v != "" {
		return v
	}
	return strings.TrimSpace(c.Query("token"))
}

// BearerToken extracts the token from an Authorization header value, accepting
// "Bearer <tok>" or a bare token.
func BearerToken(authz string) string {
	const prefix = "Bearer "
	if strings.HasPrefix(authz, prefix) {
		return strings.TrimSpace(authz[len(prefix):])
	}
	return strings.TrimSpace(authz)
}
