package auth

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/PacketStream-LLC/mole/pkg/ownership"
	"gorm.io/gorm"
)

// Provider pairs a Resolver with the ownership Store it must be used with: a resolver
// that returns project ids needs a store that scopes by the same key.
type Provider interface {
	// Name is the stable identifier this provider is registered under.
	Name() string
	// Resolver authenticates requests and resolves the acting owner.
	Resolver() Resolver
	// Ownership is the authority over the resource -> owner relation.
	Ownership() ownership.Store
}

// Method describes how a caller obtains credentials, so a UI knows whether to render
// a password form, an identity-provider redirect, or nothing.
type Method struct {
	// Kind is "password", "oauth2" or "token".
	Kind string `json:"kind"`
	// Issuer is the OIDC issuer for kind "oauth2"; endpoints are discovered from it.
	Issuer string `json:"issuer,omitempty"`
	// ClientID is the OAuth2 client id for kind "oauth2".
	ClientID string `json:"client_id,omitempty"`
	// Scopes are the OAuth2 scopes to request for kind "oauth2".
	Scopes        []string       `json:"scopes,omitempty"`
	RequestInputs []RequestInput `json:"request_inputs,omitempty"`
}

type RequestInput struct {
	Header string `json:"header"`
	// Name is a short handle for the input, so a CLI can take it as `--input project=ID`.
	Name        string `json:"name,omitempty"`
	Label       string `json:"label"`
	Placeholder string `json:"placeholder,omitempty"`
	Description string `json:"description,omitempty"`
	EmptyLabel  string `json:"empty_label,omitempty"`
	Required    bool   `json:"required,omitempty"`
	// Choices marks an input whose values the provider can list through InputChooser.
	Choices bool `json:"choices,omitempty"`
}

// InputChoice is one value a caller may give a request input.
type InputChoice struct {
	Value string
	Label string
}

// InputChooser is implemented by a provider that can list the values a signed-in
// caller may give the request input named by header, such as the projects a user
// belongs to.
type InputChooser interface {
	InputChoices(ctx context.Context, p Principal, header string) ([]InputChoice, error)
}

// PasswordAuthenticator is implemented by providers that exchange a username and
// password for a bearer token. Without it the tower's sign-in endpoint reports 501.
type PasswordAuthenticator interface {
	// SignInPassword returns a bearer token and its lifetime in seconds.
	SignInPassword(ctx context.Context, username, password string) (token string, expiresIn int, err error)
	// SignOut revokes a previously issued token.
	SignOut(ctx context.Context, token string) error
}

// MethodDescriber is implemented by providers that can describe how to authenticate.
// A provider that does not implement it is reported as accepting pre-issued tokens.
type MethodDescriber interface {
	Methods() []Method
}

// TokenExchange is one authorization-code exchange the tower performs for a caller.
// RedirectURI must match the authorization request's. Verifier is the PKCE
// code_verifier for a public client.
type TokenExchange struct {
	Code        string
	RedirectURI string
	Verifier    string
}

// Token is the credential returned to a caller after a successful exchange.
type Token struct {
	AccessToken  string
	RefreshToken string
	// ExpiresIn is the access token lifetime in seconds, or 0 when the issuer did
	// not state one.
	ExpiresIn int
}

// TokenExchanger is implemented by a provider that completes the authorization-code
// exchange server-side, for a confidential client whose secret a browser cannot hold.
// The tower returns the token to the caller and does not store it.
type TokenExchanger interface {
	// ExchangeCode turns an authorization code into a token, or returns
	// ErrUnauthenticated when the issuer rejects the exchange.
	ExchangeCode(ctx context.Context, ex TokenExchange) (Token, error)
	// ExchangeConfigured reports whether the client is confidential. When false the
	// tower does not serve the exchange endpoint, and a browser runs PKCE itself against
	// the public client id.
	ExchangeConfigured() bool
}

// AccountInfo is a local account as reported to an administrator. It carries no
// credential material.
type AccountInfo struct {
	ID        string
	Username  string
	Admin     bool
	CreatedAt time.Time
	UpdatedAt time.Time
}

// UserAdministrator is implemented by providers that own their user records. Without
// it the tower's user endpoints report 501. Implementations enforce their own
// invariants, such as password strength and keeping the last administrator.
type UserAdministrator interface {
	ListAccounts(ctx context.Context) ([]AccountInfo, error)
	CreateAccount(ctx context.Context, username, password string, admin bool) (AccountInfo, error)
	DeleteAccount(ctx context.Context, id string) error
	SetAccountPassword(ctx context.Context, id, password string) error
	SetAccountAdmin(ctx context.Context, id string, admin bool) error
}

// TokenInfo is an agent token as reported to an administrator. It has no value
// field: a token is shown once, when it is minted.
type TokenInfo struct {
	// ID identifies the token for revocation. It is not the credential.
	ID string
	// OwnerID is the owner the token acts as. It may be empty for an admin token.
	OwnerID string
	UserID  string
	Admin   bool
	// Label is an operator's note on which agent the token is for.
	Label     string
	CreatedAt time.Time
}

// TokenAdministrator is implemented by providers that issue their own agent
// credentials, so each server can have its own revocable token instead of the shared
// bootstrap token. Without it the token endpoints report 501.
type TokenAdministrator interface {
	ListTokens(ctx context.Context) ([]TokenInfo, error)
	// CreateToken mints a token. The plaintext value is returned only here.
	CreateToken(ctx context.Context, ownerID, userID, label string, admin bool) (value string, info TokenInfo, err error)
	RevokeToken(ctx context.Context, id string) error
	// TokenIDForValue resolves a raw credential to its token id, so the transport layer
	// can refuse to revoke the credential authenticating the request. It reports false
	// when the value is not an agent token.
	TokenIDForValue(ctx context.Context, value string) (string, bool)
}

// Deps carries what a provider may need to build itself. DB is the tower's database
// handle; a provider backed by an external service ignores it.
type Deps struct {
	DB *gorm.DB
	// SeedToken is the configured initial credential. It is live only while the
	// instance has no administrator; see SeedCredential.
	SeedToken string
}

// SeedCredential is implemented by providers that accept a configured token while
// the instance has no administrator, so the first admin can be created.
type SeedCredential interface {
	// SeedActive reports whether the seed credential still authenticates.
	SeedActive() bool
}

// Factory constructs a Provider. It may do I/O such as OIDC discovery, so it is
// called during tower construction, never from init().
type Factory func(Deps) (Provider, error)

var (
	registryMu sync.RWMutex
	registry   = map[string]Factory{}
)

// Register makes a provider selectable by name. Provider packages call it from init,
// so a blank import enables them. It panics on a duplicate or empty name.
func Register(name string, f Factory) {
	if name == "" {
		panic("auth: Register called with an empty provider name")
	}
	if f == nil {
		panic("auth: Register called with a nil factory for " + name)
	}

	registryMu.Lock()
	defer registryMu.Unlock()

	if _, dup := registry[name]; dup {
		panic(fmt.Sprintf("auth: provider %q registered twice", name))
	}
	registry[name] = f
}

// Lookup returns the factory registered under name.
func Lookup(name string) (Factory, bool) {
	registryMu.RLock()
	defer registryMu.RUnlock()

	f, ok := registry[name]
	return f, ok
}

// Providers returns the sorted names of every provider compiled into this binary.
func Providers() []string {
	registryMu.RLock()
	defer registryMu.RUnlock()

	names := make([]string, 0, len(registry))
	for name := range registry {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// New constructs the provider registered under name.
func New(name string, deps Deps) (Provider, error) {
	f, ok := Lookup(name)
	if !ok {
		return nil, fmt.Errorf("auth: no provider registered under %q (compiled in: %v)", name, Providers())
	}
	p, err := f(deps)
	if err != nil {
		return nil, fmt.Errorf("auth: provider %q: %w", name, err)
	}
	return p, nil
}
