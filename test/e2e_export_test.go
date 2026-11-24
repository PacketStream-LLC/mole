package e2e

import (
	"context"
	"net"
	"path/filepath"
	"testing"
	"time"
)

// TestExportSurfaces exercises molesdk Export to BOTH a TCP listener and a UDS
// listener, dialing through each and round-tripping bytes.
func TestExportSurfaces(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	consumer, tunnelID := setupSingleOwner(t, ctx, "")

	t.Run("tcp", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("tcp listen: %v", err)
		}
		exp := consumer.Export(ctx, tunnelID, ln)
		defer exp.Close()

		conn := dialExport(t, "tcp", ln.Addr().String())
		defer conn.Close()
		roundTrip(t, conn, []byte("hello over tcp export"))
	})

	t.Run("uds", func(t *testing.T) {
		sock := filepath.Join(t.TempDir(), "export.sock")
		ln, err := net.Listen("unix", sock)
		if err != nil {
			t.Fatalf("uds listen: %v", err)
		}
		exp := consumer.Export(ctx, tunnelID, ln)
		defer exp.Close()

		conn := dialExport(t, "unix", sock)
		defer conn.Close()
		roundTrip(t, conn, []byte("hello over uds export"))
	})
}

// dialExport dials a local export listener, retrying briefly until ready.
func dialExport(t *testing.T, network, addr string) net.Conn {
	t.Helper()
	var lastErr error
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout(network, addr, 200*time.Millisecond)
		if err == nil {
			return conn
		}
		lastErr = err
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("dial export %s/%s: %v", network, addr, lastErr)
	return nil
}
