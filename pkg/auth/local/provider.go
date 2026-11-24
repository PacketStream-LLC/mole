package local

import (
	"context"
	"fmt"
	"strconv"

	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/ownership"
	"gorm.io/gorm"
)

// Name is the identifier this provider is registered under. It is the default
// build line: a plain `go build` ships a self-contained tower that authenticates
// against its own Token table and scopes resources by owner_id.
const Name = "local"

func init() {
	auth.Register(Name, newProvider)
}

// provider pairs the Token-table resolver with the database-backed ownership
// store. Both are local to the tower, so a standalone deployment needs no
// external service.
type provider struct {
	db       *gorm.DB
	resolver auth.Resolver
	store    ownership.Store
	// seed is the in-memory seed credential, nil once the instance has an admin. It
	// is held here so creating the first admin can disarm it in the same run.
	seed *SeedCredential
}

func newProvider(deps auth.Deps) (auth.Provider, error) {
	if deps.DB == nil {
		return nil, fmt.Errorf("local: a database handle is required")
	}
	if err := deps.DB.AutoMigrate(&Token{}, &User{}, &Session{}); err != nil {
		return nil, err
	}
	seed, err := NewSeedCredential(deps.DB, deps.SeedToken)
	if err != nil {
		return nil, err
	}
	p := &provider{db: deps.DB, store: NewStore(deps.DB), seed: seed}
	p.resolver = newResolver(deps.DB, seed)
	return p, nil
}

// SeedActive reports whether this instance is still unprovisioned, i.e. the seed
// credential is live.
func (p *provider) SeedActive() bool { return p.seed.Active() }

func (p *provider) Name() string               { return Name }
func (p *provider) Resolver() auth.Resolver    { return p.resolver }
func (p *provider) Ownership() ownership.Store { return p.store }

// SignInPassword exchanges a username and password for a session token.
func (p *provider) SignInPassword(_ context.Context, username, password string) (string, int, error) {
	token, _, err := SignIn(p.db, username, password)
	if err != nil {
		return "", 0, err
	}
	return token, int(SessionTTL.Seconds()), nil
}

// SignOut revokes a session token.
func (p *provider) SignOut(_ context.Context, token string) error {
	return SignOut(p.db, token)
}

// Methods reports that this deployment authenticates with a username and password.
// No scope header is advertised: local ownership is per-user, so identity alone
// determines the owner.
func (p *provider) Methods() []auth.Method {
	return []auth.Method{{Kind: "password"}}
}

// --- user administration ---
//
// This provider owns its account rows, so it can administer them. The methods are
// thin adapters over the package functions, which hold the invariants (password
// length, last-admin protection, session revocation on change).

func (p *provider) ListAccounts(_ context.Context) ([]auth.AccountInfo, error) {
	users, err := ListUsers(p.db)
	if err != nil {
		return nil, err
	}
	out := make([]auth.AccountInfo, 0, len(users))
	for _, u := range users {
		out = append(out, accountInfo(u))
	}
	return out, nil
}

func (p *provider) CreateAccount(_ context.Context, username, password string, admin bool) (auth.AccountInfo, error) {
	u, err := CreateUser(p.db, username, password, admin)
	if err != nil {
		return auth.AccountInfo{}, err
	}
	return accountInfo(*u), nil
}

func (p *provider) DeleteAccount(_ context.Context, id string) error {
	return DeleteUser(p.db, id)
}

func (p *provider) SetAccountPassword(_ context.Context, id, password string) error {
	return SetPasswordByID(p.db, id, password)
}

func (p *provider) SetAccountAdmin(_ context.Context, id string, admin bool) error {
	return SetAdmin(p.db, id, admin)
}

// --- token administration ---
//
// This provider issues its own agent credentials, so it can administer them. That is
// what lets an operator move each server onto a revocable per-agent token and retire
// the shared bootstrap token.
//
// Token ids are exposed as strings because the seam cannot assume an integer key: a
// provider keying tokens by uuid has to fit the same interface.

func (p *provider) ListTokens(_ context.Context) ([]auth.TokenInfo, error) {
	tokens, err := ListTokens(p.db)
	if err != nil {
		return nil, err
	}
	out := make([]auth.TokenInfo, 0, len(tokens))
	for _, t := range tokens {
		out = append(out, tokenInfo(t))
	}
	return out, nil
}

func (p *provider) CreateToken(_ context.Context, ownerID, userID, label string, admin bool) (string, auth.TokenInfo, error) {
	value, tok, err := CreateToken(p.db, ownerID, userID, label, admin)
	if err != nil {
		return "", auth.TokenInfo{}, err
	}
	return value, tokenInfo(*tok), nil
}

func (p *provider) RevokeToken(_ context.Context, id string) error {
	n, err := strconv.ParseUint(id, 10, 64)
	if err != nil {
		// An unparseable id cannot name a row, so it is reported as absent rather
		// than as a server error.
		return ErrTokenNotFound
	}
	return RevokeToken(p.db, uint(n))
}

// TokenIDForValue resolves a raw credential to its token id, so the API can refuse to
// revoke the credential making the request.
//
// A miss is not an error: the caller may well be authenticating with a user session,
// which is not an agent token at all and therefore cannot be revoked here.
func (p *provider) TokenIDForValue(_ context.Context, value string) (string, bool) {
	if value == "" {
		return "", false
	}
	var tok Token
	if err := p.db.Where("value = ?", value).First(&tok).Error; err != nil {
		return "", false
	}
	return strconv.FormatUint(uint64(tok.ID), 10), true
}

// tokenInfo projects a Token onto the transport-facing view. Value has no
// destination field, which is the point: a credential is shown once, at creation.
func tokenInfo(t Token) auth.TokenInfo {
	return auth.TokenInfo{
		ID:        strconv.FormatUint(uint64(t.ID), 10),
		OwnerID:   t.OwnerID,
		UserID:    t.UserID,
		Admin:     t.Admin,
		Label:     t.Label,
		CreatedAt: t.CreatedAt,
	}
}

// accountInfo projects a User onto the transport-facing view. PasswordHash has no
// destination field, which is the point.
func accountInfo(u User) auth.AccountInfo {
	return auth.AccountInfo{
		ID:        u.ID,
		Username:  u.Username,
		Admin:     u.Admin,
		CreatedAt: u.CreatedAt,
		UpdatedAt: u.UpdatedAt,
	}
}

var (
	_ auth.Provider              = (*provider)(nil)
	_ auth.PasswordAuthenticator = (*provider)(nil)
	_ auth.MethodDescriber       = (*provider)(nil)
	_ auth.UserAdministrator     = (*provider)(nil)
	_ auth.TokenAdministrator    = (*provider)(nil)
)
