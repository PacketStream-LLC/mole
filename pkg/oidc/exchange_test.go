package oidc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/oauth2"
)

// TestExchangePublicClientSendsVerifier verifies a public client authenticates the
// code with the PKCE verifier in the request body and sends no client secret.
func TestExchangePublicClientSendsVerifier(t *testing.T) {
	var gotForm map[string]string
	var gotAuthz string
	srv := exchangeStub(t, &gotForm, &gotAuthz)
	defer srv.Close()

	cfg := Config{Issuer: srv.URL, ClientID: "mole", HTTPClient: srv.Client()}
	tok, err := cfg.Exchange(context.Background(), ExchangeRequest{
		Code:        "abc",
		RedirectURI: "http://127.0.0.1:1/callback",
		Verifier:    "the-verifier",
	})
	if err != nil {
		t.Fatalf("Exchange: %v", err)
	}
	if tok.AccessToken != "access-xyz" {
		t.Fatalf("AccessToken = %q", tok.AccessToken)
	}
	if gotForm["code_verifier"] != "the-verifier" {
		t.Errorf("code_verifier = %q, want the-verifier", gotForm["code_verifier"])
	}
	if gotForm["client_secret"] != "" || gotAuthz != "" {
		t.Errorf("public client leaked a secret: form=%q authz=%q", gotForm["client_secret"], gotAuthz)
	}
}

// TestExchangeConfidentialClientAuthenticates verifies a confidential client presents
// its secret (via HTTP Basic) to the token endpoint.
func TestExchangeConfidentialClientAuthenticates(t *testing.T) {
	var gotForm map[string]string
	var gotAuthz string
	srv := exchangeStub(t, &gotForm, &gotAuthz)
	defer srv.Close()

	cfg := Config{Issuer: srv.URL, ClientID: "mole", ClientSecret: "s3cret", HTTPClient: srv.Client()}
	if _, err := cfg.Exchange(context.Background(), ExchangeRequest{
		Code:        "abc",
		RedirectURI: "http://127.0.0.1:1/callback",
	}); err != nil {
		t.Fatalf("Exchange: %v", err)
	}
	if gotAuthz == "" || !strings.HasPrefix(gotAuthz, "Basic ") {
		t.Errorf("confidential client did not use Basic auth: %q", gotAuthz)
	}
}

func TestExchangeConfidentialClientCanAuthenticateInParams(t *testing.T) {
	var gotForm map[string]string
	var gotAuthz string
	srv := exchangeStub(t, &gotForm, &gotAuthz)
	defer srv.Close()

	cfg := Config{
		Issuer:       srv.URL,
		ClientID:     "mole",
		ClientSecret: "s3cret",
		AuthStyle:    oauth2.AuthStyleInParams,
		HTTPClient:   srv.Client(),
	}
	if _, err := cfg.Exchange(context.Background(), ExchangeRequest{
		Code:        "abc",
		RedirectURI: "http://127.0.0.1:1/callback",
	}); err != nil {
		t.Fatalf("Exchange: %v", err)
	}
	if gotForm["client_id"] != "mole" || gotForm["client_secret"] != "s3cret" {
		t.Errorf("confidential client credentials = %q/%q", gotForm["client_id"], gotForm["client_secret"])
	}
	if gotAuthz != "" {
		t.Errorf("confidential client unexpectedly used Basic auth: %q", gotAuthz)
	}
}

func exchangeStub(t *testing.T, gotForm *map[string]string, gotAuthz *string) *httptest.Server {
	t.Helper()
	var issuerURL string
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"issuer": "` + issuerURL + `",
			"authorization_endpoint": "` + issuerURL + `/auth",
			"token_endpoint": "` + issuerURL + `/token"
		}`))
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		form := map[string]string{}
		for k := range r.PostForm {
			form[k] = r.PostForm.Get(k)
		}
		*gotForm = form
		*gotAuthz = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"access-xyz","token_type":"Bearer","expires_in":3600}`))
	})
	srv := httptest.NewServer(mux)
	issuerURL = srv.URL
	return srv
}
