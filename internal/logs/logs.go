// Package logs is mole's diagnostic output.
//
// It exists because the failures that matter most were the ones nothing reported. A
// socket in the export directory accepts a connection, brokering the session fails, and
// the connection is closed -- which reaches the far end as "broken pipe" and says nothing
// about which of half a dozen causes it was. The error was known at the point it
// happened and then discarded.
//
// Two levels, because there are two audiences. An operator wants to know that something
// failed and roughly where; somebody debugging wants the sequence that led there. Errors
// are therefore always reported and detail is opt-in, rather than everything being
// silent by default.
//
// It writes to stderr so that stdout stays usable for the commands that pipe data
// through it -- `mole connect` is a ProxyCommand whose stdout is the tunnel.
package logs

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync/atomic"
)

// verbose gates detail. Errors are not gated: a failure nobody is told about is the
// problem this package was added to fix.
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
// exists to produce it.
func Verbose() bool { return verbose.Load() }

// SetOutput redirects output, and returns a function restoring the previous
// destination. Tests use it; nothing else should need to.
func SetOutput(w io.Writer) func() {
	prev := out.Load()
	out.Store(&w)
	return func() { out.Store(prev) }
}

// Errorf reports a failure. Always written.
func Errorf(format string, args ...any) { write("error", format, args...) }

func Warnf(format string, args ...any) { write("warning", format, args...) }

// Debugf reports detail, only when verbose is on.
//
// It is for the steps of an operation rather than its outcome: which server was chosen,
// which transport was dialed, how a session was brokered. Those turn "it does not work"
// into a specific hop.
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
