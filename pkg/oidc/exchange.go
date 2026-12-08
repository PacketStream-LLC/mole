package oidc

import (
	"context"
	"fmt"

	"golang.org/x/oauth2"
)

// ExchangeRequest is one authorization-code exchange. RedirectURI must match the
// authorization request's. Verifier is the PKCE code_verifier; a confidential client
// may send it too.
type ExchangeRequest struct {
	Code        string
	RedirectURI string
	Verifier    string
}

// Exchange completes an authorization-code exchange at the issuer's token endpoint.
// A public client authenticates the code with the PKCE verifier; a confidential one
// also presents ClientSecret.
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

// endpointWithAuthStyle picks how client credentials are presented: HTTP Basic by
// default for a confidential client, which issuers advertise most often, and body
// parameters for a public one.
func endpointWithAuthStyle(d *Discovery, clientSecret string, authStyle oauth2.AuthStyle) oauth2.Endpoint {
	ep := d.Endpoint()
	if authStyle != oauth2.AuthStyleAutoDetect {
		ep.AuthStyle = authStyle
	} else if clientSecret != "" {
		ep.AuthStyle = oauth2.AuthStyleInHeader
	}
	return ep
}
