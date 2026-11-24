package oauth2

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/auth/local"
	"github.com/PacketStream-LLC/mole/pkg/oidc"
	"github.com/PacketStream-LLC/mole/pkg/ownership"
	"gorm.io/gorm"
)

// Name is the identifier this provider is registered under.
const Name = "oauth2"

func init() {
	auth.Register(Name, newProvider)
}

// provider pairs the OIDC resolver with an ownership store.
//
// The store is the local one: mole resource ids exist only in mole's database, so
// there is nothing an identity provider could be asked about them. The OIDC issuer
// decides WHO you are and which owner you act as; the local store records WHICH
// resources belong to that owner. The owner id is opaque either way, so it holds a
// "sub" for per-user ownership or a tenant id when OwnerClaim says so.
type provider struct {
	resolver  auth.Resolver
	store     ownership.Store
	cfg       Config
	validator *validator
}

// newProvider builds the provider from the environment:
//
//	MOLE_OIDC_ISSUER          OIDC issuer URL (required)
//	MOLE_OIDC_AUDIENCE        required aud claim; strongly recommended
//	MOLE_OIDC_CLIENT_ID       public client id advertised to clients for PKCE login
//	MOLE_OIDC_CLIENT_SECRET   client secret; set only for a confidential client, and
//	                          it enables the server-side token exchange endpoint
//	MOLE_OIDC_SCOPES          scopes advertised to clients (space separated)
//	MOLE_OIDC_OWNER_CLAIM     claim used as the owner id (default "sub")
//	MOLE_OIDC_USER_CLAIM      claim used as the user id (default "sub")
//	MOLE_OIDC_ADMIN_CLAIM     claim that grants global reach
//	MOLE_OIDC_ADMIN_VALUE     value that claim must contain to grant it
//	MOLE_OIDC_REQUIRED_SCOPE  scope a token must carry to use this tower at all
//	MOLE_OIDC_OPAQUE_TOKENS   "true" to validate via userinfo instead of JWKS
func newProvider(deps auth.Deps) (auth.Provider, error) {
	if deps.DB == nil {
		return nil, fmt.Errorf("oauth2: a database handle is required to record resource ownership")
	}

	cfg := Config{
		Issuer:        strings.TrimSpace(os.Getenv("MOLE_OIDC_ISSUER")),
		Audience:      strings.TrimSpace(os.Getenv("MOLE_OIDC_AUDIENCE")),
		ClientID:      strings.TrimSpace(os.Getenv("MOLE_OIDC_CLIENT_ID")),
		ClientSecret:  strings.TrimSpace(os.Getenv("MOLE_OIDC_CLIENT_SECRET")),
		OwnerClaim:    strings.TrimSpace(os.Getenv("MOLE_OIDC_OWNER_CLAIM")),
		UserClaim:     strings.TrimSpace(os.Getenv("MOLE_OIDC_USER_CLAIM")),
		AdminClaim:    strings.TrimSpace(os.Getenv("MOLE_OIDC_ADMIN_CLAIM")),
		AdminValue:    strings.TrimSpace(os.Getenv("MOLE_OIDC_ADMIN_VALUE")),
		RequiredScope: strings.TrimSpace(os.Getenv("MOLE_OIDC_REQUIRED_SCOPE")),
		Opaque:        strings.EqualFold(os.Getenv("MOLE_OIDC_OPAQUE_TOKENS"), "true"),
		Scopes:        strings.Fields(os.Getenv("MOLE_OIDC_SCOPES")),
	}
	if cfg.Issuer == "" {
		return nil, fmt.Errorf("oauth2: MOLE_OIDC_ISSUER is required")
	}
	if len(cfg.Scopes) == 0 {
		cfg.Scopes = []string{"openid", "profile", "offline_access"}
	}

	v := newValidator(cfg)
	resolver, _ := newResolver(v, cfg)
	return &provider{
		resolver:  resolver,
		store:     local.NewStore(deps.DB),
		cfg:       cfg,
		validator: v,
	}, nil
}

// New builds the provider from an explicit config, for embedders and tests.
func New(cfg Config, db *gorm.DB) (auth.Provider, error) {
	if db == nil {
		return nil, fmt.Errorf("oauth2: a database handle is required")
	}
	if cfg.Issuer == "" {
		return nil, fmt.Errorf("oauth2: an issuer is required")
	}
	v := newValidator(cfg)
	resolver, _ := newResolver(v, cfg)
	return &provider{resolver: resolver, store: local.NewStore(db), cfg: cfg, validator: v}, nil
}

func (p *provider) Name() string               { return Name }
func (p *provider) Resolver() auth.Resolver    { return p.resolver }
func (p *provider) Ownership() ownership.Store { return p.store }

// Methods tells clients to run their own OAuth2 login against the issuer. The tower
// never sees the user's password and issues no token of its own, which is the point:
// credentials stay with the identity provider.
func (p *provider) Methods() []auth.Method {
	return []auth.Method{{
		Kind:     "oauth2",
		Issuer:   p.cfg.Issuer,
		ClientID: p.cfg.ClientID,
		Scopes:   p.cfg.Scopes,
	}}
}

// ExchangeCode completes the Authorization Code exchange server-side and returns the
// token. It uses ClientSecret when the client is confidential and the PKCE verifier
// otherwise, so a browser can complete either client shape through one endpoint.
func (p *provider) ExchangeConfigured() bool {
	return p.cfg.ClientSecret != "" && p.cfg.Issuer != "" && p.cfg.ClientID != ""
}

func (p *provider) ExchangeCode(ctx context.Context, ex auth.TokenExchange) (auth.Token, error) {
	if p.cfg.Issuer == "" || p.cfg.ClientID == "" {
		return auth.Token{}, auth.ErrUnauthenticated
	}
	conf := oidc.Config{
		Issuer:       p.cfg.Issuer,
		ClientID:     p.cfg.ClientID,
		ClientSecret: p.cfg.ClientSecret,
		Scopes:       p.cfg.Scopes,
		HTTPClient:   p.cfg.HTTPClient,
	}
	tok, err := conf.Exchange(ctx, oidc.ExchangeRequest{
		Code:        ex.Code,
		RedirectURI: ex.RedirectURI,
		Verifier:    ex.Verifier,
	})
	if err != nil {
		return auth.Token{}, auth.ErrUnauthenticated
	}
	var expiresIn int
	if !tok.Expiry.IsZero() {
		if d := int(time.Until(tok.Expiry).Seconds()); d > 0 {
			expiresIn = d
		}
	}
	return auth.Token{
		AccessToken:  tok.AccessToken,
		RefreshToken: tok.RefreshToken,
		ExpiresIn:    expiresIn,
	}, nil
}

var (
	_ auth.Provider        = (*provider)(nil)
	_ auth.MethodDescriber = (*provider)(nil)
	_ auth.TokenExchanger  = (*provider)(nil)
)

// hashString is used to key the userinfo cache without retaining raw tokens.
func hashString(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
