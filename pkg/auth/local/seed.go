package local

// The seed token is the credential that exists before any other, and it stops working
// once an admin account exists. It is held in memory and never written to the token
// table, so retiring it leaves no row behind.

import (
	"crypto/subtle"
	"sync/atomic"

	"github.com/PacketStream-LLC/mole/pkg/auth"
	"gorm.io/gorm"
)

// SeedCredentialOwnerID is the owner a seed-token caller acts as, so what it creates
// stays visible to an operator afterwards.
const SeedCredentialOwnerID = "default"

// SeedCredentialUserID identifies the seed credential as the acting user.
const SeedCredentialUserID = "bootstrap"

// active is checked before the value is compared, so Disarm takes effect at once.
type seedCredential struct {
	value  string
	active atomic.Bool
}

// NewSeedCredential arms a seed credential from a configured value. The resolver
// disarms it the first time it is presented while an admin account exists. An empty
// value returns nil, and a nil *SeedCredential is safe to use: it reports inactive.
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

// Matches reports whether value is this live seed credential. The comparison is
// constant time because the token grants administrative reach.
func (t *SeedCredential) Matches(value string) bool {
	if t == nil || value == "" || !t.active.Load() {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(t.value), []byte(value)) == 1
}

// Principal is the identity a seed-token caller acts as: an administrator, so it can
// create the credentials that replace it.
func (t *SeedCredential) Principal() auth.Principal {
	return auth.Principal{
		OwnerID: SeedCredentialOwnerID,
		UserID:  SeedCredentialUserID,
		Admin:   true,
	}
}

// Disarm permanently stops this seed credential from authenticating.
func (t *SeedCredential) Disarm() {
	if t != nil {
		t.active.Store(false)
	}
}

// Active reports whether the seed credential still authenticates.
func (t *SeedCredential) Active() bool {
	return t != nil && t.active.Load()
}
