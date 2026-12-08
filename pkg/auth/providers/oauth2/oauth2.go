// Package oauth2 is a generic OIDC auth provider. It validates a bearer access
// token, locally against the issuer's JWKS or through the userinfo endpoint for
// opaque tokens, and takes the owner from a configurable claim. Endpoints are
// discovered from <issuer>/.well-known/openid-configuration.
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

// Config configures the provider. The factory reads it from the environment; see
// provider.go.
type Config struct {
	// Issuer is the OIDC issuer URL. Required.
	Issuer string
	// Audience, when set, must appear in the token's aud claim. Empty accepts any
	// audience, including tokens the issuer minted for another service.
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
	// RequiredScope, when set, must appear in the token's scope claim.
	RequiredScope string
	// Opaque selects UserInfo validation instead of local JWT verification.
	Opaque bool
	// ClientID is advertised to clients so they can run their own PKCE login. It is
	// not used for validation.
	ClientID string
	// ClientSecret, when set, makes this a confidential client and enables the
	// server-side token exchange endpoint. It is never advertised to clients. Empty
	// keeps the client public (PKCE only).
	ClientSecret string
	// Scopes are advertised to clients as the scopes to request.
	Scopes []string
	// JWKSURL, when set, is where signing keys are fetched from instead of the
	// discovered jwks_uri, for an issuer reached at a different address than it publishes.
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

// discoverer fetches the issuer's discovery document and caches it for the process
// lifetime. A failed fetch is not cached.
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
	// A document naming another issuer is not authoritative for this one.
	if doc.Issuer != "" && strings.TrimRight(doc.Issuer, "/") != strings.TrimRight(d.issuer, "/") {
		return nil, fmt.Errorf("oauth2: discovery issuer %q does not match configured issuer %q", doc.Issuer, d.issuer)
	}

	d.doc = &doc
	d.once = true
	return d.doc, nil
}
