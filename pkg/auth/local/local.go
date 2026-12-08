// Package local provides the database-backed auth provider mole ships by default.
// It authenticates agent tokens and user sessions and scopes resources by owner_id.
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

// Token is an agent credential bound to an owner and user.
type Token struct {
	ID uint `gorm:"primaryKey"`
	// Sizes are explicit because the schema also runs on MySQL, where an unsized string
	// becomes a longtext. See internal/model for 191.
	Value   string `gorm:"uniqueIndex;size:191"`
	OwnerID string `gorm:"index;size:191"`
	UserID  string `gorm:"index;size:191"`
	// Admin grants global reach and the operations that need it: registering a server,
	// minting tokens.
	Admin bool
	// Label is an operator's note on which agent the token is for.
	Label     string `gorm:"size:191"`
	CreatedAt time.Time
}

// NewResolver migrates this package's tables and returns a Resolver backed by them.
// It accepts an agent Token, bound directly to an owner, or a user Session from a
// password sign-in, whose owner is the user's own id. Tokens are checked first, since
// every agent request carries one.
func NewResolver(db *gorm.DB) (auth.Resolver, error) {
	if err := db.AutoMigrate(&Token{}, &User{}, &Session{}); err != nil {
		return nil, err
	}
	return newResolver(db, nil), nil
}

// newResolver checks the seed token last, so it never shadows a stored credential
// with the same value.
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
			// Checked on use, so an admin created at any time retires the seed token.
			// A failed lookup denies without disarming.
			admin, err := HasAdmin(db)
			if err != nil {
				return auth.Principal{}, auth.ErrUnauthenticated
			}
			if admin {
				seed.Disarm()
				return auth.Principal{}, auth.ErrUnauthenticated
			}
			return seed.Principal(), nil
		}

		return auth.Principal{}, auth.ErrUnauthenticated
	}
}

// SeedToken inserts a token with a known value if it does not already exist, for
// tests and for pre-loading a credential. An existing row is left as it is, admin
// flag included, so a rerun cannot re-grant a revoked privilege.
func SeedToken(db *gorm.DB, value, ownerID, userID string, admin bool) error {
	tok := Token{Value: value, OwnerID: ownerID, UserID: userID, Admin: admin, Label: "bootstrap"}
	return db.Where(Token{Value: value}).FirstOrCreate(&tok).Error
}

// CreateToken mints an agent token bound to an owner. The returned plaintext is the
// credential and cannot be recovered later.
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

// ListTokens returns every agent token, newest first, with Value cleared so a
// listing cannot hand out credentials.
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
