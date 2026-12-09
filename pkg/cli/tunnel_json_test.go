package cli

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"path/filepath"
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
			w.Write([]byte(`{"tunnels":[{"id":"t1","name":"web","client_id":"c1","mode":"relayed"},{"id":"t2","name":"db","client_id":"c2","mode":"direct"}]}`))
		case "/v1/tunnels/t1/config":
			if failing {
				http.Error(w, "down", http.StatusBadGateway)
				return
			}
			w.Write([]byte(`{"id":"t1","name":"web","client_id":"c1","target":"127.0.0.1:8080","mode":"relayed"}`))
		case "/v1/clients":
			w.Write([]byte(`{"clients":[{"id":"c1","name":"mac"},{"id":"c2","name":"nas"}]}`))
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
	if got, want := run(newClientListCmd()), `{"client_id":"c1","tunnels":[{"id":"t1","name":"web","client_id":"c1","client_name":"mac","mode":"relayed"},{"id":"t2","name":"db","client_id":"c2","client_name":"nas","mode":"direct"}]}`+"\n"; got != want {
		t.Fatalf("list:\n%s\nwant:\n%s", got, want)
	}

	// A tower that fails on a target is not a tunnel that keeps its target to itself.
	failing = true
	if out, err := execute(newTunnelCmd(), "list"); err == nil {
		t.Fatalf("a failing tower was listed as: %s", out)
	}
}
