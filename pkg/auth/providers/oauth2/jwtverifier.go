package oauth2

import (
	"context"
	"fmt"
)

// JWTVerifier verifies access tokens signed by an OIDC issuer, for a provider that
// needs local JWT verification without the rest of this provider's resolver.
//
// It enforces the same rules as this provider's own JWT mode -- an asymmetric
// signature from the issuer's published keys, an exact issuer, exp and nbf -- and
// additionally REQUIRES an audience, since a verifier that accepted any audience would
// accept every token the issuer ever minted for another service.
type JWTVerifier struct {
	cfg  Config
	jwks *jwksCache
}

// NewJWTVerifier returns a verifier for tokens from cfg.Issuer addressed to
// cfg.Audience. Only Issuer, Audience, JWKSURL and HTTPClient are used.
func NewJWTVerifier(cfg Config) (*JWTVerifier, error) {
	if cfg.Issuer == "" {
		return nil, fmt.Errorf("oauth2: a JWT verifier needs an issuer")
	}
	if cfg.Audience == "" {
		return nil, fmt.Errorf("oauth2: a JWT verifier needs an audience")
	}
	disc := &discoverer{issuer: cfg.Issuer, client: cfg.httpClient()}
	return &JWTVerifier{
		cfg:  Config{Issuer: cfg.Issuer, Audience: cfg.Audience, JWKSURL: cfg.JWKSURL, HTTPClient: cfg.HTTPClient},
		jwks: &jwksCache{discoverer: disc, client: cfg.httpClient(), jwksURL: cfg.JWKSURL},
	}, nil
}

// Verify validates raw and returns all of its claims.
func (v *JWTVerifier) Verify(ctx context.Context, raw string) (map[string]any, error) {
	c, err := v.jwks.verifyJWT(ctx, raw, v.cfg)
	if err != nil {
		return nil, err
	}
	return c.All, nil
}

// VerifyIssued validates raw's signature, issuer and validity window, but not its
// audience. It is for a token whose audience is not this verifier's to judge: a
// user's access token names the client the user signed in to, and the platform's
// user identity is not bound to an audience. Anything that does depend on the
// audience -- a service token -- must go through Verify.
func (v *JWTVerifier) VerifyIssued(ctx context.Context, raw string) (map[string]any, error) {
	cfg := v.cfg
	cfg.Audience = ""
	c, err := v.jwks.verifyJWT(ctx, raw, cfg)
	if err != nil {
		return nil, err
	}
	return c.All, nil
}
