package oidc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

// Signing in on another machine: the browser's redirect to this machine's loopback
// never arrives, so the user pastes the address it ended on and the login finishes.
func TestLoginBrowserTakesAPastedAddress(t *testing.T) {
	var issuer string
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"issuer":"` + issuer + `","authorization_endpoint":"` + issuer + `/auth","token_endpoint":"` + issuer + `/token"}`))
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("code") != "the-code" || r.Form.Get("code_verifier") == "" {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"at","token_type":"Bearer","expires_in":3600}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	issuer = srv.URL

	opened := make(chan string, 1)
	defer func(prev func(string) error) { openBrowser = prev }(openBrowser)
	openBrowser = func(u string) error { opened <- u; return nil }

	cfg := Config{Issuer: issuer, ClientID: "mole", HTTPClient: srv.Client(),
		Paste: func(ctx context.Context) (string, error) {
			auth, _ := url.Parse(<-opened)
			// What the address bar shows on the other device after signing in.
			return "http://127.0.0.1:1/callback?code=the-code&state=" + auth.Query().Get("state"), nil
		}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tok, err := cfg.LoginBrowser(ctx)
	if err != nil {
		t.Fatalf("LoginBrowser: %v", err)
	}
	if tok.AccessToken != "at" {
		t.Fatalf("access token = %q", tok.AccessToken)
	}
}

func TestPastedCode(t *testing.T) {
	for _, tc := range []struct {
		in, want string
		bad      bool
	}{
		{in: "  the-code \n", want: "the-code"},
		{in: "http://127.0.0.1:5/callback?code=c1&state=s", want: "c1"},
		{in: "code=c2&state=s", want: "c2"},
		{in: "http://127.0.0.1:5/callback?code=c3", want: "c3"},
		{in: "http://127.0.0.1:5/callback?code=c4&state=other", bad: true},
		{in: "http://127.0.0.1:5/callback?error=access_denied&state=s", bad: true},
		{in: "http://127.0.0.1:5/callback?state=s", bad: true},
	} {
		got, err := pastedCode(tc.in, "s")
		if (err != nil) != tc.bad || got != tc.want {
			t.Errorf("pastedCode(%q) = %q, %v; want %q, bad=%v", tc.in, got, err, tc.want, tc.bad)
		}
	}
}
