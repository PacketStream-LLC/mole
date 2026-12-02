package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/pkg/config"
)

// authorizedHeader runs cfg's authorizer on a request and returns one header.
func authorizedHeader(t *testing.T, cfg config.ClientConfig, name string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "http://tower/v1/info", nil)
	if err := clientAuthorizer(cfg)(t.Context(), req); err != nil {
		t.Fatalf("authorize: %v", err)
	}
	return req.Header.Get(name)
}

// The inputs a tower asked for at sign-in go out as headers on every request.
func TestSessionSendsItsRequestInputs(t *testing.T) {
	isolateCredentials(t)
	store, err := newSessionStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.save(sessionCredentials{
		TowerURL: "http://tower-a",
		Token:    "session-token",
		Headers:  map[string]string{"X-Project-Id": "project-1"},
	}); err != nil {
		t.Fatal(err)
	}
	if got := authorizedHeader(t, config.ClientConfig{TowerURL: "http://tower-a"}, "X-Project-Id"); got != "project-1" {
		t.Fatalf("X-Project-Id = %q, want the input given at sign-in", got)
	}
}

// An expired OAuth2 login is refreshed against its issuer as the public client it
// signed in with, and the refreshed token is saved for the next process.
func TestSessionRefreshesAnExpiredLogin(t *testing.T) {
	isolateCredentials(t)
	var issuer *httptest.Server
	var refreshed struct{ clientID, refreshToken string }
	issuer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]string{
				"issuer":                 issuer.URL,
				"authorization_endpoint": issuer.URL + "/auth",
				"token_endpoint":         issuer.URL + "/token",
			})
		case "/token":
			_ = r.ParseForm()
			refreshed.clientID = r.Form.Get("client_id")
			refreshed.refreshToken = r.Form.Get("refresh_token")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "fresh-token",
				"token_type":    "Bearer",
				"refresh_token": "next-refresh",
				"expires_in":    3600,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer issuer.Close()

	store, err := newSessionStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.save(sessionCredentials{
		TowerURL:     "http://tower-a",
		Token:        "stale-token",
		RefreshToken: "first-refresh",
		Expiry:       time.Now().Add(-time.Minute),
		Issuer:       issuer.URL,
		ClientID:     "mole-client",
	}); err != nil {
		t.Fatal(err)
	}

	if got := authorizedHeader(t, config.ClientConfig{TowerURL: "http://tower-a"}, "Authorization"); got != "Bearer fresh-token" {
		t.Fatalf("authorization = %q, want the refreshed token", got)
	}
	if refreshed.clientID != "mole-client" || refreshed.refreshToken != "first-refresh" {
		t.Fatalf("refresh sent client %q, refresh token %q", refreshed.clientID, refreshed.refreshToken)
	}
	saved, err := store.load()
	if err != nil || saved == nil {
		t.Fatalf("load: %v", err)
	}
	if saved.Token != "fresh-token" || saved.RefreshToken != "next-refresh" {
		t.Fatalf("saved %+v, want the refreshed tokens", *saved)
	}
}

// Two processes sharing a login -- a daemon and a command run beside it -- must not
// both refresh from the same refresh token. The issuer rotates it on every refresh and
// treats a spent one as theft, revoking the whole login; that is what logged a running
// daemon out. The second process adopts the first one's refresh instead.
func TestSessionsSharingALoginRefreshOnce(t *testing.T) {
	isolateCredentials(t)
	var issuer *httptest.Server
	var mu sync.Mutex
	spent := map[string]bool{}
	reused := false
	issued := 0
	issuer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]string{
				"issuer": issuer.URL, "authorization_endpoint": issuer.URL + "/auth", "token_endpoint": issuer.URL + "/token",
			})
		case "/token":
			_ = r.ParseForm()
			mu.Lock()
			defer mu.Unlock()
			rt := r.Form.Get("refresh_token")
			if spent[rt] {
				reused = true
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
				return
			}
			spent[rt] = true
			issued++
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": fmt.Sprintf("access-%d", issued), "token_type": "Bearer",
				"refresh_token": fmt.Sprintf("refresh-%d", issued), "expires_in": 3600,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer issuer.Close()

	store, err := newSessionStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.save(sessionCredentials{
		TowerURL: "http://tower-a", Token: "stale", RefreshToken: "refresh-0",
		Expiry: time.Now().Add(-time.Minute), Issuer: issuer.URL, ClientID: "mole-client",
	}); err != nil {
		t.Fatal(err)
	}

	// Both load the same expired login before either refreshes, as a daemon and a
	// command started beside it do.
	daemon, command := loadSession("http://tower-a"), loadSession("http://tower-a")
	first, err := command.token()
	if err != nil {
		t.Fatalf("command refresh: %v", err)
	}
	second, err := daemon.token()
	if err != nil {
		t.Fatalf("daemon refresh after the command's: %v", err)
	}
	if reused {
		t.Fatal("a spent refresh token was presented again; a real issuer revokes the login for that")
	}
	if first != second || issued != 1 {
		t.Fatalf("got %q and %q after %d refreshes, want one refresh both share", first, second, issued)
	}
}

func TestCollectRequestInputs(t *testing.T) {
	advertised := []protocol.AuthRequestInput{
		{Header: "X-Project-Id", Name: "project", Label: "Project"},
		{Header: "X-Region", Label: "Region", Required: true},
	}
	collect := func(given ...string) (map[string]string, error) {
		values, err := parseInputs(advertised, given)
		if err != nil {
			return nil, err
		}
		return collectRequestInputs(t.Context(), nil, advertised, values)
	}

	// An input is named by its header, in any case, or by its short name.
	for _, project := range []string{"x-project-id=project-1", "project=project-1", "Project=project-1"} {
		got, err := collect(project, "X-Region=us")
		if err != nil {
			t.Fatal(err)
		}
		if got["X-Project-Id"] != "project-1" || got["X-Region"] != "us" {
			t.Fatalf("%s: headers = %v", project, got)
		}
	}

	// An optional input left out is simply not sent; a required one is an error.
	if _, err := collect("X-Region=us"); err != nil {
		t.Fatalf("optional input left out: %v", err)
	}
	if _, err := collect("project=project-1"); err == nil || !strings.Contains(err.Error(), "Region") {
		t.Fatalf("missing required input: err = %v", err)
	}
	// An input the tower did not ask for is a mistake worth reporting.
	if _, err := collect("X-Region=us", "X-Other=1"); err == nil {
		t.Fatal("an input the tower did not ask for was accepted")
	}
}

// A listed input is offered as a selection: an optional one with its empty answer
// first, each choice by label and value.
func TestRequestInputFormSelects(t *testing.T) {
	choices := []protocol.AuthInputChoice{
		{Value: "p-1", Label: "alpha"},
		{Value: "p-2", Label: "beta"},
	}
	optional := protocol.AuthRequestInput{Header: "X-Project-Id", Label: "Project", EmptyLabel: "All accessible projects"}
	required := protocol.AuthRequestInput{Header: "X-Project-Id", Label: "Project", Required: true}
	cases := []struct {
		in    protocol.AuthRequestInput
		typed string
		want  string
		menu  []string
	}{
		{optional, "3\n", "p-2", []string{"1. All accessible projects", "2. alpha  p-1", "3. beta  p-2"}},
		{optional, "1\n", "", nil},
		{required, "1\n", "p-1", []string{"1. alpha  p-1", "2. beta  p-2"}},
	}
	for _, tc := range cases {
		var value string
		var out strings.Builder
		err := requestInputForm(tc.in, choices, &value).
			WithAccessible(true).
			WithInput(strings.NewReader(tc.typed)).
			WithOutput(&out).
			Run()
		if err != nil {
			t.Fatalf("%q: %v", tc.typed, err)
		}
		if value != tc.want {
			t.Fatalf("%q: picked %q, want %q\n%s", tc.typed, value, tc.want, out.String())
		}
		for _, line := range tc.menu {
			if !strings.Contains(out.String(), line) {
				t.Fatalf("menu lacks %q:\n%s", line, out.String())
			}
		}
	}
}

// With nothing to list, an input is a text field.
func TestRequestInputFormFallsBackToText(t *testing.T) {
	var value string
	err := requestInputForm(protocol.AuthRequestInput{Header: "X-Region", Label: "Region"}, nil, &value).
		WithAccessible(true).
		WithInput(strings.NewReader("eu\n")).
		WithOutput(io.Discard).
		Run()
	if err != nil {
		t.Fatal(err)
	}
	if value != "eu" {
		t.Fatalf("value = %q, want eu", value)
	}
}
