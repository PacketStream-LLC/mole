package local

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"
	"gorm.io/gorm"
)

// User is a local account that signs in with a username and password.
//
// Ownership is per-user: a user's OwnerID is their own id, so resources they create
// are scoped to them. That is the whole point of the local provider -- no external
// authority is involved, which makes it right for standalone deployments and wrong
// for anything that needs shared or delegated ownership.
type User struct {
	ID       string `gorm:"primaryKey;size:64"`
	Username string `gorm:"uniqueIndex;size:191"`
	// PasswordHash is an encoded Argon2id hash, never a plaintext or reversible
	// value. See hashPassword for the format. Sized so it does not become a longtext
	// on MySQL; the encoded form is well under 255 characters.
	PasswordHash string `gorm:"size:255"`
	// Admin grants global reach, mirroring Principal.Admin.
	Admin     bool
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Session is a bearer token issued by a successful password sign-in. Tokens are
// stored hashed: a leaked database must not yield usable credentials.
type Session struct {
	ID string `gorm:"primaryKey;size:64"`
	// TokenHash is the SHA-256 of the bearer token, hex encoded: 64 characters.
	TokenHash string `gorm:"uniqueIndex;size:64"`
	UserID    string `gorm:"index;size:64"`
	ExpiresAt time.Time
	CreatedAt time.Time
}

// ErrInvalidCredentials is returned for an unknown user or a wrong password. It is
// deliberately identical for both so the response cannot be used to enumerate
// usernames.
var ErrInvalidCredentials = errors.New("local: invalid username or password")

// Argon2id parameters. These follow the OWASP baseline for interactive logins: 64
// MiB of memory with one iteration and four lanes. Memory-hardness is what makes an
// offline attack on a stolen hash expensive.
const (
	argonTime    = 1
	argonMemory  = 64 * 1024
	argonThreads = 4
	argonKeyLen  = 32
	saltLen      = 16
)

// hashPassword returns an encoded Argon2id hash in the standard PHC string format,
// so the parameters travel with the hash and can be changed later without
// invalidating existing passwords.
func hashPassword(password string) (string, error) {
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("local: generate salt: %w", err)
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key),
	), nil
}

// verifyPassword reports whether password matches the encoded hash. It re-derives
// using the parameters recorded in the hash, and compares in constant time so the
// comparison itself leaks nothing.
func verifyPassword(encoded, password string) bool {
	parts := strings.Split(encoded, "$")
	// "", "argon2id", "v=19", "m=...,t=...,p=...", salt, key
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false
	}
	var memory uint32
	var iterations uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &iterations, &threads); err != nil {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil {
		return false
	}
	got := argon2.IDKey([]byte(password), salt, iterations, memory, threads, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}

// CreateUser adds a local account. It fails when the username already exists rather
// than silently updating a password, which would be a privilege-escalation footgun.
func CreateUser(db *gorm.DB, username, password string, admin bool) (*User, error) {
	if strings.TrimSpace(username) == "" {
		return nil, fmt.Errorf("local: username is required")
	}
	if len(password) < 8 {
		return nil, fmt.Errorf("local: password must be at least 8 characters")
	}
	hash, err := hashPassword(password)
	if err != nil {
		return nil, err
	}
	u := &User{
		ID:           newID("usr"),
		Username:     strings.ToLower(strings.TrimSpace(username)),
		PasswordHash: hash,
		Admin:        admin,
	}
	if err := db.Create(u).Error; err != nil {
		return nil, fmt.Errorf("local: create user %q: %w", username, err)
	}
	return u, nil
}

// EnsureUser creates the account when absent and is idempotent, for seeding an
// initial admin on startup. An existing account's password is left untouched: a
// restart must not silently reset a password the operator has since changed.
func EnsureUser(db *gorm.DB, username, password string, admin bool) (*User, error) {
	var existing User
	err := db.Where("username = ?", strings.ToLower(strings.TrimSpace(username))).First(&existing).Error
	if err == nil {
		return &existing, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	return CreateUser(db, username, password, admin)
}

// SetPassword replaces a user's password and revokes their existing sessions, so a
// password change actually ends access from anywhere already signed in.
func SetPassword(db *gorm.DB, username, password string) error {
	if len(password) < 8 {
		return fmt.Errorf("local: password must be at least 8 characters")
	}
	hash, err := hashPassword(password)
	if err != nil {
		return err
	}
	name := strings.ToLower(strings.TrimSpace(username))

	return db.Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&User{}).Where("username = ?", name).Update("password_hash", hash)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return fmt.Errorf("local: no such user %q", username)
		}
		var u User
		if err := tx.Where("username = ?", name).First(&u).Error; err != nil {
			return err
		}
		return tx.Where("user_id = ?", u.ID).Delete(&Session{}).Error
	})
}

// ErrUserNotFound is returned when no account matches. Callers map it to a 404.
var ErrUserNotFound = errors.New("local: no such user")

// GetUser looks up a single account by id.
func GetUser(db *gorm.DB, id string) (*User, error) {
	var u User
	if err := db.Where("id = ?", id).First(&u).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrUserNotFound
		}
		return nil, err
	}
	return &u, nil
}

// FindUser looks up a single account by username, applying the same normalization
// used on write so lookups are case-insensitive.
func FindUser(db *gorm.DB, username string) (*User, error) {
	var u User
	name := strings.ToLower(strings.TrimSpace(username))
	if err := db.Where("username = ?", name).First(&u).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("%w %q", ErrUserNotFound, username)
		}
		return nil, err
	}
	return &u, nil
}

// SetPasswordByID replaces a user's password by id, revoking their sessions for
// the same reason SetPassword does. The API works in ids because that is what a
// client holds after listing; the CLI works in usernames because that is what an
// operator types.
func SetPasswordByID(db *gorm.DB, id, password string) error {
	if len(password) < 8 {
		return fmt.Errorf("local: password must be at least 8 characters")
	}
	hash, err := hashPassword(password)
	if err != nil {
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&User{}).Where("id = ?", id).Update("password_hash", hash)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrUserNotFound
		}
		return tx.Where("user_id = ?", id).Delete(&Session{}).Error
	})
}

// SetAdmin grants or revokes admin on an account.
//
// Revoking also drops the user's sessions. The Principal is rebuilt from the live
// row on every request, so this is not strictly required for correctness -- but a
// demotion that leaves the session alive reads as "still signed in with the old
// powers" to an operator, and the cost of being unambiguous is one delete.
//
// The last admin cannot be demoted: an instance with no admin has no way to
// create one back through the API, which would need database surgery to undo.
func SetAdmin(db *gorm.DB, id string, admin bool) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var u User
		if err := tx.Where("id = ?", id).First(&u).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrUserNotFound
			}
			return err
		}
		if u.Admin && !admin {
			if err := ensureNotLastAdmin(tx, id); err != nil {
				return err
			}
		}
		if err := tx.Model(&User{}).Where("id = ?", id).Update("admin", admin).Error; err != nil {
			return err
		}
		if !admin {
			return tx.Where("user_id = ?", id).Delete(&Session{}).Error
		}
		return nil
	})
}

// DeleteUser removes an account and its sessions in one transaction. An orphaned
// session already reads as signed out (lookupSession joins to the user), but
// leaving rows behind for a deleted account is untidy at best.
//
// Deleting the last admin is refused for the same reason demoting them is.
func DeleteUser(db *gorm.DB, id string) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var u User
		if err := tx.Where("id = ?", id).First(&u).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrUserNotFound
			}
			return err
		}
		if u.Admin {
			if err := ensureNotLastAdmin(tx, id); err != nil {
				return err
			}
		}
		if err := tx.Where("user_id = ?", id).Delete(&Session{}).Error; err != nil {
			return err
		}
		return tx.Where("id = ?", id).Delete(&User{}).Error
	})
}

// HasAdmin reports whether any admin ACCOUNT exists.
//
// This is the condition the seed token is gated on: an account is a credential a
// person can sign in with and that the API can administer, so once one exists the
// deployment can create every other credential it needs and the seed token has
// nothing left to do.
//
// Admin tokens deliberately do not count. The seed token is itself an admin token,
// so counting tokens would make it satisfy its own retirement condition and it would
// never be valid at all.
func HasAdmin(db *gorm.DB) (bool, error) {
	var n int64
	if err := db.Model(&User{}).Where("admin = ?", true).Count(&n).Error; err != nil {
		return false, err
	}
	return n > 0, nil
}

// ErrLastAdmin is returned when an operation would leave the instance with no
// admin account at all.
var ErrLastAdmin = errors.New("local: cannot remove the last admin account")

// ensureNotLastAdmin reports an error when excludeID is the only admin left. It
// must run inside the caller's transaction so the count cannot race a concurrent
// demotion of the other admin.
func ensureNotLastAdmin(tx *gorm.DB, excludeID string) error {
	var others int64
	if err := tx.Model(&User{}).
		Where("admin = ? AND id <> ?", true, excludeID).
		Count(&others).Error; err != nil {
		return err
	}
	if others == 0 {
		return ErrLastAdmin
	}
	return nil
}
