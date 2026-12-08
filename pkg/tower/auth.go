package tower

import (
	"context"
	"errors"

	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humafiber"
	"github.com/gofiber/fiber/v3"
)

type principalCtxKey struct{}

// tokenCtxKey holds the raw bearer credential, so sign-out revokes the one that
// authenticated the request.
type tokenCtxKey struct{}

// publicOperations are reachable without credentials, because they are how a caller
// obtains them. The list is keyed on operation id so a new public route has to be
// named here; a path prefix would exempt future routes by accident.
var publicOperations = map[string]bool{
	"auth-signin": true,
	// auth-methods lets a UI discover how to sign in before it can authenticate.
	"auth-methods": true,
	// client-auth-methods is the same for a mole client, which signs in apart.
	"client-auth-methods": true,
	// auth-token exchanges an authorization code before the caller holds a token.
	"auth-token": true,
}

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

// resolvePrincipal is shared by the REST middleware and the RPC upgrade, so every
// caller authenticates the same way.
func (s *Server) resolvePrincipal(c fiber.Ctx) (auth.Principal, error) {
	return s.resolver(c)
}

func principalFromContext(ctx context.Context) auth.Principal {
	if p, ok := ctx.Value(principalCtxKey{}).(auth.Principal); ok {
		return p
	}
	return auth.Principal{}
}

func tokenFromContext(ctx context.Context) string {
	if t, ok := ctx.Value(tokenCtxKey{}).(string); ok {
		return t
	}
	return ""
}
