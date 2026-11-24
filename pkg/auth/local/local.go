// Package local provides the database-backed auth Resolver that mole ships as
// its default for local development, testing and standalone deployments. It
// authenticates callers against a Token table keyed by a bearer token and binds
// each token to an owner and user identity.
//
// This package is deliberately separate from the vendor-independent auth seam
// (github.com/PacketStream-LLC/mole/pkg/auth): the tower only depends on the seam, while
// real deployments inject their own Resolver (e.g. one resolving an owner from a
// X-Project-Id header) via tower.WithResolver and never link this package.
package local

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// Token authenticates an agent against the tower and binds the caller to an owner
// and user identity. It backs the local Resolver.
type Token struct {
	ID uint `gorm:"primaryKey"`
	// Sizes are explicit because this schema also runs on MySQL, where an unsized
	// string becomes a longtext. See internal/model for the reasoning behind 191.
	Value   string `gorm:"uniqueIndex;size:191"`
	OwnerID string `gorm:"index;size:191"`
	UserID  string `gorm:"index;size:191"`
	// Admin makes this token an administrative credential: global reach plus the
	// operations that require it (registering a server, minting tokens).
	Admin bool
	// Label is an operator-facing note, so a listing says which agent a token is for.
	Label     string `gorm:"size:191"`
	CreatedAt time.Time
}

// NewResolver migrates this package's tables and returns a Resolver backed by them.
//
// It accepts two kinds of bearer credential, because agents and humans authenticate
// differently in a standalone deployment:
//
//   - an agent Token, a long-lived value bound directly to an owner. This is what a
//     server uses, and what --bootstrap-token seeds (as an admin token).
//   - a user Session, issued by a username/password sign-in (see SignIn). Its owner
//     is the user's own id, so a person owns what they create. This is how a CLIENT
//     authenticates: `mole login` exchanges a password for one.
//
// Agent tokens are checked first: they are the hot path, since every agent request
// carries one. Unknown or missing credentials are rejected with ErrUnauthenticated.
//
// The database handle may be shared with the tower's resource database; this package
// owns only its own tables and their migration.
func NewResolver(db *gorm.DB) (auth.Resolver, error) {
	if err := db.AutoMigrate(&Token{}, &User{}, &Session{}); err != nil {
		return nil, err
	}
	return newResolver(db, nil), nil
}

// newResolver builds the resolver, optionally honouring a live seed credential.
//
// The seed token is checked LAST, after the stored credentials. It is the credential
// of an unprovisioned instance, so it must never shadow a real one: an operator who
// configured a value that happens to collide with a minted token would otherwise find
// the wrong principal resolved.
func newResolver(db *gorm.DB, seed *SeedCredential) auth.Resolver {
	return func(c fiber.Ctx) (auth.Principal, error) {
		value := auth.TokenFromRequest(c)
		if value == "" {
			return auth.Principal{}, auth.ErrUnauthenticated
		}

		var tok Token
		if err := db.Where("value = ?", value).First(&tok).Error; err == nil {
			return auth.Principal{OwnerID: tok.OwnerID, UserID: tok.UserID, Admin: tok.Admin}, nil
		}

		if user, ok := lookupSession(db, value); ok {
			return auth.Principal{
				OwnerID: user.ID,
				UserID:  user.ID,
				Admin:   user.Admin,
				Profile: auth.Profile{
					Username: user.Username,
				},
				Claims: map[string]any{"username": user.Username},
			}, nil
		}

		if seed.Matches(value) {
			return seed.Principal(), nil
		}

		return auth.Principal{}, auth.ErrUnauthenticated
	}
}

// SeedToken inserts a token with a known value, bound to an owner and user, if it
// does not already exist. It is idempotent.
//
// This is a PROVISIONING helper: it writes a durable agent credential. The initial
// seed token is not one of these -- it is held in memory and never persisted (see
// seed.go) -- so this is for tests and for an operator pre-loading a known value.
//
// An existing row is left exactly as it is, including its admin flag, so re-running
// it cannot re-grant a privilege that was deliberately revoked.
func SeedToken(db *gorm.DB, value, ownerID, userID string, admin bool) error {
	tok := Token{Value: value, OwnerID: ownerID, UserID: userID, Admin: admin, Label: "bootstrap"}
	return db.Where(Token{Value: value}).FirstOrCreate(&tok).Error
}

// CreateToken mints a new agent token bound to an owner. The returned plaintext is
// the credential; the caller must show it to the operator, since nothing recovers it
// from a listing.
func CreateToken(db *gorm.DB, ownerID, userID, label string, admin bool) (string, *Token, error) {
	if strings.TrimSpace(ownerID) == "" && !admin {
		return "", nil, fmt.Errorf("local: an owner is required for a non-admin token")
	}
	value := newSecret("mat") // mole agent token
	tok := Token{
		Value:   value,
		OwnerID: strings.TrimSpace(ownerID),
		UserID:  strings.TrimSpace(userID),
		Admin:   admin,
		Label:   strings.TrimSpace(label),
	}
	if err := db.Create(&tok).Error; err != nil {
		return "", nil, fmt.Errorf("local: create token: %w", err)
	}
	return value, &tok, nil
}

// ListTokens returns every agent token, newest first. Token values are NOT included:
// the struct's Value field is cleared so a listing cannot hand out credentials.
func ListTokens(db *gorm.DB) ([]Token, error) {
	var tokens []Token
	if err := db.Order("id desc").Find(&tokens).Error; err != nil {
		return nil, err
	}
	for i := range tokens {
		tokens[i].Value = ""
	}
	return tokens, nil
}

// ErrTokenNotFound is returned when no agent token matches.
var ErrTokenNotFound = errors.New("local: no such token")

// RevokeToken deletes an agent token by its row id.
func RevokeToken(db *gorm.DB, id uint) error {
	res := db.Where("id = ?", id).Delete(&Token{})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrTokenNotFound
	}
	return nil
}
