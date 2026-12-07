package cli

import (
	"bytes"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// A request piped in whole ends stdin before the answer arrives; connect must still
// wait for the answer. It used to quit at stdin's end and print nothing.
func TestPipeWaitsForTheAnswerAfterInputEnds(t *testing.T) {
	conn, far := net.Pipe()
	go func() {
		defer far.Close()
		req := make([]byte, len("request"))
		if _, err := io.ReadFull(far, req); err != nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
		_, _ = far.Write([]byte("answer to " + string(req)))
	}()

	var out bytes.Buffer
	pipe(t.Context(), conn, strings.NewReader("request"), &out)
	if out.String() != "answer to request" {
		t.Fatalf("got %q, want the answer sent after input ended", out.String())
	}
}
