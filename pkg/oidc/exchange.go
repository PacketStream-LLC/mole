package oidc

import (
	"context"
	"fmt"

	"golang.org/x/oauth2"
)

// ExchangeRequest is a single authorization-code exchange. RedirectURI must match
// the one the authorization request used. Verifier carries the PKCE code_verifier
// for a public client; a confidential client (Config.ClientSecret set) may send it
// too, since PKCE and client authentication are not mutually exclusive.
type ExchangeRequest struct {
	Code        string
	RedirectURI string
	Verifier    string
}

// Exchange completes an Authorization Code exchange against the issuer's discovered
// token endpoint and returns the resulting token.
//
// It serves both client shapes from one path: a public client leaves
// Config.ClientSecret empty and authenticates the code with the PKCE verifier,
// while a confidential client sets ClientSecret and is authenticated by the token
// endpoint. This is the server-side half a browser cannot perform itself, because a
// browser cannot hold a client secret.
func (c Config) Exchange(ctx context.Context, req ExchangeRequest) (*oauth2.Token, error) {
	if req.Code == "" {
		return nil, fmt.Errorf("oidc: exchange requires an authorization code")
	}

	httpClient := httpClientWithTimeout(c.HTTPClient)
	ctx = context.WithValue(ctx, oauth2.HTTPClient, httpClient)

	disc, err := Discover(ctx, httpClient, c.Issuer)
	if err != nil {
		return nil, err
	}

	conf := &oauth2.Config{
		ClientID:     c.ClientID,
		ClientSecret: c.ClientSecret,
		Endpoint:     endpointWithAuthStyle(disc, c.ClientSecret, c.AuthStyle),
		RedirectURL:  req.RedirectURI,
		Scopes:       c.scopes(),
	}

	var opts []oauth2.AuthCodeOption
	if req.Verifier != "" {
		opts = append(opts, oauth2.VerifierOption(req.Verifier))
	}
	tok, err := conf.Exchange(ctx, req.Code, opts...)
	if err != nil {
		return nil, fmt.Errorf("oidc: exchange code: %w", err)
	}
	return tok, nil
}

// endpointWithAuthStyle picks how client credentials are presented. A confidential
// client defaults to HTTP Basic (client_secret_basic), which issuers advertise most
// often; a public client sends parameters in the body, matching the login flows.
func endpointWithAuthStyle(d *Discovery, clientSecret string, authStyle oauth2.AuthStyle) oauth2.Endpoint {
	ep := d.Endpoint()
	if authStyle != oauth2.AuthStyleAutoDetect {
		ep.AuthStyle = authStyle
	} else if clientSecret != "" {
		ep.AuthStyle = oauth2.AuthStyleInHeader
	}
	return ep
}
