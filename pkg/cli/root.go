// Package cli wires the two binaries: `mole`, the edge client, and `mole-server`, which
// runs the tower or the server role. The long-lived process is always a named
// subcommand; everything else returns promptly.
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

// ExecuteClient runs the `mole` client binary. A bare `mole` prints help, so typing the
// binary's name cannot block a terminal.
func ExecuteClient() error {
	root := newClientCmd()
	root.Use = "mole"
	root.Short = "mole edge client: export local services and/or consume tunnels"
	root.Version = version()
	root.SilenceUsage = true
	// main() reports the error, so cobra must not, or every failure prints twice.
	root.SilenceErrors = true
	addAuthCommands(root)
	addVerboseFlag(root)

	ctx, cancel := signalContext()
	defer cancel()
	return root.ExecuteContext(ctx)
}

// addVerboseFlag wires -v/--verbose, which logs the steps that led to an error.
func addVerboseFlag(root *cobra.Command) {
	var verbose bool
	root.PersistentFlags().BoolVarP(&verbose, "verbose", "v", false,
		"report each step to stderr (errors are always reported)")
	root.PersistentPreRun = func(*cobra.Command, []string) { logs.SetVerbose(verbose) }
}

// ExecuteServer runs the `mole-server` binary: the tower and the server roles.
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
	root.AddCommand(newZeroRatingCmd())
	addVerboseFlag(root)
	return root.Execute()
}

// signalContext returns a context cancelled on SIGINT/SIGTERM. The first signal drains
// gracefully; a second exits at once.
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
