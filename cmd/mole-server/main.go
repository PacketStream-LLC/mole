// Command mole-server hosts the server-side roles selected by subcommand:
// tower (control plane: REST + RPC websocket, owns the database) and server
// (data plane that reaches all tunnels and serves the tunnel listener).
// The edge client lives in the separate mole binary. See `mole-server --help`.
package main

import (
	"fmt"
	"os"

	"github.com/PacketStream-LLC/mole/pkg/cli"
)

func main() {
	if err := cli.ExecuteServer(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
