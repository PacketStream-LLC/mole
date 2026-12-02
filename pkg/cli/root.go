// Package cli wires the mole command-line interface. mole ships as two
// binaries: `mole` is the edge client (exports local services and/or consumes
// tunnels) and `mole-server` carries the server-side roles selected by
// subcommand: tower (control plane) and server (the data plane that reaches
// all tunnels). Each command loads configuration from defaults, an optional
// JSON file and environment variable overrides.
//
// In both binaries the long-lived process is a named subcommand -- `mole daemon`,
// `mole-server tower`, `mole-server server` -- and everything else returns promptly.
package cli

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"

	"github.com/PacketStream-LLC/mole/internal/logs"
	"github.com/spf13/cobra"
)

// Version is the release this binary was built from, set at link time with
// -ldflags "-X github.com/PacketStream-LLC/mole/pkg/cli.Version=v1.2.3".
var Version = "dev"

// version is what --version prints: the linked Version, else the module version
// `go install ...@v1.2.3` records.
func version() string {
	if Version == "dev" {
		if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
			return bi.Main.Version
		}
	}
	return Version
}

// ExecuteClient runs the `mole` client binary.
//
// The long-lived process is `mole daemon`; the other subcommands manage tunnels and
// consume them, and all return promptly. A bare `mole` prints help rather than starting
// anything, so typing the binary's name cannot block a terminal by surprise.
func ExecuteClient() error {
	root := newClientCmd()
	root.Use = "mole"
	root.Short = "mole edge client: export local services and/or consume tunnels"
	root.Version = version()
	root.SilenceUsage = true
	// main() reports the error, so cobra must not: otherwise every failure prints
	// twice, once here and once there.
	root.SilenceErrors = true
	addAuthCommands(root)
	addVerboseFlag(root)

	ctx, cancel := signalContext()
	defer cancel()
	return root.ExecuteContext(ctx)
}

// addVerboseFlag wires -v/--verbose on a root command.
//
// It is persistent so it works on every subcommand, and applied in a PersistentPreRun so
// it takes effect before any of them does anything. Errors are reported either way; this
// adds the steps that led to one, which is the difference between "it does not work" and
// knowing which hop failed.
func addVerboseFlag(root *cobra.Command) {
	var verbose bool
	root.PersistentFlags().BoolVarP(&verbose, "verbose", "v", false,
		"report each step to stderr (errors are always reported)")
	root.PersistentPreRun = func(*cobra.Command, []string) { logs.SetVerbose(verbose) }
}

// ExecuteServer runs the `mole-server` binary, which hosts the server-side
// roles: the control-plane tower and the server.
func ExecuteServer() error {
	root := &cobra.Command{
		Use:          "mole-server",
		Short:        "mole server-side roles: control-plane tower and server",
		Version:      version(),
		SilenceUsage: true,
		// main() reports the error, so cobra must not print it as well.
		SilenceErrors: true,
	}
	root.AddCommand(newTowerCmd())
	root.AddCommand(newServerCmd())
	root.AddCommand(newUsersCmd())
	root.AddCommand(newTokensCmd())
	addVerboseFlag(root)
	return root.Execute()
}

// signalContext returns a context cancelled on SIGINT/SIGTERM.
//
// The first signal is a graceful stop: a server drains, handing its clients to the
// others before it exits. A second one exits at once, for an operator who does not
// want to wait out the drain.
func signalContext() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan os.Signal, 2)
	signal.Notify(ch, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-ch
		cancel()
		<-ch
		fmt.Fprintln(os.Stderr, "second signal received; exiting without finishing the shutdown")
		os.Exit(130)
	}()
	return ctx, cancel
}
