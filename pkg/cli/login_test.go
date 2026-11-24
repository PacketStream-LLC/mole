package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/towerclient"
	"github.com/PacketStream-LLC/mole/pkg/config"
)

// isolateCredentials points the credential store at a temp dir so tests never touch
// the developer's real ~/.config.
func isolateCredentials(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
}

// TestPickMethodPrefersPassword pins the flow choice: password when offered (it needs
// no browser), oauth2 otherwise, and an error when the tower only takes pre-issued
// tokens, since there is nothing interactive to run.
func TestPickMethodPrefersPassword(t *testing.T) {
	cases := []struct {
		name    string
		methods []protocol.AuthMethod
		want    string
		wantErr bool
	}{
		{"password only", []protocol.AuthMethod{{Kind: "password"}}, "password", false},
		{"oauth2 only", []protocol.AuthMethod{{Kind: "oauth2"}}, "oauth2", false},
		{
			"both offered",
			[]protocol.AuthMethod{{Kind: "oauth2"}, {Kind: "password"}},
			"password", false,
		},
		{"token only", []protocol.AuthMethod{{Kind: "token"}}, "", true},
		{"nothing advertised", nil, "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := pickMethod(tc.methods)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected an error, got kind %q", got.Kind)
				}
				return
			}
			if err != nil {
				t.Fatalf("pickMethod: %v", err)
			}
			if got.Kind != tc.want {
				t.Fatalf("kind = %q, want %q", got.Kind, tc.want)
			}
		})
	}
}

func TestSessionStoreRoundTrip(t *testing.T) {
	isolateCredentials(t)
	store, err := newSessionStore()
	if err != nil {
		t.Fatalf("newSessionStore: %v", err)
	}

	creds, err := store.load()
	if err != nil {
		t.Fatalf("load empty: %v", err)
	}
	if creds != nil {
		t.Fatalf("expected no credentials, got %+v", creds)
	}

	want := sessionCredentials{TowerURL: "http://tower.example", Token: "mst_abc", Username: "alice"}
	if err := store.save(want); err != nil {
		t.Fatalf("save: %v", err)
	}

	// A stored credential is a secret: it must not be group or world readable.
	info, err := os.Stat(store.path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("credentials mode = %o, want 600", perm)
	}

	got, err := store.load()
	if err != nil || got == nil {
		t.Fatalf("load: %v (%+v)", err, got)
	}
	if !reflect.DeepEqual(*got, want) {
		t.Fatalf("loaded %+v, want %+v", *got, want)
	}

	if err := store.clear(); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if after, err := store.load(); err != nil || after != nil {
		t.Fatalf("after clear: %+v (%v)", after, err)
	}
	// Clearing an absent file is not an error.
	if err := store.clear(); err != nil {
		t.Fatalf("second clear: %v", err)
	}
}

// TestResolveClientAuthUsesStoredSession verifies the stored login is picked up
// automatically, and only for the tower it was issued by.
func TestResolveClientAuthUsesStoredSession(t *testing.T) {
	isolateCredentials(t)
	store, err := newSessionStore()
	if err != nil {
		t.Fatalf("newSessionStore: %v", err)
	}
	if err := store.save(sessionCredentials{TowerURL: "http://tower-a", Token: "session-token"}); err != nil {
		t.Fatalf("save: %v", err)
	}

	if got := authorizedHeader(t, config.ClientConfig{TowerURL: "http://tower-a"}, "Authorization"); got != "Bearer session-token" {
		t.Fatalf("authorization = %q, want the stored session", got)
	}

	// A trailing slash is the same tower.
	if got := authorizedHeader(t, config.ClientConfig{TowerURL: "http://tower-a/"}, "Authorization"); got != "Bearer session-token" {
		t.Fatalf("authorization = %q, want the stored session for an equivalent URL", got)
	}

	// A session for another tower must not be sent somewhere it does not belong.
	if got := authorizedHeader(t, config.ClientConfig{TowerURL: "http://tower-b"}, "Authorization"); got != "" {
		t.Fatalf("authorization = %q, want none for a different tower", got)
	}
}

// An explicit --token/MOLE_TOKEN/config value wins over the stored session.
func TestResolveClientAuthExplicitTokenWins(t *testing.T) {
	isolateCredentials(t)
	store, err := newSessionStore()
	if err != nil {
		t.Fatalf("newSessionStore: %v", err)
	}
	if err := store.save(sessionCredentials{TowerURL: "http://tower-a", Token: "session-token"}); err != nil {
		t.Fatalf("save: %v", err)
	}

	cfg := config.ClientConfig{TowerURL: "http://tower-a", Token: "explicit-token"}
	if got := authorizedHeader(t, cfg, "Authorization"); got != "Bearer explicit-token" {
		t.Fatalf("authorization = %q, want the explicit token", got)
	}
}

// TestLoginPasswordStoresSession drives the password flow against a stub tower and
// checks the credential lands where subsequent commands read it.
func TestLoginPasswordStoresSession(t *testing.T) {
	isolateCredentials(t)
	t.Setenv("MOLE_PASSWORD", "alice-password")

	var gotBody protocol.SignInRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/client-auth/methods":
			_ = json.NewEncoder(w).Encode(protocol.AuthMethodsResponse{Methods: []protocol.AuthMethod{{
				Kind:          "password",
				RequestInputs: []protocol.AuthRequestInput{{Header: "X-Project-Id", Name: "project", Label: "Project"}},
			}}})
		case "/v1/auth/signin":
			_ = json.NewDecoder(r.Body).Decode(&gotBody)
			_ = json.NewEncoder(w).Encode(protocol.SignInResponse{Token: "mst_issued", ExpiresIn: 3600})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cmd := newLoginCmd()
	cmd.SetArgs([]string{"--tower", srv.URL, "--username", "alice", "--input", "project=project-1"})
	cmd.SetOut(io.Discard)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("login: %v", err)
	}
	if gotBody.Username != "alice" || gotBody.Password != "alice-password" {
		t.Fatalf("tower received %+v", gotBody)
	}

	store, err := newSessionStore()
	if err != nil {
		t.Fatalf("newSessionStore: %v", err)
	}
	creds, err := store.load()
	if err != nil || creds == nil {
		t.Fatalf("load: %v (%+v)", err, creds)
	}
	if creds.Token != "mst_issued" || creds.Username != "alice" || creds.Headers["X-Project-Id"] != "project-1" {
		t.Fatalf("stored %+v", *creds)
	}

	// The stored session is then what a client command uses against that tower.
	if got := authorizedHeader(t, config.ClientConfig{TowerURL: srv.URL}, "Authorization"); got != "Bearer mst_issued" {
		t.Fatalf("authorization = %q, want the issued session", got)
	}
}

// A sign-in the tower rejects must leave no credential behind.
func TestLoginPasswordFailureStoresNothing(t *testing.T) {
	isolateCredentials(t)
	t.Setenv("MOLE_PASSWORD", "wrong")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	rest := towerclient.NewREST(srv.URL, nil)
	if _, err := loginPassword(context.Background(), rest, srv.URL, "alice", ""); err == nil {
		t.Fatal("a rejected sign-in reported success")
	}
	store, err := newSessionStore()
	if err != nil {
		t.Fatalf("newSessionStore: %v", err)
	}
	if creds, err := store.load(); err != nil || creds != nil {
		t.Fatalf("a failed sign-in stored %+v (%v)", creds, err)
	}
}

// The default build must expose login/logout/whoami: without them a client has no
// way to authenticate at all, which was the bug this replaces.
func TestClientRootHasAuthCommands(t *testing.T) {
	root := newClientCmd()
	addAuthCommands(root)
	for _, want := range []string{"login", "logout", "whoami"} {
		found := false
		for _, c := range root.Commands() {
			if c.Name() == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("the client root is missing the %q command", want)
		}
	}
}

func TestSameTower(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"http://t", "http://t", true},
		{"http://t/", "http://t", true},
		{" http://t ", "http://t/", true},
		{"http://t", "http://u", false},
		{"", "http://t", false},
	}
	for _, tc := range cases {
		if got := sameTower(tc.a, tc.b); got != tc.want {
			t.Errorf("sameTower(%q,%q) = %t, want %t", tc.a, tc.b, got, tc.want)
		}
	}
}

// The session file lives beside the OIDC credentials, both under the config dir, so
// XDG_CONFIG_HOME relocates it as a whole.
func TestSessionStorePathHonoursXDG(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	store, err := newSessionStore()
	if err != nil {
		t.Fatalf("newSessionStore: %v", err)
	}
	want := filepath.Join(dir, "mole", "session.json")
	if store.path != want {
		t.Fatalf("path = %q, want %q", store.path, want)
	}
}

// TestLoginInputFlagStandsInForInput covers a vendor build's input flag: registered,
// it appears on `mole login`, and its value reaches the tower as the input it names.
func TestLoginInputFlagStandsInForInput(t *testing.T) {
	saved := loginInputFlags
	t.Cleanup(func() { loginInputFlags = saved })
	loginInputFlags = []loginInputFlag{{flag: "project", input: "project", usage: "project"}}

	cmd := newLoginCmd()
	if cmd.Flags().Lookup("project") == nil {
		t.Fatal("login has no --project flag")
	}
	if err := cmd.Flags().Parse([]string{"--project", "p-1"}); err != nil {
		t.Fatal(err)
	}

	advertised := []protocol.AuthRequestInput{{Header: "X-Project-Id", Name: "project", Label: "Project"}}
	values := []string{cmd.Flags().Lookup("project").Value.String()}
	got, err := parseInputs(advertised, withInputFlags(nil, loginInputFlags, values))
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"X-Project-Id": "p-1"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("inputs = %v, want %v", got, want)
	}

	// An unset flag adds nothing, so the input is still offered on a terminal.
	if got := withInputFlags(nil, loginInputFlags, []string{""}); len(got) != 0 {
		t.Fatalf("an unset flag added %v", got)
	}
}

// A mole client signs in to one project: even when a tower offers the empty answer,
// the selection has none and an empty value is refused.
func TestLoginRequiresEveryInput(t *testing.T) {
	inputs := requireInputs([]protocol.AuthRequestInput{{
		Header: "X-Project-Id", Name: "project", Label: "Project",
		Description: "Leave empty to read across every project.", EmptyLabel: "All accessible projects",
	}})
	if in := inputs[0]; !in.Required || in.EmptyLabel != "" || in.Description != "" {
		t.Fatalf("input = %+v, want required without the empty answer", in)
	}
	if _, err := collectRequestInputs(context.Background(), nil, inputs, map[string]string{}); err == nil {
		t.Fatal("signing in without a project was accepted")
	}
}
