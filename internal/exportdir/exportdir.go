// Package exportdir maintains a directory of Unix domain sockets, one per TCP tunnel an
// agent can reach. Sockets are named after the tunnel id, because a tunnel name is
// unique only within one client and an agent can reach several.
package exportdir

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/PacketStream-LLC/mole/internal/agent"
	"github.com/PacketStream-LLC/mole/internal/logs"
	"github.com/PacketStream-LLC/mole/internal/protocol"
)

// DefaultInterval is how often the directory is reconciled against the reachable set.
// The ticker is needed because a tunnel added on another client of the same owner is
// not pushed to this agent.
const DefaultInterval = 15 * time.Second

// A socket in this directory reaches its tunnel with no further authentication, so
// both the directory and the sockets are owner-only. The directory mode is what
// enforces it: net.Listen creates the socket under the process umask, and the 0700
// directory covers the moment before the chmod. To share access with another service,
// run it as the same user.
const (
	DirMode    os.FileMode = 0o700
	SocketMode os.FileMode = 0o600
)

// Dir maintains the export directory for one agent.
type Dir struct {
	client *agent.Agent
	dir    string
	// Interval overrides DefaultInterval when non-zero.
	Interval time.Duration
	// Trigger, when set, reconciles as soon as it receives, in addition to the ticker. A
	// missed nudge costs at most one interval.
	Trigger <-chan struct{}

	mu       sync.Mutex
	exported map[string]*entry // tunnel id -> live export
}

// entry is one live export.
type entry struct {
	exp  *agent.Exporter
	path string
}

// New returns a Dir that exports everything client can reach into dir.
func New(client *agent.Agent, dir string) *Dir {
	return &Dir{
		client:   client,
		dir:      dir,
		exported: make(map[string]*entry),
	}
}

func socketName(tunnelID string) string { return tunnelID + ".sock" }

// Run creates the directory, reconciles it until ctx is cancelled, then removes every
// socket it created, since a leftover socket file is an address that answers nothing.
func (d *Dir) Run(ctx context.Context) error {
	if d.dir == "" {
		return errors.New("exportdir: auto-export is enabled but the export directory is empty")
	}
	if err := os.MkdirAll(d.dir, DirMode); err != nil {
		return fmt.Errorf("create export dir: %w", err)
	}
	// MkdirAll leaves an existing directory's mode alone and applies the umask to a new
	// one, so the mode is set explicitly.
	if err := os.Chmod(d.dir, DirMode); err != nil {
		return fmt.Errorf("secure export dir: %w", err)
	}

	interval := d.Interval
	if interval <= 0 {
		interval = DefaultInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	d.Reconcile(ctx)
	for {
		select {
		case <-ctx.Done():
			d.CloseAll()
			return nil
		case <-ticker.C:
			d.Reconcile(ctx)
		case <-d.Trigger:
			d.Reconcile(ctx)
		}
	}
}

// Reconcile ensures there is one socket per reachable tunnel and none for a tunnel that
// is no longer reachable. A failure to list keeps the directory as it is: the tower
// being briefly unreachable must not drop every working socket.
func (d *Dir) Reconcile(ctx context.Context) {
	tunnels, err := d.client.ListTunnels(ctx, "")
	if err != nil {
		logs.Debugf("export dir %s: could not list reachable tunnels, keeping the current set: %v",
			d.dir, err)
		return
	}
	want := make(map[string]bool, len(tunnels))
	for _, t := range tunnels {
		// A socket here is a stream; a UDP tunnel is exported to a port, with `mole export --udp`.
		if t.Protocol == protocol.ProtocolUDP {
			continue
		}
		want[t.ID] = true
	}

	d.mu.Lock()
	for id, e := range d.exported {
		if !want[id] {
			d.drop(id, e)
		}
	}
	d.mu.Unlock()

	for id := range want {
		d.ensure(ctx, id, filepath.Join(d.dir, socketName(id)))
	}
}

func (d *Dir) ensure(ctx context.Context, tunnelID, path string) {
	d.mu.Lock()
	if _, ok := d.exported[tunnelID]; ok {
		d.mu.Unlock()
		return
	}
	d.mu.Unlock()

	ln, err := listenUnix(path)
	if err != nil {
		// The cause is usually permanent: the directory is not writable, or the path is too
		// long for a Unix socket.
		logs.Errorf("tunnel %s: could not bind %s, so it is not available locally: %v",
			tunnelID, path, err)
		return
	}
	logs.Debugf("tunnel %s: bound %s", tunnelID, path)
	exp := d.client.Export(ctx, tunnelID, ln)

	d.mu.Lock()
	// Another reconcile may have raced this one. Keep the recorded entry, so the map and
	// the filesystem agree about the owner.
	if existing, ok := d.exported[tunnelID]; ok {
		d.mu.Unlock()
		_ = exp.Close()
		if existing.path != path {
			_ = os.Remove(path)
		}
		return
	}
	d.exported[tunnelID] = &entry{exp: exp, path: path}
	d.mu.Unlock()
}

// drop closes one export and removes its socket. The caller holds d.mu.
func (d *Dir) drop(tunnelID string, e *entry) {
	_ = e.exp.Close()
	_ = os.Remove(e.path)
	delete(d.exported, tunnelID)
}

// CloseAll closes every export and removes every socket this Dir created.
func (d *Dir) CloseAll() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for id, e := range d.exported {
		d.drop(id, e)
	}
}

// Paths returns the socket path currently bound for each tunnel, for reporting.
func (d *Dir) Paths() map[string]string {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make(map[string]string, len(d.exported))
	for id, e := range d.exported {
		out[id] = e.path
	}
	return out
}

var ErrNotASocket = errors.New("refusing to replace a file that is not a socket")

func RemoveStaleSocket(path string) error {
	fi, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("%s: %w", path, ErrNotASocket)
	}
	return os.Remove(path)
}

// listenUnix binds a socket at path with SocketMode.
func listenUnix(path string) (net.Listener, error) {
	// A leftover file makes bind fail with EADDRINUSE whether or not anything is
	// listening, so a crash would otherwise leave the tunnel unexportable.
	if err := RemoveStaleSocket(path); err != nil {
		return nil, err
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	// net.Listen applied the umask. A socket that cannot be set to SocketMode is not
	// served.
	if err := os.Chmod(path, SocketMode); err != nil {
		_ = ln.Close()
		_ = os.Remove(path)
		return nil, err
	}
	return ln, nil
}
