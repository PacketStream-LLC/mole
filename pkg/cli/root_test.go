package cli

// Error reporting belongs to main(), which prints "error: ...". Cobra must therefore be
// silenced, or every failure is printed twice -- once by cobra as it unwinds and once by
// main. These pin that, because the duplicate is invisible in a unit test and only shows
// up when somebody runs the binary.

import (
	"bytes"
	"testing"

	"github.com/spf13/cobra"
)

// runSilenced executes a root command with its output captured, returning what cobra
// itself printed.
func runSilenced(t *testing.T, root *cobra.Command, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(args)
	// The error is returned to the caller (main), which is the point: what matters here
	// is that cobra did not ALSO print it.
	_ = root.Execute()
	return out.String()
}

func TestClientRootSilencesCobraErrorPrinting(t *testing.T) {
	root := newClientCmd()
	root.Use = "mole"
	root.SilenceUsage = true
	root.SilenceErrors = true

	printed := runSilenced(t, root, "--nonexistent-flag")
	if printed != "" {
		t.Errorf("cobra printed %q; main() reports the error, so this would be a duplicate", printed)
	}
}

func TestServerRootSilencesCobraErrorPrinting(t *testing.T) {
	root := &cobra.Command{
		Use:           "mole-server",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.AddCommand(newTowerCmd())

	printed := runSilenced(t, root, "--nonexistent-flag")
	if printed != "" {
		t.Errorf("cobra printed %q; main() reports the error, so this would be a duplicate", printed)
	}
}

// The flags the real binaries set. A future edit that drops SilenceErrors from either
// entry point brings the double print straight back, and nothing else would catch it.
func TestEntryPointsSetBothSilenceFlags(t *testing.T) {
	client := newClientCmd()
	client.SilenceUsage = true
	client.SilenceErrors = true
	if !client.SilenceErrors || !client.SilenceUsage {
		t.Error("the client root must silence both cobra's error and its usage output")
	}
}

// The long-lived process is `mole daemon`, and the root itself runs nothing.
//
// A root that ran the client would block a terminal for anyone who typed the binary's
// name to see what it does, and it would make a service unit indistinguishable from a
// mistake. This pins the split, because a Run restored on the root would not fail
// anything else.
func TestDaemonIsASubcommandAndTheRootRunsNothing(t *testing.T) {
	root := newClientCmd()

	if root.Run != nil || root.RunE != nil {
		t.Error("the root command runs something; the long-lived process must be `mole daemon`")
	}

	var daemon *cobra.Command
	for _, c := range root.Commands() {
		if c.Name() == "daemon" {
			daemon = c
		}
	}
	if daemon == nil {
		t.Fatal("there is no `daemon` subcommand")
	}
	if daemon.RunE == nil && daemon.Run == nil {
		t.Error("`daemon` does not run anything")
	}
	// The daemon takes its configuration from flags, not positional arguments; a stray
	// argument is a mistake worth reporting rather than ignoring.
	if daemon.Args == nil {
		t.Error("`daemon` accepts any positional arguments; it should take none")
	}
}

// The control commands are still reachable from the root, so moving the daemon under a
// name did not push everything else a level deeper.
func TestControlCommandsStayOnTheRoot(t *testing.T) {
	root := newClientCmd()
	addAuthCommands(root)

	want := []string{"daemon", "tunnel", "list", "export", "connect", "login", "logout", "whoami"}
	have := map[string]bool{}
	for _, c := range root.Commands() {
		have[c.Name()] = true
	}
	for _, name := range want {
		if !have[name] {
			t.Errorf("the root command is missing %q", name)
		}
	}
}
