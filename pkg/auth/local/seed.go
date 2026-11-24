package local

// Initial seeding.
//
// The seed token is the credential that exists before any other, and it follows the
// standard pattern: if no admin exists it is live, and once an admin exists it is
// ignored.
//
// It is held IN MEMORY and never written to the token table. That is what makes
// "ignored" mean what it says: there is no row to outlive the condition, so an
// operator does not have to remove the value from a compose file or a secret to
// retire it. Adding an admin is what retires it, and a restart re-evaluates that from
// the database rather than from anything the last run left behind.
//
// Writing it as a row was the alternative, and it fails in both directions. Left in
// place it authenticates forever, no matter how many admins are added. Deleted on the
// next start it silently breaks anything that was using the same value as its own
// credential. Never persisting it avoids having to choose.

import (
	"crypto/subtle"
	"sync/atomic"

	"github.com/PacketStream-LLC/mole/pkg/auth"
	"gorm.io/gorm"
)

// SeedCredentialOwnerID is the owner a seed-token caller acts as.
//
// Resources it creates are attributed to this owner, so they remain visible to an
// operator afterwards rather than being orphaned when the token stops working.
const SeedCredentialOwnerID = "default"

// SeedCredentialUserID identifies the seed credential as the acting user.
const SeedCredentialUserID = "bootstrap"

// seedCredential is a live seed credential.
//
// active is checked before the value is compared, because the token is disarmed the
// moment an admin appears: within a single run, creating the first admin account must
// stop the seed token working immediately, not at the next restart.
type seedCredential struct {
	value  string
	active atomic.Bool
}

// NewSeedCredential arms a seed credential from a configured value.
//
// A configured value is LIVE. Whether an admin already exists does not enter into it:
// the operator set this option, and a credential that silently stopped working while
// still configured would be a setting that lies about itself. Removing the flag or the
// environment variable is what retires it -- which is also the only signal that cannot
// be misread.
//
// An empty value returns nil, and a nil *SeedCredential is safe to use: its methods
// report an inactive credential, so callers need no special case for a deployment that
// configured none.
func NewSeedCredential(_ *gorm.DB, value string) (*SeedCredential, error) {
	if value == "" {
		return nil, nil
	}
	t := &SeedCredential{seedCredential: seedCredential{value: value}}
	t.active.Store(true)
	return t, nil
}

// SeedCredential is a live, in-memory seed credential.
type SeedCredential struct {
	seedCredential
}

// Matches reports whether value is this live seed credential.
//
// The comparison is constant time. The seed token grants administrative reach, so a
// timing signal here would leak it a byte at a time.
func (t *SeedCredential) Matches(value string) bool {
	if t == nil || value == "" || !t.active.Load() {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(t.value), []byte(value)) == 1
}

// Principal is the identity a seed-token caller acts as: an administrator, which is
// what lets it create the credentials that replace it.
func (t *SeedCredential) Principal() auth.Principal {
	return auth.Principal{
		OwnerID: SeedCredentialOwnerID,
		UserID:  SeedCredentialUserID,
		Admin:   true,
	}
}

// Disarm permanently stops this seed credential from authenticating.
//
// Called when an admin account is created, so the token dies the instant its purpose
// is served rather than lingering for the rest of the process's life.
func (t *SeedCredential) Disarm() {
	if t != nil {
		t.active.Store(false)
	}
}

// Active reports whether the seed credential still authenticates. It backs the
// deployment-facing signal that an instance is not yet provisioned.
func (t *SeedCredential) Active() bool {
	return t != nil && t.active.Load()
}
