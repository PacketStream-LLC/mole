package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/towerclient"
)

// Not parallel: loginAsker is the process's one asker.
func TestAskJSONAsksOnStdoutAndReadsAnswersFromStdin(t *testing.T) {
	var out bytes.Buffer
	loginAsker = &asker{in: bufio.NewReader(strings.NewReader("alice\r\ns3cret pass\nproj-2\n")), out: &out}
	t.Cleanup(func() { loginAsker = nil })
	t.Setenv("MOLE_USERNAME", "")
	t.Setenv("MOLE_PASSWORD", "")

	if name, err := readUsername(""); err != nil || name != "alice" {
		t.Fatalf("username = %q, %v", name, err)
	}
	if pw, err := readLoginPassword(""); err != nil || pw != "s3cret pass" {
		t.Fatalf("password = %q, %v", pw, err)
	}
	inputs := []protocol.AuthRequestInput{{Name: "project", Header: "X-Project", Label: "Project", Required: true}}
	headers, err := collectRequestInputs(t.Context(), nil, inputs, map[string]string{})
	if err != nil || headers["X-Project"] != "proj-2" {
		t.Fatalf("inputs = %v, %v", headers, err)
	}
	want := `{"ask":"username","label":"Username"}
{"ask":"password","label":"Password","secret":true}
{"ask":"project","label":"Project"}
`
	if out.String() != want {
		t.Fatalf("asked:\n%s\nwant:\n%s", out.String(), want)
	}
	if _, err := readUsername(""); err == nil {
		t.Fatal("a closed stdin was taken for an answer")
	}
}

func TestInputNamesUseTheChoiceLabel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/client-auth/methods":
			_ = json.NewEncoder(w).Encode(protocol.AuthMethodsResponse{Methods: []protocol.AuthMethod{{
				RequestInputs: []protocol.AuthRequestInput{{Header: "PS-Project-Id", Name: "Project", ChoicesPath: "/choices"}},
			}}})
		case "/choices":
			_ = json.NewEncoder(w).Encode(protocol.AuthInputChoicesResponse{Choices: []protocol.AuthInputChoice{
				{Value: "p1", Label: "Other"}, {Value: "p2", Label: "Acme"},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	got := inputNames(context.Background(), towerclient.NewREST(srv.URL, nil), map[string]string{"PS-Project-Id": "p2"})
	if len(got) != 1 || got["project"] != "Acme" {
		t.Fatalf("got %v", got)
	}
}

func TestConsoleURLFollowsWhatTheTowerAdvertises(t *testing.T) {
	s := func(v string) *string { return &v }
	for _, c := range []struct {
		advertised *string
		want       string
	}{
		{nil, "https://tower.example.com"},                              // a tower from before the field
		{s("/ui/"), "https://tower.example.com/ui/"},                    // the tower's own console
		{s("https://portal.example.com"), "https://portal.example.com"}, // a console elsewhere
		{s(""), ""}, // no console at all
	} {
		if got := consoleURL("https://tower.example.com", c.advertised); got != c.want {
			t.Errorf("consoleURL(%v) = %q, want %q", c.advertised, got, c.want)
		}
	}
}
