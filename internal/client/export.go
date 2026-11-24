package client

// Reaching OTHER tunnels from the machine running the daemon.
//
// Exporting a tunnel and consuming one are opposite directions, and only one of them
// was previously possible from a client host for longer than a command's lifetime: a
// consumer's listener lives exactly as long as the process holding the tower connection
// that serves it, so a one-shot `export` took the socket away with it when it exited.
//
// The daemon is already a process holding a tower connection for the machine's whole
// uptime, so consuming is its job. It maintains a directory of sockets, one per
// reachable tunnel, exactly as a server does -- same machinery, see internal/exportdir.

import (
	"context"

	"github.com/PacketStream-LLC/mole/internal/exportdir"
	"github.com/PacketStream-LLC/mole/internal/logs"
	"github.com/PacketStream-LLC/mole/pkg/config"
)

// runAutoExport maintains a socket per reachable tunnel until ctx ends, reconnecting
// its consumer session if it drops.
//
// A failure is reported ONCE and then retried quietly. Retrying matters because the
// common failures are transient -- the tower not up yet, a network blip -- and a daemon
// that gave up would leave the machine unable to reach anything until somebody restarted
// it. Reporting matters because some failures are not transient at all: an export
// directory that cannot be created (a read-only /run, the wrong user) would otherwise
// produce a daemon that runs, looks healthy, and silently exports nothing. Once, rather
// than every retry, because a permanent failure repeated every few seconds is a log that
// drowns out everything else it might be sitting next to.
func (c *Client) runAutoExport(ctx context.Context) {
	if err := c.autoExport(ctx); err != nil {
		logs.Errorf("not exporting reachable tunnels: %v", err)
	}
}

// autoExport serves the export directory over THIS client's own connection.
//
// It does not sign in again. Reach comes from the credential's owner and this client's
// row already reaches every tunnel that owner owns, so the connection it is holding is
// sufficient -- and the tower keys one live socket per agent id, so a second socket for
// the same id would displace this one anyway.
//
// The previous version registered a second, "ephemeral" agent with no state file. Every
// daemon start left a new client row in the tower, and so did every reconnect of a loop
// that retried every few seconds: an identity meant to vanish left a permanent row
// behind, which read as the daemon creating a new client each time it ran.
func (c *Client) autoExport(ctx context.Context) error {
	dir := exportdir.New(c.agent, c.exportDir())
	dir.Trigger = c.exportNudge
	if c.exportInterval > 0 {
		dir.Interval = c.exportInterval
	}
	// Brokering needs the RPC channel, so every socket in the directory is a dead
	// address once it drops. The directory therefore comes down with the connection
	// rather than accepting connections it can only fail -- and Run's own cleanup
	// removes the socket files. The daemon exits when its RPC drops, so there is
	// nothing here to rebuild afterwards.
	return dir.Run(ctx)
}

// exportDir is where this client's export sockets go, defaulting when unset.
func (c *Client) exportDir() string {
	if c.cfg.ExportDir != "" {
		return c.cfg.ExportDir
	}
	return config.DefaultClientExportDir()
}
