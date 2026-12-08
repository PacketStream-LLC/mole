package local

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
)

// SessionTTL is how long a password sign-in stays valid. Short enough that a leaked
// token expires on its own, long enough not to interrupt a working session.
const SessionTTL = 12 * time.Hour

// Entropy of the random values this package mints. An id is a handle and only has to
// avoid collisions. A secret is the credential itself, so it is sized to put brute
// force out of reach.
const (
	idBytes     = 12
	secretBytes = 32
)

// newID returns a prefixed random identifier for a database row. Not for
// credentials; see newSecret.
func newID(prefix string) string {
	return prefix + "_" + randomString(idBytes)
}

// newSecret returns a prefixed bearer credential. It is separate from newID so
// changing an identifier's size cannot weaken a credential.
func newSecret(prefix string) string {
	return prefix + "_" + randomString(secretBytes)
}

func randomString(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		// A non-random credential would be a security bug, so panic.
		panic("local: crypto/rand unavailable: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(buf)
}

// hashToken returns the stored form of a bearer token. Tokens are kept hashed so a
// database dump cannot be replayed as credentials.
func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// SignIn verifies a username and password and issues a session token. Only the
// token's hash is stored. An unknown user and a wrong password both yield
// ErrInvalidCredentials and take comparable time.
func SignIn(db *gorm.DB, username, password string) (token string, u *User, err error) {
	name := strings.ToLower(strings.TrimSpace(username))

	var user User
	lookupErr := db.Where("username = ?", name).First(&user).Error
	if lookupErr != nil && !errors.Is(lookupErr, gorm.ErrRecordNotFound) {
		return "", nil, lookupErr
	}
	found := lookupErr == nil

	// Verify against dummyHash for an unknown user, so both paths cost the same.
	stored := user.PasswordHash
	if !found {
		stored = dummyHash
	}
	if !verifyPassword(stored, password) || !found {
		return "", nil, ErrInvalidCredentials
	}

	raw := newSecret("mst") // mole session token
	session := Session{
		ID:        newID("ses"),
		TokenHash: hashToken(raw),
		UserID:    user.ID,
		ExpiresAt: time.Now().Add(SessionTTL),
	}
	if err := db.Create(&session).Error; err != nil {
		return "", nil, fmt.Errorf("local: create session: %w", err)
	}
	return raw, &user, nil
}

// dummyHash is an Argon2id hash of a random value, generated at init so it is a
// valid hash that cannot short-circuit the comparison.
var dummyHash = mustHash(newID("nobody"))

func mustHash(s string) string {
	h, err := hashPassword(s)
	if err != nil {
		panic("local: cannot build dummy hash: " + err.Error())
	}
	return h
}

// SignOut revokes a session token. Revoking an unknown token is not an error.
func SignOut(db *gorm.DB, token string) error {
	return db.Where("token_hash = ?", hashToken(token)).Delete(&Session{}).Error
}

// lookupSession resolves a bearer token to its user. Expired sessions are deleted as
// they are found, so the table does not grow without bound.
func lookupSession(db *gorm.DB, token string) (*User, bool) {
	var session Session
	if err := db.Where("token_hash = ?", hashToken(token)).First(&session).Error; err != nil {
		return nil, false
	}
	if time.Now().After(session.ExpiresAt) {
		db.Delete(&session)
		return nil, false
	}
	var user User
	if err := db.Where("id = ?", session.UserID).First(&user).Error; err != nil {
		// The account was deleted while a session remained; treat as signed out.
		return nil, false
	}
	return &user, true
}
