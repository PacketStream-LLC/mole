package logs

import (
	"bytes"
	"strings"
	"testing"
)

// An error is reported whether or not verbose is on.
//
// This is the whole point of the package: the failure that prompted it was a socket
// closing a connection with the reason discarded, which reached the far end as a bare
// "broken pipe". Gating errors behind a flag would leave that intact for anyone who did
// not already know to pass it.
func TestErrorsAreReportedWithoutVerbose(t *testing.T) {
	var buf bytes.Buffer
	restore := SetOutput(&buf)
	defer restore()
	SetVerbose(false)
	defer SetVerbose(false)

	Errorf("could not reach tunnel %s: %v", "tun_a", "no server available")

	got := buf.String()
	if !strings.Contains(got, "tun_a") || !strings.Contains(got, "no server available") {
		t.Errorf("the error was not reported: %q", got)
	}
	if !strings.Contains(got, "error") {
		t.Errorf("the level is missing, so the line cannot be filtered: %q", got)
	}
}

// Detail is silent by default: a working daemon should not narrate every connection.
func TestDebugIsSilentByDefault(t *testing.T) {
	var buf bytes.Buffer
	restore := SetOutput(&buf)
	defer restore()
	SetVerbose(false)
	defer SetVerbose(false)

	Debugf("brokered over %s", "websocket")

	if buf.Len() != 0 {
		t.Errorf("debug output appeared without --verbose: %q", buf.String())
	}
	if Verbose() {
		t.Error("Verbose() reports true with verbose off")
	}
}

func TestDebugIsWrittenWhenVerbose(t *testing.T) {
	var buf bytes.Buffer
	restore := SetOutput(&buf)
	defer restore()
	SetVerbose(true)
	defer SetVerbose(false)

	Debugf("brokered over %s", "websocket")

	if !strings.Contains(buf.String(), "websocket") {
		t.Errorf("debug output missing with --verbose: %q", buf.String())
	}
	if !Verbose() {
		t.Error("Verbose() reports false with verbose on")
	}
}

// A trailing newline in a format string must not produce a blank line: callers write
// both forms and the output should not depend on which.
func TestWarningsAreReportedWithoutVerbose(t *testing.T) {
	var buf bytes.Buffer
	restore := SetOutput(&buf)
	defer restore()
	SetVerbose(false)

	Warnf("endpoint %s is unencrypted", "ws://203.0.113.9/data")

	if got := buf.String(); !strings.HasPrefix(got, "mole warning: ") || !strings.Contains(got, "ws://203.0.113.9/data") {
		t.Errorf("warning not reported: %q", got)
	}
}

func TestOutputIsOneLinePerMessage(t *testing.T) {
	var buf bytes.Buffer
	restore := SetOutput(&buf)
	defer restore()
	SetVerbose(false)

	Errorf("something failed\n")

	if n := strings.Count(buf.String(), "\n"); n != 1 {
		t.Errorf("wrote %d newlines, want 1: %q", n, buf.String())
	}
}
