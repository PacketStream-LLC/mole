package local

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/gofiber/fiber/v3"
)

// resolvePrincipal runs the resolver against a request bearing token.
func resolvePrincipal(t *testing.T, r auth.Resolver, token string) (auth.Principal, error) {
	t.Helper()
	app := fiber.New()
	var (
		p      auth.Principal
		resErr error
	)
	app.Get("/", func(c fiber.Ctx) error {
		p, resErr = r(c)
		return c.SendStatus(200)
	})
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if _, err := app.Test(req); err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	return p, resErr
}

// TestSeedTokenIsAdminCredential pins the bootstrap token's meaning: it is an ADMIN
// credential, so a fresh deployment can mint the others.
func TestSeedTokenIsAdminCredential(t *testing.T) {
	db := testDB(t)
	if err := SeedToken(db, "boot", "default", "bootstrap", true); err != nil {
		t.Fatalf("seed: %v", err)
	}
	r, err := NewResolver(db)
	if err != nil {
		t.Fatalf("NewResolver: %v", err)
	}
	p, err := resolvePrincipal(t, r, "boot")
	if err != nil {
		t.Fatalf("bootstrap token rejected: %v", err)
	}
	if !p.Admin {
		t.Fatal("the bootstrap token must resolve to an admin principal")
	}
	if p.OwnerID != "default" {
		t.Fatalf("owner = %q, want default", p.OwnerID)
	}
}

// SeedToken is idempotent: reseeding the same value must not create a second row.
func TestSeedTokenIsIdempotent(t *testing.T) {
	db := testDB(t)
	if err := SeedToken(db, "boot", "default", "bootstrap", true); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := SeedToken(db, "boot", "default", "bootstrap", true); err != nil {
		t.Fatalf("reseed: %v", err)
	}
	var count int64
	db.Model(&Token{}).Where("value = ?", "boot").Count(&count)
	if count != 1 {
		t.Fatalf("reseeding created %d rows, want 1", count)
	}
}

// Seeding must not resurrect a privilege that was deliberately taken away. An
// operator who revokes admin on the seeded token would otherwise find it restored by
// the next restart, since the value stays in the deployment's configuration.
func TestSeedTokenLeavesAnExistingRowAlone(t *testing.T) {
	db := testDB(t)
	if err := SeedToken(db, "boot", "default", "bootstrap", true); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := db.Model(&Token{}).Where("value = ?", "boot").Update("admin", false).Error; err != nil {
		t.Fatalf("demote: %v", err)
	}
	if err := SeedToken(db, "boot", "default", "bootstrap", true); err != nil {
		t.Fatalf("reseed: %v", err)
	}
	var tok Token
	if err := db.Where("value = ?", "boot").First(&tok).Error; err != nil {
		t.Fatalf("load: %v", err)
	}
	if tok.Admin {
		t.Fatal("reseeding must not re-grant admin on an existing token row")
	}
}

// HasAdmin counts admin ACCOUNTS, not tokens.
//
// The seed token is itself an admin token, so counting tokens would let it satisfy
// its own retirement condition: the tower gates seeding on HasAdmin, and a token-
// counting implementation would report "an admin already exists" on the very first
// start and never seed at all.
func TestHasAdminCountsAccountsNotTokens(t *testing.T) {
	db := testDB(t)

	admin, err := HasAdmin(db)
	if err != nil {
		t.Fatalf("HasAdmin: %v", err)
	}
	if admin {
		t.Fatal("a fresh database has no admin")
	}

	if err := SeedToken(db, "boot", "default", "bootstrap", true); err != nil {
		t.Fatalf("seed: %v", err)
	}
	admin, err = HasAdmin(db)
	if err != nil {
		t.Fatalf("HasAdmin: %v", err)
	}
	if admin {
		t.Fatal("an admin TOKEN must not count as an admin account")
	}

	if _, err := CreateUser(db, "operator", "hunter2-longer", false); err != nil {
		t.Fatalf("create non-admin: %v", err)
	}
	admin, err = HasAdmin(db)
	if err != nil {
		t.Fatalf("HasAdmin: %v", err)
	}
	if admin {
		t.Fatal("a non-admin account must not count")
	}

	if _, err := CreateUser(db, "root", "hunter2-longer", true); err != nil {
		t.Fatalf("create admin: %v", err)
	}
	admin, err = HasAdmin(db)
	if err != nil {
		t.Fatalf("HasAdmin: %v", err)
	}
	if !admin {
		t.Fatal("an admin account must count")
	}
}

// TestCreateTokenNonAdminIsNotAdmin verifies a minted per-agent token is scoped to
// its owner and carries no admin power unless asked for.
func TestCreateTokenNonAdminIsNotAdmin(t *testing.T) {
	db := testDB(t)
	value, tok, err := CreateToken(db, "owner-a", "", "server-1", false)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if value == "" {
		t.Fatal("no token value returned")
	}
	if tok.Admin {
		t.Fatal("a token minted without --admin must not be admin")
	}

	r, err := NewResolver(db)
	if err != nil {
		t.Fatalf("NewResolver: %v", err)
	}
	p, err := resolvePrincipal(t, r, value)
	if err != nil {
		t.Fatalf("minted token rejected: %v", err)
	}
	if p.Admin || p.OwnerID != "owner-a" {
		t.Fatalf("principal = %+v, want owner-a and not admin", p)
	}

	adminValue, _, err := CreateToken(db, "ops", "", "server-admin", true)
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	adminPrincipal, err := resolvePrincipal(t, r, adminValue)
	if err != nil {
		t.Fatalf("admin token rejected: %v", err)
	}
	if !adminPrincipal.Admin {
		t.Fatal("a token minted with --admin must be admin")
	}
}

// A non-admin token with no owner would authenticate as an ownerless principal that
// owns nothing and could match another ownerless caller, so it is refused.
func TestCreateTokenRequiresOwnerUnlessAdmin(t *testing.T) {
	db := testDB(t)
	if _, _, err := CreateToken(db, "  ", "", "", false); err == nil {
		t.Fatal("a non-admin token with no owner must be refused")
	}
	if _, _, err := CreateToken(db, "", "", "ops", true); err != nil {
		t.Fatalf("an admin token needs no owner: %v", err)
	}
}

func TestListTokensHidesValues(t *testing.T) {
	db := testDB(t)
	value, _, err := CreateToken(db, "owner-a", "", "server-1", false)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	tokens, err := ListTokens(db)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(tokens) != 1 {
		t.Fatalf("listed %d tokens, want 1", len(tokens))
	}
	if tokens[0].Value != "" {
		t.Fatal("a listing must not disclose the token value")
	}
	if tokens[0].Label != "server-1" || tokens[0].OwnerID != "owner-a" {
		t.Fatalf("unexpected row: %+v", tokens[0])
	}
	// The credential itself still works; only the listing hides it.
	var stored Token
	if err := db.Where("value = ?", value).First(&stored).Error; err != nil {
		t.Fatalf("the token row should still exist: %v", err)
	}
}

// Revocation is the point of per-agent tokens: the credential must stop working.
func TestRevokeTokenStopsAuthentication(t *testing.T) {
	db := testDB(t)
	value, tok, err := CreateToken(db, "owner-a", "", "server-1", false)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	r, err := NewResolver(db)
	if err != nil {
		t.Fatalf("NewResolver: %v", err)
	}
	if _, err := resolvePrincipal(t, r, value); err != nil {
		t.Fatalf("token should work before revocation: %v", err)
	}
	if err := RevokeToken(db, tok.ID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if _, err := resolvePrincipal(t, r, value); err == nil {
		t.Fatal("a revoked token must no longer authenticate")
	}
	if err := RevokeToken(db, tok.ID); !errors.Is(err, ErrTokenNotFound) {
		t.Fatalf("second revoke: want ErrTokenNotFound, got %v", err)
	}
}

// A password session resolves to the user, which is what makes a client's login its
// credential: the owner is the signed-in user's own id.
func TestSessionResolvesToUserOwner(t *testing.T) {
	db := testDB(t)
	u, err := CreateUser(db, "alice", "hunter2-longer", false)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	token, _, err := SignIn(db, "alice", "hunter2-longer")
	if err != nil {
		t.Fatalf("signin: %v", err)
	}
	r, err := NewResolver(db)
	if err != nil {
		t.Fatalf("NewResolver: %v", err)
	}
	p, err := resolvePrincipal(t, r, token)
	if err != nil {
		t.Fatalf("session rejected: %v", err)
	}
	if p.OwnerID != u.ID || p.UserID != u.ID {
		t.Fatalf("principal = %+v, want owner and user %s", p, u.ID)
	}
	if p.Admin {
		t.Fatal("a non-admin account's session must not be admin")
	}
	if p.Profile.Username != "alice" {
		t.Fatalf("profile username = %q, want alice", p.Profile.Username)
	}
	if p.Claims["username"] != "alice" {
		t.Fatalf("username claim = %v, want alice", p.Claims["username"])
	}
}
