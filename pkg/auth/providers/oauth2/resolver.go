package oauth2

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/gofiber/fiber/v3"
)

// userInfoTTL bounds how long a userinfo response is reused. Opaque-token validation
// costs a request to the issuer, so a short cache keeps the broker path usable; the
// cost is that a revoked token stays usable for at most this long.
const userInfoTTL = 30 * time.Second

type cachedUserInfo struct {
	claims  map[string]any
	expires time.Time
}

// validator validates bearer tokens, by local JWT verification or by calling the
// issuer's userinfo endpoint.
type validator struct {
	cfg  Config
	disc *discoverer
	jwks *jwksCache

	mu    sync.Mutex
	cache map[string]cachedUserInfo
}

func newValidator(cfg Config) *validator {
	disc := &discoverer{issuer: cfg.Issuer, client: cfg.httpClient()}
	return &validator{
		cfg:   cfg,
		disc:  disc,
		jwks:  &jwksCache{discoverer: disc, client: cfg.httpClient(), jwksURL: cfg.JWKSURL},
		cache: map[string]cachedUserInfo{},
	}
}

// validate returns the claims for a bearer token.
func (v *validator) validate(ctx context.Context, token string) (map[string]any, error) {
	if v.cfg.Opaque {
		return v.viaUserInfo(ctx, token)
	}
	c, err := v.jwks.verifyJWT(ctx, token, v.cfg)
	if err != nil {
		return nil, err
	}
	return c.All, nil
}

// viaUserInfo validates an opaque token by presenting it to the issuer. A successful
// response means the issuer still considers the token valid, which is the only way to
// check an opaque credential.
func (v *validator) viaUserInfo(ctx context.Context, token string) (map[string]any, error) {
	if hit, ok := v.cachedInfo(token); ok {
		return hit, nil
	}

	doc, err := v.disc.get(ctx)
	if err != nil {
		return nil, err
	}
	if doc.UserInfoEndpoint == "" {
		return nil, fmt.Errorf("oauth2: issuer publishes no userinfo_endpoint; opaque tokens cannot be validated")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, doc.UserInfoEndpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := v.cfg.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("oauth2: userinfo request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, fmt.Errorf("oauth2: issuer rejected the token (status %d)", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("oauth2: userinfo returned status %d", resp.StatusCode)
	}

	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("oauth2: decode userinfo: %w", err)
	}

	// A required scope cannot be checked from userinfo unless the issuer echoes it;
	// when it does, enforce it so the gate is not silently skipped in opaque mode.
	if v.cfg.RequiredScope != "" {
		if scope, ok := out["scope"].(string); ok {
			if !contains(splitScope(scope), v.cfg.RequiredScope) {
				return nil, fmt.Errorf("oauth2: token is missing required scope %q", v.cfg.RequiredScope)
			}
		}
	}

	v.storeInfo(token, out)
	return out, nil
}

func (v *validator) cachedInfo(token string) (map[string]any, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	hit, ok := v.cache[cacheKey(token)]
	if !ok || time.Now().After(hit.expires) {
		return nil, false
	}
	return hit.claims, true
}

func (v *validator) storeInfo(token string, cl map[string]any) {
	v.mu.Lock()
	defer v.mu.Unlock()
	// Bound the cache so a stream of distinct tokens cannot grow it without limit.
	if len(v.cache) > 1024 {
		v.cache = map[string]cachedUserInfo{}
	}
	v.cache[cacheKey(token)] = cachedUserInfo{claims: cl, expires: time.Now().Add(userInfoTTL)}
}

// NewResolver returns an auth.Resolver backed by the configured issuer.
func NewResolver(cfg Config) (auth.Resolver, error) {
	if cfg.Issuer == "" {
		return nil, fmt.Errorf("oauth2: an issuer is required")
	}
	r, _ := newResolver(newValidator(cfg), cfg)
	return r, nil
}

// newResolver builds the resolver against an existing validator, so the provider can
// share one validator (and its cache) between per-request resolution and browser
// login identity resolution.
func newResolver(v *validator, cfg Config) (auth.Resolver, *validator) {
	return func(c fiber.Ctx) (auth.Principal, error) {
		token := auth.TokenFromRequest(c)
		if token == "" {
			return auth.Principal{}, auth.ErrUnauthenticated
		}

		cl, err := v.validate(c.Context(), token)
		if err != nil {
			// The specific reason is deliberately not returned to the caller: it
			// would tell an attacker which check failed.
			return auth.Principal{}, auth.ErrUnauthenticated
		}

		p, err := principalFromClaims(cl, cfg)
		if err != nil {
			return auth.Principal{}, err
		}
		return p, nil
	}, v
}

// principalFromClaims maps a validated claim set onto a Principal, shared by the
// per-request resolver and the browser-login identity resolver so both read identity
// the same way.
func principalFromClaims(cl map[string]any, cfg Config) (auth.Principal, error) {
	owner := claimString(cl, cfg.ownerClaim())
	if owner == "" {
		// Without an owner there is nothing to scope resources to, and an empty
		// owner would collide with every other empty-owner principal.
		return auth.Principal{}, auth.ErrForbidden
	}
	return auth.Principal{
		OwnerID: owner,
		UserID:  claimString(cl, cfg.userClaim()),
		Admin:   isAdmin(cl, cfg),
		Profile: auth.Profile{
			DisplayName: profileClaimString(cl, "name"),
			Username:    profileClaimString(cl, "preferred_username"),
			Email:       profileClaimString(cl, "email"),
			PictureURL:  profileClaimString(cl, "picture"),
		},
		Claims: cl,
	}, nil
}

// isAdmin reports whether the token marks its bearer as an admin. A missing claim is
// never admin: admin has to be granted explicitly.
func isAdmin(cl map[string]any, cfg Config) bool {
	if cfg.AdminClaim == "" {
		return false
	}
	value, present := cl[cfg.AdminClaim]
	if !present {
		return false
	}
	if cfg.AdminValue == "" {
		switch t := value.(type) {
		case bool:
			return t
		case string:
			return t != "" && t != "false"
		default:
			return value != nil
		}
	}
	// A specific value is required: accept it in a scalar claim or in a list, since
	// roles are commonly published either way.
	if s, ok := value.(string); ok {
		return s == cfg.AdminValue || contains(splitScope(s), cfg.AdminValue)
	}
	return contains(stringList(value), cfg.AdminValue)
}

func claimString(cl map[string]any, name string) string {
	if name == "" {
		return ""
	}
	if s, ok := cl[name].(string); ok {
		return s
	}
	return ""
}

func profileClaimString(cl map[string]any, name string) string {
	return strings.TrimSpace(claimString(cl, name))
}

// splitScope splits on whitespace and commas, covering both the space-delimited
// scope format and the comma-delimited lists some issuers emit for roles.
func splitScope(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return r == ' ' || r == ',' || r == '\t' || r == '\n'
	})
}

// cacheKey avoids holding raw tokens as map keys in memory longer than needed.
func cacheKey(token string) string {
	return hashString(token)
}
