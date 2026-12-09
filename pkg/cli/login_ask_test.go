package cli

import (
	"bufio"
	"bytes"
	"strings"
	"testing"

	"github.com/PacketStream-LLC/mole/internal/protocol"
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
