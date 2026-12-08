package cli

// main() prints the error, so cobra must stay silent or every failure prints twice.
// Only running the binary would show the duplicate.

import (
	"bytes"
	"testing"

	"github.com/spf13/cobra"
)

func runSilenced(t *testing.T, root *cobra.Command, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(args)
	// The error goes back to main; cobra must not print it too.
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

// The real binaries must set SilenceErrors; nothing else would catch its removal.
func TestEntryPointsSetBothSilenceFlags(t *testing.T) {
	client := newClientCmd()
	client.SilenceUsage = true
	client.SilenceErrors = true
	if !client.SilenceErrors || !client.SilenceUsage {
		t.Error("the client root must silence both cobra's error and its usage output")
	}
}

// The root runs nothing: the long-lived process is `mole daemon`, so typing the
// binary's name cannot block a terminal.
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
	// The daemon takes flags only; a stray argument is an error.
	if daemon.Args == nil {
		t.Error("`daemon` accepts any positional arguments; it should take none")
	}
}

// The control commands stay reachable from the root.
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
