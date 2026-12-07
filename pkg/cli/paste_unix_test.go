//go:build unix

package cli

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestPasteLineReadsALineAndLetsGoWhenCancelled(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	fd := int(r.Fd())

	_, _ = w.WriteString("http://127.0.0.1/callback?code=c\n")
	line, err := pasteLineFrom(context.Background(), fd)
	if err != nil || line != "http://127.0.0.1/callback?code=c" {
		t.Fatalf("pasteLineFrom = %q, %v", line, err)
	}

	// The redirect won: the reader must return without reading what is typed next,
	// which belongs to the project picker.
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _, _ = pasteLineFrom(ctx, fd); close(done) }()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("pasteLineFrom did not return after cancel")
	}
	_, _ = w.WriteString("next answer\n")
	buf := make([]byte, 64)
	n, _ := r.Read(buf)
	if string(buf[:n]) != "next answer\n" {
		t.Fatalf("the next input was taken: read %q", buf[:n])
	}
}
