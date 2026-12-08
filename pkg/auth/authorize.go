package auth

import (
	"context"
	"net/http"
)

// AuthorizeHook authorizes an outbound request to the tower by setting whatever the
// deployment's Resolver reads: a bearer token, a project id, a signature. It runs on
// every request, so it must be cheap and safe for concurrent use. An error aborts
// the request.
type AuthorizeHook func(ctx context.Context, req *http.Request) error

// BearerAuthorizer returns an AuthorizeHook that sets a static bearer token. An
// empty token yields a hook that does nothing.
func BearerAuthorizer(token string) AuthorizeHook {
	return func(_ context.Context, req *http.Request) error {
		if token == "" {
			return nil
		}
		req.Header.Set("Authorization", "Bearer "+token)
		return nil
	}
}

// TokenSourceAuthorizer returns an AuthorizeHook that calls next for the current
// access token on every request, so the source can refresh it.
func TokenSourceAuthorizer(next func(ctx context.Context) (string, error)) AuthorizeHook {
	return func(ctx context.Context, req *http.Request) error {
		token, err := next(ctx)
		if err != nil {
			return err
		}
		if token == "" {
			return nil
		}
		req.Header.Set("Authorization", "Bearer "+token)
		return nil
	}
}

// ChainAuthorizers composes hooks in order, stopping at the first error. Nil hooks
// are skipped.
func ChainAuthorizers(hooks ...AuthorizeHook) AuthorizeHook {
	return func(ctx context.Context, req *http.Request) error {
		for _, h := range hooks {
			if h == nil {
				continue
			}
			if err := h(ctx, req); err != nil {
				return err
			}
		}
		return nil
	}
}
