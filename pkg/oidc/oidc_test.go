package oidc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

// TestDiscoverUsesWellKnown verifies endpoints come from the issuer's discovery
// document and that an issuer mismatch is rejected.
func TestDiscoverUsesWellKnown(t *testing.T) {
	var issuerURL string
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"issuer": "` + issuerURL + `",
			"authorization_endpoint": "` + issuerURL + `/auth",
			"token_endpoint": "` + issuerURL + `/token",
			"device_authorization_endpoint": "` + issuerURL + `/device"
		}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	issuerURL = srv.URL

	disc, err := Discover(context.Background(), srv.Client(), srv.URL)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if disc.AuthorizationEndpoint != srv.URL+"/auth" {
		t.Errorf("authorization_endpoint = %q, want %q", disc.AuthorizationEndpoint, srv.URL+"/auth")
	}
	if disc.TokenEndpoint != srv.URL+"/token" {
		t.Errorf("token_endpoint = %q", disc.TokenEndpoint)
	}
	ep := disc.Endpoint()
	if ep.AuthURL != disc.AuthorizationEndpoint || ep.TokenURL != disc.TokenEndpoint || ep.DeviceAuthURL != disc.DeviceAuthorizationEndpoint {
		t.Errorf("Endpoint() did not mirror discovered URLs: %+v", ep)
	}
}

func TestDiscoverRejectsIssuerMismatch(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{
			"issuer": "https://evil.example",
			"authorization_endpoint": "https://evil.example/auth",
			"token_endpoint": "https://evil.example/token"
		}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	if _, err := Discover(context.Background(), srv.Client(), srv.URL); err == nil {
		t.Fatal("expected issuer mismatch error, got nil")
	}
}

// TestStoreRoundTrip verifies the credentials store persists and reloads a token
// and clears it.
func TestStoreRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "creds.json")
	store := NewStore(path)

	if tok, err := store.Load(); err != nil || tok != nil {
		t.Fatalf("Load on empty = (%v, %v), want (nil, nil)", tok, err)
	}

	want := &oauth2.Token{
		AccessToken:  "access-123",
		RefreshToken: "refresh-456",
		TokenType:    "Bearer",
		Expiry:       time.Now().Add(time.Hour).Round(time.Second),
	}
	if err := store.Save(want); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := store.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.AccessToken != want.AccessToken || got.RefreshToken != want.RefreshToken {
		t.Fatalf("Load = %+v, want %+v", got, want)
	}
	if err := store.Clear(); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	if tok, err := store.Load(); err != nil || tok != nil {
		t.Fatalf("Load after Clear = (%v, %v), want (nil, nil)", tok, err)
	}
}
