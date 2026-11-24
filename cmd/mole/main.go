// Command mole is the edge client: it signs in to the tower, may export local
// services as tunnels, and can consume tunnels the caller owns via its
// subcommands. The server-side roles (tower, server) live in the separate
// mole-server binary. See `mole --help`.
package main

import (
	"fmt"
	"os"

	"github.com/PacketStream-LLC/mole/pkg/cli"
)

func main() {
	if err := cli.ExecuteClient(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
