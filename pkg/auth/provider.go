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

// Provider bundles the two halves of a deployment's identity model: the Resolver
// that decides WHO a caller is and which owner they act as, and the ownership
// Store that records and enforces WHICH resources belong to that owner.
//
// They are one unit deliberately. A resolver that returns project ids paired with
// a store that scopes by user id would authorize nothing correctly, so the pair is
// chosen together rather than mixed by configuration.
type Provider interface {
	// Name is the stable identifier this provider is registered under.
	Name() string
	// Resolver authenticates requests and resolves the acting owner.
	Resolver() Resolver
	// Ownership is the authority over the resource -> owner relation.
	Ownership() ownership.Store
}

// Method describes how a caller is expected to obtain credentials for a deployment.
// A UI reads this to decide what to render: a password form, a redirect to an
// identity provider, or nothing at all when only pre-issued tokens are accepted.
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
	// Name is a short handle for the input, so a CLI can take it as an argument
	// (`--input project=ID`) without spelling out the header.
	Name        string `json:"name,omitempty"`
	Label       string `json:"label"`
	Placeholder string `json:"placeholder,omitempty"`
	Description string `json:"description,omitempty"`
	EmptyLabel  string `json:"empty_label,omitempty"`
	Required    bool   `json:"required,omitempty"`
	// Choices marks an input whose values the provider can list for a signed-in
	// caller (through InputChooser), so a UI offers a selection instead of a blank.
	Choices bool `json:"choices,omitempty"`
}

// InputChoice is one value a caller may give a request input.
type InputChoice struct {
	Value string
	Label string
}

// InputChooser is implemented by a provider that can list the values a signed-in
// caller may give one of its request inputs -- the projects a user belongs to, for
// instance. header names the input.
type InputChooser interface {
	InputChoices(ctx context.Context, p Principal, header string) ([]InputChoice, error)
}

// PasswordAuthenticator is implemented by providers that can exchange a username and
// password for a bearer token. It is optional: a provider backed by an external
// identity service does not handle passwords at all, and the tower's sign-in endpoint
// reports 501 for those deployments rather than pretending to support it.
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

// TokenExchange is a single Authorization Code -> token exchange the tower performs
// on a caller's behalf. RedirectURI must match the one the authorization request
// used; Verifier carries the PKCE code_verifier for a public client.
type TokenExchange struct {
	Code        string
	RedirectURI string
	Verifier    string
}

// Token is the credential returned to a caller after a successful exchange. It is
// the access token the caller then presents as a bearer, plus what it needs to know
// about its lifetime and refresh.
type Token struct {
	AccessToken  string
	RefreshToken string
	// ExpiresIn is the access token lifetime in seconds, or 0 when the issuer did
	// not state one.
	ExpiresIn int
}

// TokenExchanger is implemented by a provider that can complete an OAuth2
// Authorization Code exchange server-side and hand the token back to the caller.
//
// This is the confidential-client path: a browser cannot hold a client_secret, so
// when the OAuth2 client is confidential the browser sends its authorization code
// here and the tower exchanges it. A public (PKCE) client can use it too, which lets
// one browser code path serve both client shapes. The tower does not store the
// token; it is returned to the caller, which uses it as a bearer like any other.
type TokenExchanger interface {
	// ExchangeCode turns an authorization code into a token, or returns
	// ErrUnauthenticated when the issuer rejects the exchange.
	ExchangeCode(ctx context.Context, ex TokenExchange) (Token, error)
	// ExchangeConfigured reports whether server-side exchange is actually needed:
	// a CONFIDENTIAL client (one with a secret a browser cannot hold). When it is
	// false the tower neither registers nor advertises the exchange endpoint, and a
	// browser falls back to running PKCE itself against the advertised public client
	// id -- the token exchanger only earns its keep when there is a secret to add.
	ExchangeConfigured() bool
}

// AccountInfo is a local account as reported to an administrator. It deliberately
// carries no credential material: there is no field a password hash could occupy.
type AccountInfo struct {
	ID        string
	Username  string
	Admin     bool
	CreatedAt time.Time
	UpdatedAt time.Time
}

// UserAdministrator is implemented by providers that OWN their user records and can
// therefore administer them.
//
// It is optional for the same reason PasswordAuthenticator is: only a provider whose
// accounts live in the tower's own database can create or delete them. When an
// external identity service owns the accounts, user management belongs there, and
// the tower's user endpoints report 501 rather than pretending otherwise.
//
// Implementations must enforce their own invariants (password strength, refusing to
// remove the last administrator); the transport layer only maps errors to statuses.
type UserAdministrator interface {
	ListAccounts(ctx context.Context) ([]AccountInfo, error)
	CreateAccount(ctx context.Context, username, password string, admin bool) (AccountInfo, error)
	DeleteAccount(ctx context.Context, id string) error
	SetAccountPassword(ctx context.Context, id, password string) error
	SetAccountAdmin(ctx context.Context, id string, admin bool) error
}

// TokenInfo is an agent token as reported to an administrator.
//
// Value is absent, and there is nowhere to put it: a token is shown exactly once,
// when it is minted. A listing that could return credentials would turn read access
// to this endpoint into the ability to impersonate every agent.
type TokenInfo struct {
	// ID identifies the token for revocation. It is not the credential.
	ID string
	// OwnerID is the owner the token acts as. Empty is possible for an admin token,
	// whose reach comes from being admin rather than from owning anything.
	OwnerID string
	UserID  string
	Admin   bool
	// Label is an operator-facing note, so a listing says which agent a token is for.
	Label     string
	CreatedAt time.Time
}

// TokenAdministrator is implemented by providers that ISSUE their own agent
// credentials and can therefore administer them.
//
// This is what closes the bootstrap loop. A server is not a person and cannot
// sign in, so it needs a long-lived token; without an API to mint one, the only
// credential a server could use is the bootstrap token passed at startup, which is
// shared, has global reach, and cannot be revoked on its own. An operator who can
// mint per-agent tokens can move each server onto its own revocable credential and
// then retire the bootstrap token.
//
// Optional for the same reason the other administrator capabilities are: a
// deployment whose credentials come from an external issuer has nothing here for
// mole to manage, and those endpoints report 501 rather than pretending otherwise.
type TokenAdministrator interface {
	ListTokens(ctx context.Context) ([]TokenInfo, error)
	// CreateToken mints a token and returns the plaintext credential alongside its
	// record. The plaintext is returned ONLY here.
	CreateToken(ctx context.Context, ownerID, userID, label string, admin bool) (value string, info TokenInfo, err error)
	RevokeToken(ctx context.Context, id string) error
	// TokenIDForValue resolves a raw credential to the token id it belongs to, so the
	// transport layer can refuse to revoke the credential authenticating the request.
	// It reports false when the value is not an agent token (a user session, say).
	TokenIDForValue(ctx context.Context, value string) (string, bool)
}

// Deps carries what a provider may need to build itself. DB is the tower's
// database handle, which local providers use to back their own tables; a provider
// backed by an external service ignores it.
type Deps struct {
	DB *gorm.DB
	// SeedToken is the configured initial credential, for a provider that owns its
	// own accounts. It is live only while the instance has no administrator; see
	// SeedCredential. A provider whose identities come from elsewhere ignores it.
	SeedToken string
}

// SeedCredential is implemented by providers that support initial seeding: an
// instance with no administrator accepts a configured token so the first admin can be
// created, and stops accepting it once one exists.
//
// Active backs the deployment-facing signal that an instance is not yet provisioned,
// which is the difference between "you still have to bootstrap this" and "your
// credential is wrong".
type SeedCredential interface {
	// SeedActive reports whether the seed credential still authenticates.
	SeedActive() bool
}

// Factory constructs a Provider.
//
// It returns an error because provider setup is fallible I/O: an external provider
// performs OIDC discovery and builds HTTP clients. Factories are therefore invoked
// during tower construction, never from init(), where the only way to report
// failure would be a panic.
type Factory func(Deps) (Provider, error)

var (
	registryMu sync.RWMutex
	registry   = map[string]Factory{}
)

// Register makes a provider available for selection by name.
//
// It is intended to be called from a provider package's init function so that
// blank-importing the package is enough to enable it, mirroring the database/sql
// driver model. Register panics on a duplicate or empty name, since both indicate
// a wiring mistake that is better caught at startup than in a request.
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

// Providers returns the names of every provider compiled into this binary,
// sorted. It exists so a deployment can report which build line it is running
// without having to attempt a request.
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
