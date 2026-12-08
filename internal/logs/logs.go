// Package logs is mole's diagnostic output. Errors are always reported and detail is
// opt-in. It writes to stderr because stdout carries data: `mole connect` is a
// ProxyCommand whose stdout is the tunnel.
package logs

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync/atomic"
)

// verbose gates detail only. Errors are never gated.
var verbose atomic.Bool

// out is the destination, swappable for tests.
var out atomic.Pointer[io.Writer]

func init() {
	var w io.Writer = os.Stderr
	out.Store(&w)
}

// SetVerbose turns detail on or off.
func SetVerbose(on bool) { verbose.Store(on) }

// Verbose reports whether detail is being written, so a caller can skip work that only
// produces it.
func Verbose() bool { return verbose.Load() }

// SetOutput redirects output and returns a function restoring the previous
// destination, for tests.
func SetOutput(w io.Writer) func() {
	prev := out.Load()
	out.Store(&w)
	return func() { out.Store(prev) }
}

// Errorf reports a failure. Always written.
func Errorf(format string, args ...any) { write("error", format, args...) }

func Warnf(format string, args ...any) { write("warning", format, args...) }

// Debugf reports detail, only when verbose is on. It is for the steps of an operation:
// which server was chosen, which transport was dialed, how a session was brokered.
func Debugf(format string, args ...any) {
	if verbose.Load() {
		write("debug", format, args...)
	}
}

func write(level, format string, args ...any) {
	w := *out.Load()
	msg := strings.TrimRight(fmt.Sprintf(format, args...), "\n")
	fmt.Fprintf(w, "mole %s: %s\n", level, msg)
}
