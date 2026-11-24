// Package oauth2 is a generic OIDC auth provider: any standards-compliant issuer
// works, with no vendor coupling.
//
// A caller presents an access token as a bearer credential. The provider validates
// it and derives the owner from a configurable claim, which is what lets the same
// code serve both "each user owns their own resources" (owner claim = "sub") and
// "resources belong to a group/tenant" (owner claim = e.g. "org_id").
//
// Two validation modes are supported, chosen by what the issuer actually offers:
//
//   - JWKS (default): the token is a JWT and is verified locally against the
//     issuer's published keys. No network call per request after the first.
//   - UserInfo: the token is opaque, so it is validated by calling the issuer's
//     userinfo endpoint. Correct for opaque tokens, but adds a round trip, which is
//     why responses are cached briefly.
//
// Endpoints are always discovered from <issuer>/.well-known/openid-configuration
// rather than configured individually.
package oauth2

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Config configures the provider. Everything is read from the environment by the
// factory (see provider.go) so enabling this provider needs no core config changes.
type Config struct {
	// Issuer is the OIDC issuer URL. Required.
	Issuer string
	// Audience, when set, is required to appear in the token's aud claim. Leaving it
	// empty accepts any audience, which means a token minted for a DIFFERENT service
	// by the same issuer would be accepted here -- set it in any real deployment.
	Audience string
	// OwnerClaim names the claim that becomes Principal.OwnerID. Defaults to "sub",
	// which gives per-user ownership.
	OwnerClaim string
	// UserClaim names the claim that becomes Principal.UserID. Defaults to "sub".
	UserClaim string
	// AdminClaim, when set, marks the caller as an admin (global reach) if the
	// claim is present and truthy, or if it is a list containing AdminValue.
	AdminClaim string
	// AdminValue is the value AdminClaim must contain to grant admin. When empty,
	// any truthy AdminClaim grants it.
	AdminValue string
	// RequiredScope, when set, must appear in the token's scope claim. This is the
	// coarse gate on who may use the tower at all.
	RequiredScope string
	// Opaque selects UserInfo validation instead of local JWT verification.
	Opaque bool
	// ClientID is advertised to clients so they can run their own PKCE login. It is
	// not used for validation.
	ClientID string
	// ClientSecret, when set, makes this a confidential client and enables the
	// server-side token exchange endpoint. It is never advertised to clients and
	// never leaves the tower. Empty keeps the client public (PKCE only).
	ClientSecret string
	// Scopes are advertised to clients as the scopes to request.
	Scopes []string
	// JWKSURL, when set, is where signing keys are fetched from instead of the
	// jwks_uri the issuer's discovery document names: for an issuer reached at a
	// different address than the one it publishes, or keys served elsewhere.
	JWKSURL string
	// HTTPClient overrides the client used for discovery, JWKS and userinfo.
	HTTPClient *http.Client
}

func (c Config) ownerClaim() string {
	if c.OwnerClaim != "" {
		return c.OwnerClaim
	}
	return "sub"
}

func (c Config) userClaim() string {
	if c.UserClaim != "" {
		return c.UserClaim
	}
	return "sub"
}

func (c Config) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: 10 * time.Second}
}

// discovery is the subset of the OIDC discovery document this provider needs.
type discovery struct {
	Issuer                string `json:"issuer"`
	JWKSURI               string `json:"jwks_uri"`
	UserInfoEndpoint      string `json:"userinfo_endpoint"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
}

// discoverer fetches and caches the issuer's discovery document. Discovery is cached
// for the process lifetime: issuers do not move their endpoints at runtime, and a
// failed first fetch is retried on the next request rather than being cached.
type discoverer struct {
	issuer string
	client *http.Client

	mu   sync.Mutex
	doc  *discovery
	once bool
}

func (d *discoverer) get(ctx context.Context) (*discovery, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.once && d.doc != nil {
		return d.doc, nil
	}

	url := strings.TrimRight(d.issuer, "/") + "/.well-known/openid-configuration"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("oauth2: discovery request to %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("oauth2: discovery at %s returned status %d", url, resp.StatusCode)
	}

	var doc discovery
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		return nil, fmt.Errorf("oauth2: decode discovery document: %w", err)
	}
	// The issuer in the document must match what we asked for; a mismatch means the
	// document is not authoritative for this issuer and tokens must not be trusted.
	if doc.Issuer != "" && strings.TrimRight(doc.Issuer, "/") != strings.TrimRight(d.issuer, "/") {
		return nil, fmt.Errorf("oauth2: discovery issuer %q does not match configured issuer %q", doc.Issuer, d.issuer)
	}

	d.doc = &doc
	d.once = true
	return d.doc, nil
}
