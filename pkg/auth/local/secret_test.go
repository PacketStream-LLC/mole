package local

// Credential entropy.
//
// These pin the size of anything an attacker could guess their way into. A bearer
// token is the only thing between a caller and an account, so its entropy is a
// security property and not a formatting detail -- it was once sized by what a row
// IDENTIFIER needs, which is the mistake these tests exist to prevent recurring.

import (
	"encoding/base64"
	"strings"
	"testing"
)

// minCredentialBits is the floor for anything used as a credential. 256 bits puts
// brute force beyond reach no matter how fast the endpoint answers or how long the
// credential lives, which matters most for an agent token: it does not expire.
const minCredentialBits = 256

// entropyBits reports how many bits of randomness a prefixed value carries, from the
// base64url body after the prefix.
func entropyBits(t *testing.T, value string) int {
	t.Helper()
	_, body, found := strings.Cut(value, "_")
	if !found {
		t.Fatalf("credential %q has no prefix; the prefix is what makes it identifiable in logs", value)
	}
	raw, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		t.Fatalf("credential body %q is not base64url: %v", body, err)
	}
	return len(raw) * 8
}

// A session token is what `mole login` stores and every request carries.
func TestSessionTokenHasCredentialEntropy(t *testing.T) {
	db := testDB(t)
	if _, err := CreateUser(db, "alice", "hunter2-longer", false); err != nil {
		t.Fatalf("create user: %v", err)
	}
	token, _, err := SignIn(db, "alice", "hunter2-longer")
	if err != nil {
		t.Fatalf("sign in: %v", err)
	}
	if bits := entropyBits(t, token); bits < minCredentialBits {
		t.Errorf("session token carries %d bits, want at least %d", bits, minCredentialBits)
	}
	if !strings.HasPrefix(token, "mst_") {
		t.Errorf("session token = %q, want the mst_ prefix", token)
	}
}

// An agent token is worse than a session if it is weak: it never expires, and a server
// authenticates with it unattended.
func TestAgentTokenHasCredentialEntropy(t *testing.T) {
	db := testDB(t)
	value, _, err := CreateToken(db, "owner-a", "", "server-1", false)
	if err != nil {
		t.Fatalf("create token: %v", err)
	}
	if bits := entropyBits(t, value); bits < minCredentialBits {
		t.Errorf("agent token carries %d bits, want at least %d", bits, minCredentialBits)
	}
	if !strings.HasPrefix(value, "mat_") {
		t.Errorf("agent token = %q, want the mat_ prefix", value)
	}
}

// A credential must fit the column that stores it, or it is truncated into something
// that either fails to authenticate or -- far worse -- collides with another.
func TestCredentialsFitTheirStorage(t *testing.T) {
	db := testDB(t)
	if _, err := CreateUser(db, "bob", "hunter2-longer", false); err != nil {
		t.Fatalf("create user: %v", err)
	}
	token, _, err := SignIn(db, "bob", "hunter2-longer")
	if err != nil {
		t.Fatalf("sign in: %v", err)
	}
	// Token.Value is size:191 and Session.TokenHash holds a 64-char SHA-256 hex.
	if len(token) > 191 {
		t.Errorf("session token is %d chars, which does not fit Token.Value (191)", len(token))
	}
	if got := len(hashToken(token)); got != 64 {
		t.Errorf("token hash is %d chars, but TokenHash is size:64", got)
	}

	// And it still authenticates after the round trip through storage.
	if _, ok := lookupSession(db, token); !ok {
		t.Error("a freshly issued session token did not authenticate")
	}
}

// Row identifiers are not credentials and are deliberately shorter. Guessing one
// grants nothing; they only need to avoid collision.
func TestIdentifiersAreDistinctFromCredentials(t *testing.T) {
	id := newID("usr")
	secret := newSecret("mst")
	if entropyBits(t, id) >= entropyBits(t, secret) {
		t.Errorf("an identifier (%d bits) should carry less entropy than a credential (%d bits); "+
			"if they are the same, one generator is being used for both",
			entropyBits(t, id), entropyBits(t, secret))
	}
}
