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

// Entropy for the two kinds of random value this package mints.
//
// They are deliberately different sizes because they defend against different things.
// An ID is a handle: it is stored, logged and passed around, and guessing one grants
// nothing, so 96 bits is ample to avoid collisions. A SECRET is the credential itself,
// and the only thing standing between an attacker and an account -- so it gets 256
// bits, which puts brute force beyond reach regardless of how fast the endpoint is or
// how long the token lives.
//
// Using one size for both was the earlier mistake: it sized a bearer token by what an
// identifier needs.
const (
	idBytes     = 12
	secretBytes = 32
)

// newID returns a prefixed random identifier for a database row. The prefix makes ids
// self-describing in logs and rows.
//
// NOT for credentials -- see newSecret.
func newID(prefix string) string {
	return prefix + "_" + randomString(idBytes)
}

// newSecret returns a prefixed bearer credential.
//
// It is separate from newID so the entropy of a credential cannot be changed by
// somebody adjusting an identifier, and so a call site reads as minting a secret
// rather than naming a row.
func newSecret(prefix string) string {
	return prefix + "_" + randomString(secretBytes)
}

func randomString(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		// crypto/rand failing is not a recoverable condition; a non-random value here
		// would be a security bug, so panicking is the honest response.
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

// SignIn verifies a username and password and issues a session token.
//
// The returned token is the only time the plaintext exists; only its hash is
// stored. An unknown user and a wrong password both yield ErrInvalidCredentials, and
// the password is verified even for an unknown user so the two paths take
// comparable time and cannot be distinguished by timing.
func SignIn(db *gorm.DB, username, password string) (token string, u *User, err error) {
	name := strings.ToLower(strings.TrimSpace(username))

	var user User
	lookupErr := db.Where("username = ?", name).First(&user).Error
	if lookupErr != nil && !errors.Is(lookupErr, gorm.ErrRecordNotFound) {
		return "", nil, lookupErr
	}
	found := lookupErr == nil

	// Always run a verification so the work is comparable whether or not the user
	// exists. The dummy hash below is a valid Argon2id encoding of an unguessable
	// value, so the comparison cost matches the real path.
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

// dummyHash is an Argon2id hash of a random value, used to equalise the cost of
// sign-in attempts for non-existent users. It is generated once at init so it is a
// genuinely valid hash rather than a hand-written constant that might parse-fail
// and short-circuit the comparison.
var dummyHash = mustHash(newID("nobody"))

func mustHash(s string) string {
	h, err := hashPassword(s)
	if err != nil {
		panic("local: cannot build dummy hash: " + err.Error())
	}
	return h
}

// SignOut revokes a session token. Revoking an unknown token is not an error: the
// caller's intent (no longer being signed in) is satisfied either way.
func SignOut(db *gorm.DB, token string) error {
	return db.Where("token_hash = ?", hashToken(token)).Delete(&Session{}).Error
}

// lookupSession resolves a bearer token to its user, rejecting expired sessions and
// deleting them as it goes so the table does not grow without bound.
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
