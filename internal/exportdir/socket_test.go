package exportdir

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestRemoveStaleSocketRefusesRegularFiles(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(path, []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RemoveStaleSocket(path); !errors.Is(err, ErrNotASocket) {
		t.Fatalf("RemoveStaleSocket on a regular file = %v, want ErrNotASocket", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the regular file was removed: %v", err)
	}
}

func TestRemoveStaleSocketClearsSocketsAndMissingPaths(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("", "mole-sock")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	_ = ln.Close()

	if err := RemoveStaleSocket(path); err != nil {
		t.Fatalf("RemoveStaleSocket on a stale socket: %v", err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale socket still present: %v", err)
	}
	if err := RemoveStaleSocket(path); err != nil {
		t.Fatalf("RemoveStaleSocket on a missing path: %v", err)
	}
}
