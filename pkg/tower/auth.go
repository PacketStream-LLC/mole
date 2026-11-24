package tower

import (
	"context"
	"errors"

	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humafiber"
	"github.com/gofiber/fiber/v3"
)

// principalCtxKey is the huma context key under which the resolved Principal is
// stored by the auth middleware so handlers can read it.
type principalCtxKey struct{}

// tokenCtxKey is the huma context key under which the raw bearer credential is
// stored. Only sign-out uses it, so that revoking a credential always targets the one
// that authenticated the request rather than an arbitrary value from the body.
type tokenCtxKey struct{}

// publicOperations are the operation ids that must be reachable WITHOUT credentials,
// because they are how a caller obtains credentials in the first place.
//
// This is an explicit allow-list keyed on operation id rather than a path prefix:
// a prefix rule silently exempts any future route that happens to match, whereas a
// new public route here has to be named deliberately.
var publicOperations = map[string]bool{
	"auth-signin": true,
	// auth-methods lets a UI discover how to sign in before it can authenticate.
	"auth-methods": true,
	// client-auth-methods is the same for a mole client, which signs in apart.
	"client-auth-methods": true,
	// auth-token exchanges an authorization code for a token, which by definition
	// happens before the caller holds one.
	"auth-token": true,
}

// authMiddleware returns a huma middleware that unwraps the fiber.Ctx, runs the
// configured resolver and either aborts with 401/403 or stores the resolved
// Principal in the huma context for handlers to read.
func (s *Server) authMiddleware(api huma.API) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		if publicOperations[ctx.Operation().OperationID] {
			next(ctx)
			return
		}

		c := humafiber.Unwrap(ctx)

		p, err := s.resolver(c)
		if err != nil {
			status := 401
			msg := "unauthenticated"
			if errors.Is(err, auth.ErrForbidden) {
				status, msg = 403, "forbidden"
			}
			_ = huma.WriteErr(api, ctx, status, msg)
			return
		}
		ctx = huma.WithValue(ctx, principalCtxKey{}, p)
		ctx = huma.WithValue(ctx, tokenCtxKey{}, auth.TokenFromRequest(c))
		next(ctx)
	}
}

// resolvePrincipal authenticates a request through the provider's bearer-token
// resolver. It is the single entry point shared by the REST auth middleware and the
// RPC upgrade, so every caller authenticates through the same door.
func (s *Server) resolvePrincipal(c fiber.Ctx) (auth.Principal, error) {
	return s.resolver(c)
}

// principalFromContext returns the Principal stored by the auth middleware.
func principalFromContext(ctx context.Context) auth.Principal {
	if p, ok := ctx.Value(principalCtxKey{}).(auth.Principal); ok {
		return p
	}
	return auth.Principal{}
}

// tokenFromContext returns the raw bearer credential that authenticated the request.
func tokenFromContext(ctx context.Context) string {
	if t, ok := ctx.Value(tokenCtxKey{}).(string); ok {
		return t
	}
	return ""
}
