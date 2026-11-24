// Package auth defines the authentication seam for the mole tower. The tower
// does NOT decide ownership itself: it delegates authentication and owner
// resolution to a Resolver callback. In real deployments a vendor supplies a
// Resolver that calls an external access microservice; the tower only uses the
// returned OwnerID to scope its resources.
package auth

import (
	"errors"

	"github.com/gofiber/fiber/v3"
)

// Profile is provider-neutral presentation data for an authenticated caller.
// Custom providers may populate any verified fields; missing fields are valid, and
// clients fall back to UserID or a generic authenticated-session label. The generic
// OAuth2 provider maps the standard name, preferred_username, email, and picture
// claims. Email is available only when the issuer includes that claim, normally after
// the client requests the email scope. Claims remains available to handlers and
// provider integrations that need provider-specific data.
type Profile struct {
	DisplayName string
	Username    string
	Email       string
	PictureURL  string
}

// Principal is the authenticated caller resolved for a request. OwnerID is the
// single key the tower scopes all resources by. UserID identifies the acting
// user (may be empty). Admin is the tower's only source of global read/reach across
// all owners, and is what registering a server requires; a resolver sets it
// for administrative credentials and trusted service callers. Profile carries
// normalized presentation data, while Claims carries arbitrary auth state for
// handlers and provider integrations.
type Principal struct {
	OwnerID      string
	ReadOwnerIDs []string
	UserID       string
	Admin        bool
	Profile      Profile
	Claims       map[string]any
}

// Resolver authenticates a request and resolves its owner. It receives the
// fiber.Ctx so a vendor implementation can read whatever it needs (e.g. the
// X-Project-Id header plus the Authorization bearer token), call its access
// microservice to verify the user may access that project, and return
// Principal{OwnerID: <that project id>}. Returning an error denies the request;
// callers map ErrUnauthenticated to 401 and ErrForbidden to 403.
type Resolver func(c fiber.Ctx) (Principal, error)

// ErrUnauthenticated indicates the caller could not be authenticated (401).
var ErrUnauthenticated = errors.New("unauthenticated")

// ErrForbidden indicates the caller is authenticated but not allowed (403).
var ErrForbidden = errors.New("forbidden")
