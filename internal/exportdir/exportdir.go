// Package exportdir maintains a directory of Unix domain sockets, one per tunnel an
// agent can reach, so a tunnel is available locally as a file path.
//
// Both roles that hold a long-lived tower connection use it, for the same reason and
// with the same code: a listener is only useful for as long as something is holding the
// connection that serves it, and the daemon is that something. A one-shot command that
// opened its own listener would take it away again when it exited.
//
// Sockets are named after the tunnel ID. An id is allocated by the tower and unique
// everywhere, so one tunnel is one path and there is nothing to disambiguate. A name
// would read better in a config file, but a name is only unique within a client, and an
// agent reaches more than one -- so the same path would mean different tunnels depending
// on what else happened to be reachable, which is worse than an opaque path that is
// always right.
//
// The roles therefore differ only in the reach they reconcile against: a client sees its
// owner's tunnels, a server sees all of them.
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
)

// DefaultInterval is how often the directory is reconciled against the reachable set.
//
// Reconciling on a ticker is what makes a tunnel that appeared elsewhere show up here:
// most changes to an agent's OWN tunnels arrive as a push, but a tunnel added on a
// different client of the same owner is nothing this agent is told about.
const DefaultInterval = 15 * time.Second

// Permissions.
//
// A socket in this directory is a credential: connecting to it reaches the tunnel,
// with no further authentication of any kind. So it is owner-only, and the directory
// containing it is owner-only too.
//
// The directory mode is what actually enforces it. net.Listen("unix") creates the
// socket under the process umask, so there is a moment between bind and chmod when the
// file itself is more permissive than intended; a 0700 directory means nothing else can
// traverse to it during that moment. The explicit chmod then makes the file's own mode
// honest rather than umask-dependent.
//
// Sharing access with another service -- an nginx worker, say -- is done by running it
// as the same user, which is what the deployment in deploy/test already does. A group
// would need a group to configure, and a world-writable socket handing out tunnel
// access is not a default worth offering.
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
	// Trigger, when set, reconciles as soon as it receives, in addition to the ticker.
	//
	// The ticker is the floor, not the mechanism: an agent that has just been told its
	// tunnels changed should not wait out an interval to act on it. Nothing depends on
	// a nudge arriving, so a missed one costs at most one interval of staleness.
	Trigger <-chan struct{}

	mu       sync.Mutex
	exported map[string]*entry // tunnel id -> live export
}

// entry is one live export: the socket it bound and the exporter serving it.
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

// socketName is the file name for a tunnel: its id, which is unique everywhere.
func socketName(tunnelID string) string { return tunnelID + ".sock" }

// Run creates the directory, reconciles it until ctx is cancelled, then removes every
// socket it created.
//
// The cleanup is not a nicety: a socket file left behind is an address that answers
// nothing, and on the next start it would be indistinguishable from one this agent had
// legitimately bound. Reconcile clears a stale file before binding for that reason too,
// since a crash leaves no chance to run this.
func (d *Dir) Run(ctx context.Context) error {
	if d.dir == "" {
		return errors.New("exportdir: auto-export is enabled but the export directory is empty")
	}
	if err := os.MkdirAll(d.dir, DirMode); err != nil {
		return fmt.Errorf("create export dir: %w", err)
	}
	// MkdirAll leaves an EXISTING directory's mode alone, and the mode it applies to a
	// new one is masked by the umask. Neither is good enough for a directory whose mode
	// is the access control, so it is set explicitly.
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

// Reconcile ensures there is exactly one socket per reachable tunnel, and none for a
// tunnel that is no longer reachable.
//
// A failure to list is not a reason to tear the directory down. The tower being briefly
// unreachable says nothing about which tunnels exist, and treating it as "nothing is
// reachable" would drop every working socket on a blip.
func (d *Dir) Reconcile(ctx context.Context) {
	tunnels, err := d.client.ListTunnels(ctx, "")
	if err != nil {
		logs.Debugf("export dir %s: could not list reachable tunnels, keeping the current set: %v",
			d.dir, err)
		return
	}
	want := make(map[string]bool, len(tunnels))
	for _, t := range tunnels {
		want[t.ID] = true
	}

	// Drop what is no longer reachable before adding, so a socket for a tunnel that
	// went away is gone rather than left behind as an address answering nothing.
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

// ensure binds the socket for one tunnel, if it is not already bound.
func (d *Dir) ensure(ctx context.Context, tunnelID, path string) {
	d.mu.Lock()
	if _, ok := d.exported[tunnelID]; ok {
		d.mu.Unlock()
		return
	}
	d.mu.Unlock()

	ln, err := listenUnix(path)
	if err != nil {
		// A socket that cannot be bound is a tunnel that is silently unreachable from
		// this machine, and the cause is usually permanent: the directory is not
		// writable, or the path is too long for a Unix socket. Worth saying once.
		logs.Errorf("tunnel %s: could not bind %s, so it is not available locally: %v",
			tunnelID, path, err)
		return
	}
	logs.Debugf("tunnel %s: bound %s", tunnelID, path)
	exp := d.client.Export(ctx, tunnelID, ln)

	d.mu.Lock()
	// Another reconcile may have raced us. Prefer the one already recorded and give
	// this one back, so the map and the filesystem cannot disagree about the owner.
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

// listenUnix binds a socket at path with the intended mode, clearing any stale file
// left by a previous run.
func listenUnix(path string) (net.Listener, error) {
	// A leftover file makes bind fail with EADDRINUSE whether or not anything is
	// listening, so a crash would otherwise leave the tunnel permanently unexportable.
	if err := RemoveStaleSocket(path); err != nil {
		return nil, err
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	// The mode net.Listen produced is the umask's, which is the deployment's rather
	// than this decision. Set it, and refuse to serve a socket we could not secure --
	// the alternative is a reachable tunnel behind a permission nobody chose.
	if err := os.Chmod(path, SocketMode); err != nil {
		_ = ln.Close()
		_ = os.Remove(path)
		return nil, err
	}
	return ln, nil
}
