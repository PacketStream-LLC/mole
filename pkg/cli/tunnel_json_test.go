package cli

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/spf13/cobra"
)

// The two lists differ in what they show of the same tunnels: this client's with their
// targets, or all of them with the client each is on.
func TestTunnelListsAsJSON(t *testing.T) {
	isolateCredentials(t)
	state := filepath.Join(t.TempDir(), "state.json")
	if err := config.SaveState(state, config.AgentState{ID: "c1"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MOLE_CLIENT_STATE_FILE", state)

	failing := false
	tower := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/tunnels":
			w.Write([]byte(`{"tunnels":[{"id":"t1","name":"web","client_id":"c1","mode":"relayed"},{"id":"t2","name":"db","client_id":"c2","mode":"direct","direct_only":true}]}`))
		case "/v1/tunnels/t1/config":
			if failing {
				http.Error(w, "down", http.StatusBadGateway)
				return
			}
			w.Write([]byte(`{"id":"t1","name":"web","client_id":"c1","target":"127.0.0.1:8080","mode":"relayed"}`))
		case "/v1/clients":
			w.Write([]byte(`{"clients":[{"id":"c1","name":"mac","connected":true},{"id":"c2","name":"nas"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer tower.Close()

	execute := func(cmd *cobra.Command, args ...string) (string, error) {
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetArgs(append(args, "--json", "--tower", tower.URL, "--token", "x"))
		err := cmd.Execute()
		return out.String(), err
	}
	run := func(cmd *cobra.Command, args ...string) string {
		t.Helper()
		out, err := execute(cmd, args...)
		if err != nil {
			t.Fatalf("%s %v: %v", cmd.Name(), args, err)
		}
		return out
	}

	if got, want := run(newTunnelCmd(), "list"), `{"client_id":"c1","tunnels":[{"id":"t1","name":"web","client_id":"c1","target":"127.0.0.1:8080","mode":"relayed"}]}`+"\n"; got != want {
		t.Fatalf("tunnel list:\n%s\nwant:\n%s", got, want)
	}
	if got, want := run(newClientListCmd()), `{"client_id":"c1","tunnels":[{"id":"t1","name":"web","client_id":"c1","client_name":"mac","client_connected":true,"mode":"relayed"},{"id":"t2","name":"db","client_id":"c2","client_name":"nas","client_connected":false,"mode":"direct","direct_only":true}]}`+"\n"; got != want {
		t.Fatalf("list:\n%s\nwant:\n%s", got, want)
	}

	// A tower that fails on a target is not a tunnel that keeps its target to itself.
	failing = true
	if out, err := execute(newTunnelCmd(), "list"); err == nil {
		t.Fatalf("a failing tower was listed as: %s", out)
	}
}

// An edit sends only what was given: a flag left out must not reset the field.
func TestTunnelEditSendsOnlyTheFlagsGiven(t *testing.T) {
	isolateCredentials(t)
	var sent string
	tower := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/tunnels" {
			w.Write([]byte(`{"tunnels":[{"id":"t1","name":"web","client_id":"c1","mode":"relayed"}]}`))
			return
		}
		if r.Method != http.MethodPatch || r.URL.Path != "/v1/tunnels/t1" {
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		sent = string(body)
		w.Write([]byte(`{"id":"t1","name":"web","client_id":"c1","target":"127.0.0.1:9090","mode":"relayed"}`))
	}))
	defer tower.Close()

	cmd := newTunnelCmd()
	cmd.SetOut(io.Discard)
	cmd.SetArgs([]string{"edit", "t1", "--target", "9090", "--proxy-protocol", "", "--tower", tower.URL, "--token", "x"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if want := `{"target":"127.0.0.1:9090","proxy_protocol":""}`; strings.TrimSpace(sent) != want {
		t.Fatalf("sent %s, want %s", sent, want)
	}

	// Off is a value to send, unlike a flag that was not given.
	cmd = newTunnelCmd()
	cmd.SetOut(io.Discard)
	cmd.SetArgs([]string{"edit", "t1", "--direct-only=false", "--tower", tower.URL, "--token", "x"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if want := `{"direct_only":false}`; strings.TrimSpace(sent) != want {
		t.Fatalf("sent %s, want %s", sent, want)
	}

	cmd = newTunnelCmd()
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"edit", "t1", "--tower", tower.URL, "--token", "x"})
	if err := cmd.Execute(); err == nil {
		t.Fatal("an edit that changes nothing should be refused")
	}
}

func TestUnregisterRemovesTheClientAndItsLocalIdentity(t *testing.T) {
	isolateCredentials(t)
	deleted := ""
	tower := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/tunnels":
			w.Write([]byte(`{"tunnels":[{"id":"t1","name":"web","client_id":"c1","mode":"relayed"},{"id":"t2","name":"x","client_id":"c2","mode":"relayed"}]}`))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/clients/"):
			deleted = strings.TrimPrefix(r.URL.Path, "/v1/clients/")
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer tower.Close()

	cfg := filepath.Join(t.TempDir(), "client.json")
	state := filepath.Join(filepath.Dir(cfg), "state.json")
	os.WriteFile(cfg, []byte(`{"state_file":"`+filepath.ToSlash(state)+`"}`), 0o600)
	os.WriteFile(state, []byte(`{"id":"c1"}`), 0o600)
	run := func(args ...string) (string, error) {
		var out strings.Builder
		cmd := newUnregisterCmd()
		cmd.SetOut(&out)
		cmd.SetErr(io.Discard)
		cmd.SetArgs(append(args, "--config", cfg, "--tower", tower.URL, "--token", "x"))
		return out.String(), cmd.Execute()
	}

	if _, err := run(); err == nil || deleted != "" {
		t.Fatalf("without --yes nothing may be removed (err %v, deleted %q)", err, deleted)
	}
	// Another machine's client leaves this one's identity alone.
	if _, err := run("--client", "c2", "--yes"); err != nil || deleted != "c2" {
		t.Fatalf("err %v, deleted %q", err, deleted)
	}
	if _, err := os.Stat(state); err != nil {
		t.Fatal("removing another client dropped this machine's identity")
	}
	if _, err := run("--yes"); err != nil || deleted != "c1" {
		t.Fatalf("err %v, deleted %q", err, deleted)
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatal("this machine's identity should be forgotten")
	}
}

func TestRenameSendsTheNameEvenWhenEmpty(t *testing.T) {
	isolateCredentials(t)
	var sent string
	tower := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch || r.URL.Path != "/v1/clients/c1" {
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		sent = strings.TrimSpace(string(body))
		w.Write([]byte(`{"id":"c1","name":"desk"}`))
	}))
	defer tower.Close()

	for name, want := range map[string]string{"desk": `{"name":"desk"}`, "": `{"name":""}`} {
		cmd := newRenameCmd()
		cmd.SetOut(io.Discard)
		cmd.SetArgs([]string{name, "--client", "c1", "--tower", tower.URL, "--token", "x"})
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		if sent != want {
			t.Fatalf("sent %s, want %s", sent, want)
		}
	}
}
