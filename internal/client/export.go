package client

// The daemon holds a tower connection for the machine's whole uptime, so it maintains
// the directory of sockets for reachable tunnels. A one-shot command's listener would
// go away when the command exits. The machinery is shared with the server; see
// internal/exportdir.

import (
	"context"

	"github.com/PacketStream-LLC/mole/internal/exportdir"
	"github.com/PacketStream-LLC/mole/internal/logs"
	"github.com/PacketStream-LLC/mole/pkg/config"
)

// runAutoExport maintains a socket per reachable tunnel until ctx ends, reconnecting
// its consumer session if it drops. A failure is logged once and then retried quietly:
// most are transient, but a permanent one (an export directory that cannot be created)
// must be visible without flooding the log.
func (c *Client) runAutoExport(ctx context.Context) {
	if err := c.autoExport(ctx); err != nil {
		logs.Errorf("not exporting reachable tunnels: %v", err)
	}
}

// autoExport serves the export directory over this client's own connection. It does
// not sign in again: this client's row already reaches every tunnel its owner owns, and
// the tower keeps one live socket per agent id, so a second would displace this one.
func (c *Client) autoExport(ctx context.Context) error {
	dir := exportdir.New(c.agent, c.exportDir())
	dir.Trigger = c.exportNudge
	if c.exportInterval > 0 {
		dir.Interval = c.exportInterval
	}
	// Brokering needs the RPC channel, so the directory comes down with the connection
	// and Run's cleanup removes the socket files.
	return dir.Run(ctx)
}

func (c *Client) exportDir() string {
	if c.cfg.ExportDir != "" {
		return c.cfg.ExportDir
	}
	return config.DefaultClientExportDir()
}
