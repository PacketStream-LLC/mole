// Package oidc implements OpenID Connect discovery and browser/device OAuth2
// login flows for the mole client. Endpoints are ALWAYS obtained
// from the issuer's discovery document (<issuer>/.well-known/openid-configuration);
// no authorization, token, or device endpoint is ever hardcoded.
package oidc

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

// Discovery is the subset of the OpenID Connect / OAuth2 discovery document
// (RFC 8414 + OIDC Discovery) that the login flows rely on.
type Discovery struct {
	Issuer                      string `json:"issuer"`
	AuthorizationEndpoint       string `json:"authorization_endpoint"`
	TokenEndpoint               string `json:"token_endpoint"`
	DeviceAuthorizationEndpoint string `json:"device_authorization_endpoint"`
	UserinfoEndpoint            string `json:"userinfo_endpoint"`
	RevocationEndpoint          string `json:"revocation_endpoint"`
}

// Discover fetches and parses the discovery document for issuer. The well-known
// path is appended to the issuer per the OIDC Discovery spec; the issuer in the
// returned document is validated to match to guard against mix-up attacks.
func Discover(ctx context.Context, httpClient *http.Client, issuer string) (*Discovery, error) {
	issuer = strings.TrimRight(strings.TrimSpace(issuer), "/")
	if issuer == "" {
		return nil, fmt.Errorf("oidc: issuer is required")
	}
	if httpClient == nil {
		httpClient = http.DefaultClient
	}

	url := issuer + "/.well-known/openid-configuration"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("oidc: fetch discovery document: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("oidc: read discovery document: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("oidc: discovery returned %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}

	var d Discovery
	if err := json.Unmarshal(body, &d); err != nil {
		return nil, fmt.Errorf("oidc: parse discovery document: %w", err)
	}
	if d.AuthorizationEndpoint == "" && d.DeviceAuthorizationEndpoint == "" {
		return nil, fmt.Errorf("oidc: discovery document exposes no authorization or device endpoint")
	}
	if d.TokenEndpoint == "" {
		return nil, fmt.Errorf("oidc: discovery document missing token_endpoint")
	}
	// Guard against issuer mix-up: the advertised issuer must match.
	if got := strings.TrimRight(strings.TrimSpace(d.Issuer), "/"); got != "" && got != issuer {
		return nil, fmt.Errorf("oidc: discovery issuer %q does not match requested %q", got, issuer)
	}
	return &d, nil
}

// Endpoint returns an oauth2.Endpoint built from the discovered endpoints. The
// caller supplies nothing hardcoded; every URL comes from Discover.
func (d *Discovery) Endpoint() oauth2.Endpoint {
	return oauth2.Endpoint{
		AuthURL:       d.AuthorizationEndpoint,
		TokenURL:      d.TokenEndpoint,
		DeviceAuthURL: d.DeviceAuthorizationEndpoint,
		AuthStyle:     oauth2.AuthStyleInParams,
	}
}

// httpClientWithTimeout returns a client with a sane default timeout used for
// discovery and token requests.
func httpClientWithTimeout(base *http.Client) *http.Client {
	if base != nil {
		return base
	}
	return &http.Client{Timeout: 30 * time.Second}
}
