package auth

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/clientcredentials"
)

// ClientCredentials is an OAuth2 client-credentials (M2M) sign-in to the tower, for
// a machine that has no user to sign in: a mole-server, or a program dialing tunnels
// through molesdk.
type ClientCredentials struct {
	TokenURL     string
	ClientID     string
	ClientSecret string
	// Audience, when set, is sent as the token request's audience parameter.
	Audience string
}

// ClientCredentialsAuthorizer returns an AuthorizeHook that signs every request with
// an access token issued for c, refreshing it before it expires. It returns nil when
// c is empty, and an error when it is only partly set.
func ClientCredentialsAuthorizer(c ClientCredentials) (AuthorizeHook, error) {
	if c.TokenURL == "" && c.ClientID == "" && c.ClientSecret == "" {
		return nil, nil
	}
	if c.TokenURL == "" || c.ClientID == "" || c.ClientSecret == "" {
		return nil, fmt.Errorf("OAuth client credentials require token URL, client id and client secret")
	}
	oauthConfig := clientcredentials.Config{
		ClientID:     c.ClientID,
		ClientSecret: c.ClientSecret,
		TokenURL:     c.TokenURL,
		AuthStyle:    oauth2.AuthStyleInParams,
	}
	if c.Audience != "" {
		oauthConfig.EndpointParams = url.Values{"audience": []string{c.Audience}}
	}
	tokenContext := context.WithValue(
		context.Background(),
		oauth2.HTTPClient,
		&http.Client{Timeout: 10 * time.Second},
	)
	tokenSource := oauthConfig.TokenSource(tokenContext)
	return TokenSourceAuthorizer(func(_ context.Context) (string, error) {
		token, err := tokenSource.Token()
		if err != nil {
			return "", err
		}
		return token.AccessToken, nil
	}), nil
}
