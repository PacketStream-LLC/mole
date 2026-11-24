package auth

import (
	"context"
	"net/http"
)

// AuthorizeHook authorizes an outbound request to the tower.
//
// It is the client-side counterpart of the server-side Resolver: whatever a
// deployment's Resolver reads from a request, its AuthorizeHook is what puts it
// there. The hook receives the request before it is sent and may set headers or
// query parameters as needed -- a bearer token, a project id, a signature.
//
// Core deliberately does not know what a hook attaches. That is what keeps
// vendor-specific concepts (e.g. a X-Project-Id header) out of mole core while
// still letting a vendor build authorize every request.
//
// Implementations must be safe for concurrent use and should be cheap: the hook
// runs on every request, including on the RPC handshake. Returning an error aborts
// the request.
type AuthorizeHook func(ctx context.Context, req *http.Request) error

// BearerAuthorizer returns an AuthorizeHook that sets a static bearer token. It is
// the default used by deployments whose tower authenticates a plain token, and it
// is what the local provider expects.
//
// An empty token yields a hook that does nothing, so an unauthenticated client
// still works against a tower that permits it.
func BearerAuthorizer(token string) AuthorizeHook {
	return func(_ context.Context, req *http.Request) error {
		if token == "" {
			return nil
		}
		req.Header.Set("Authorization", "Bearer "+token)
		return nil
	}
}

// TokenSourceAuthorizer returns an AuthorizeHook that fetches a bearer token per
// request, so a build backed by OIDC can transparently refresh it. next is called
// for each request and should return the current access token.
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

// ChainAuthorizers composes hooks in order, stopping at the first error. It lets a
// vendor add its own values on top of a token hook without reimplementing it.
// Nil hooks are skipped.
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
