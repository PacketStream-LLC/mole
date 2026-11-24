package oauth2

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-jose/go-jose/v4"
)

// claims is the validated content of an access token, in the subset this provider
// interprets. Extra claims are kept in All so the owner/user/admin claims can be
// configured by name rather than being fixed at compile time.
type claims struct {
	Subject   string
	Audiences []string
	Scope     string
	ExpiresAt time.Time
	NotBefore time.Time
	All       map[string]any
}

// signatureAlgorithms is the allow-list of accepted JWS algorithms.
//
// It is an allow-list rather than "whatever the token says" on purpose: accepting
// the alg header unchecked is how the classic "alg: none" and HMAC-confusion attacks
// work. Only asymmetric algorithms are permitted, so a token can never be forged with
// a key the issuer published for verification.
var signatureAlgorithms = []jose.SignatureAlgorithm{
	jose.RS256, jose.RS384, jose.RS512,
	jose.ES256, jose.ES384, jose.ES512,
	jose.PS256, jose.PS384, jose.PS512,
}

// jwksCache fetches and caches the issuer's signing keys.
//
// Keys are refetched when an unknown key id appears, which is how issuer key
// rotation is handled without restarting. Refetches are rate-limited so a stream of
// tokens with bogus key ids cannot be turned into a request flood against the issuer.
type jwksCache struct {
	discoverer *discoverer
	client     *http.Client
	// jwksURL overrides the discovered jwks_uri when set.
	jwksURL string

	mu          sync.Mutex
	keys        *jose.JSONWebKeySet
	lastFetched time.Time
}

const jwksMinRefetchInterval = 30 * time.Second

func (j *jwksCache) keyFor(ctx context.Context, keyID string) (*jose.JSONWebKey, error) {
	if key := j.lookup(keyID); key != nil {
		return key, nil
	}
	if err := j.refresh(ctx); err != nil {
		return nil, err
	}
	if key := j.lookup(keyID); key != nil {
		return key, nil
	}
	return nil, fmt.Errorf("oauth2: no signing key matches key id %q", keyID)
}

func (j *jwksCache) lookup(keyID string) *jose.JSONWebKey {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.keys == nil {
		return nil
	}
	// An empty kid is tolerated only when the issuer publishes exactly one key;
	// otherwise there is no way to know which key was intended.
	if keyID == "" {
		if len(j.keys.Keys) == 1 {
			return &j.keys.Keys[0]
		}
		return nil
	}
	for i := range j.keys.Keys {
		if j.keys.Keys[i].KeyID == keyID {
			return &j.keys.Keys[i]
		}
	}
	return nil
}

func (j *jwksCache) refresh(ctx context.Context) error {
	j.mu.Lock()
	if time.Since(j.lastFetched) < jwksMinRefetchInterval {
		j.mu.Unlock()
		return fmt.Errorf("oauth2: signing keys were refreshed recently; not refetching")
	}
	j.lastFetched = time.Now()
	j.mu.Unlock()

	jwksURL := j.jwksURL
	if jwksURL == "" {
		doc, err := j.discoverer.get(ctx)
		if err != nil {
			return err
		}
		if doc.JWKSURI == "" {
			return fmt.Errorf("oauth2: issuer publishes no jwks_uri; opaque token mode is required")
		}
		jwksURL = doc.JWKSURI
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, jwksURL, nil)
	if err != nil {
		return err
	}
	resp, err := j.client.Do(req)
	if err != nil {
		return fmt.Errorf("oauth2: fetch jwks: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("oauth2: jwks endpoint returned status %d", resp.StatusCode)
	}

	var set jose.JSONWebKeySet
	if err := json.NewDecoder(resp.Body).Decode(&set); err != nil {
		return fmt.Errorf("oauth2: decode jwks: %w", err)
	}
	if len(set.Keys) == 0 {
		return fmt.Errorf("oauth2: issuer published an empty key set")
	}

	j.mu.Lock()
	j.keys = &set
	j.mu.Unlock()
	return nil
}

// verifyJWT validates a signed JWT and returns its claims.
func (j *jwksCache) verifyJWT(ctx context.Context, raw string, cfg Config) (*claims, error) {
	sig, err := jose.ParseSigned(raw, signatureAlgorithms)
	if err != nil {
		return nil, fmt.Errorf("oauth2: parse token: %w", err)
	}
	if len(sig.Signatures) != 1 {
		return nil, fmt.Errorf("oauth2: token must carry exactly one signature")
	}

	header := sig.Signatures[0].Header
	key, err := j.keyFor(ctx, header.KeyID)
	if err != nil {
		return nil, err
	}

	payload, err := sig.Verify(key)
	if err != nil {
		return nil, fmt.Errorf("oauth2: signature verification failed: %w", err)
	}

	var parsed map[string]any
	if err := json.Unmarshal(payload, &parsed); err != nil {
		return nil, fmt.Errorf("oauth2: decode token claims: %w", err)
	}
	return validateClaims(parsed, cfg)
}

// clockSkew tolerates small clock differences between the issuer and this tower.
const clockSkew = 60 * time.Second

// validateClaims enforces the registered claims that bound a token's validity. Each
// check is required: skipping the issuer check would accept tokens from anyone, and
// skipping expiry would make a leaked token valid forever.
func validateClaims(raw map[string]any, cfg Config) (*claims, error) {
	c := &claims{All: raw}

	if sub, ok := raw["sub"].(string); ok {
		c.Subject = sub
	}
	if scope, ok := raw["scope"].(string); ok {
		c.Scope = scope
	}
	c.Audiences = stringList(raw["aud"])

	// Issuer must match exactly. A token from another issuer is not ours to trust,
	// even if it verifies against a key we happen to hold.
	iss, _ := raw["iss"].(string)
	if strings.TrimRight(iss, "/") != strings.TrimRight(cfg.Issuer, "/") {
		return nil, fmt.Errorf("oauth2: token issuer %q does not match %q", iss, cfg.Issuer)
	}

	now := time.Now()
	if exp, ok := numericDate(raw["exp"]); ok {
		c.ExpiresAt = exp
		if now.After(exp.Add(clockSkew)) {
			return nil, fmt.Errorf("oauth2: token expired at %s", exp.Format(time.RFC3339))
		}
	} else {
		// A token with no expiry never becomes invalid, which defeats revocation.
		return nil, fmt.Errorf("oauth2: token has no exp claim")
	}
	if nbf, ok := numericDate(raw["nbf"]); ok {
		c.NotBefore = nbf
		if now.Add(clockSkew).Before(nbf) {
			return nil, fmt.Errorf("oauth2: token is not valid until %s", nbf.Format(time.RFC3339))
		}
	}

	if cfg.Audience != "" && !contains(c.Audiences, cfg.Audience) {
		return nil, fmt.Errorf("oauth2: token audience %v does not include %q", c.Audiences, cfg.Audience)
	}
	if cfg.RequiredScope != "" && !contains(strings.Fields(c.Scope), cfg.RequiredScope) {
		return nil, fmt.Errorf("oauth2: token is missing required scope %q", cfg.RequiredScope)
	}
	return c, nil
}

func numericDate(v any) (time.Time, bool) {
	switch n := v.(type) {
	case float64:
		return time.Unix(int64(n), 0), true
	case int64:
		return time.Unix(n, 0), true
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return time.Unix(i, 0), true
		}
	}
	return time.Time{}, false
}

// stringList normalises a claim that may be a single string or an array of them, as
// "aud" is permitted to be either.
func stringList(v any) []string {
	switch t := v.(type) {
	case string:
		return []string{t}
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case []string:
		return t
	}
	return nil
}

func contains(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}
