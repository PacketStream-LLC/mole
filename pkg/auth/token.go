package auth

import (
	"strings"

	"github.com/gofiber/fiber/v3"
)

// TokenFromRequest extracts the caller's bearer token from a request. It reads
// the Authorization header first and falls back to the "token" query parameter
// for websocket clients that cannot set headers easily. It is shared by the
// resolver implementations under pkg/auth/* so they read credentials the same
// way.
func TokenFromRequest(c fiber.Ctx) string {
	if v := BearerToken(c.Get("Authorization")); v != "" {
		return v
	}
	return strings.TrimSpace(c.Query("token"))
}

// BearerToken extracts a bearer token from an Authorization header value,
// tolerating both "Bearer <tok>" and a bare token.
func BearerToken(authz string) string {
	const prefix = "Bearer "
	if strings.HasPrefix(authz, prefix) {
		return strings.TrimSpace(authz[len(prefix):])
	}
	return strings.TrimSpace(authz)
}
