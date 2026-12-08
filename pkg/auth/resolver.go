// Package auth defines how the mole tower authenticates a request. The tower
// delegates authentication and owner resolution to a Resolver and scopes resources
// by the OwnerID it returns.
package auth

import (
	"errors"

	"github.com/gofiber/fiber/v3"
)

// Profile is presentation data for an authenticated caller. Any field may be empty,
// and clients fall back to UserID. The oauth2 provider fills it from the name,
// preferred_username, email and picture claims.
type Profile struct {
	DisplayName string
	Username    string
	Email       string
	PictureURL  string
}

// Principal is the authenticated caller of a request. OwnerID is the key the tower
// scopes all resources by. Admin grants reach across all owners and is required to
// register a server.
type Principal struct {
	OwnerID      string
	ReadOwnerIDs []string
	UserID       string
	Admin        bool
	Profile      Profile
	Claims       map[string]any
}

// Resolver authenticates a request and resolves its owner. It gets the fiber.Ctx so
// an implementation can read any header it needs. Callers map ErrUnauthenticated to
// 401 and ErrForbidden to 403.
type Resolver func(c fiber.Ctx) (Principal, error)

// ErrUnauthenticated indicates the caller could not be authenticated (401).
var ErrUnauthenticated = errors.New("unauthenticated")

// ErrForbidden indicates the caller is authenticated but not allowed (403).
var ErrForbidden = errors.New("forbidden")
