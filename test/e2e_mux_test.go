package e2e

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"sync"
	"testing"
)

// TestMultiplexing opens concurrent Dials to one tunnel over a single consuming client
// and checks that every stream round-trips.
func TestMultiplexing(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	consumer, tunnelID := setupSingleOwner(t, ctx, "")

	const n = 16
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			conn, err := consumer.Dial(ctx, tunnelID)
			if err != nil {
				errs[idx] = fmt.Errorf("dial %d: %w", idx, err)
				return
			}
			defer conn.Close()
			msg := []byte(fmt.Sprintf("stream-%d-payload", idx))
			if _, err := conn.Write(msg); err != nil {
				errs[idx] = fmt.Errorf("write %d: %w", idx, err)
				return
			}
			buf := make([]byte, len(msg))
			if _, err := io.ReadFull(conn, buf); err != nil {
				errs[idx] = fmt.Errorf("read %d: %w", idx, err)
				return
			}
			if !bytes.Equal(buf, msg) {
				errs[idx] = fmt.Errorf("stream %d mismatch: got %q want %q", idx, buf, msg)
			}
		}(i)
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
}

// TestDialBurstSharesBrokeredSession opens more concurrent Dials than the tower allows
// broker requests in flight on one socket. They must all succeed, because dials to the
// same tunnel share a brokered session.
func TestDialBurstSharesBrokeredSession(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	consumer, tunnelID := setupSingleOwner(t, ctx, "")

	const n = 128
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			conn, err := consumer.Dial(ctx, tunnelID)
			if err != nil {
				errs[idx] = fmt.Errorf("dial %d: %w", idx, err)
				return
			}
			defer conn.Close()
			msg := []byte(fmt.Sprintf("burst-%d", idx))
			if _, err := conn.Write(msg); err != nil {
				errs[idx] = fmt.Errorf("write %d: %w", idx, err)
				return
			}
			buf := make([]byte, len(msg))
			if _, err := io.ReadFull(conn, buf); err != nil {
				errs[idx] = fmt.Errorf("read %d: %w", idx, err)
				return
			}
			if !bytes.Equal(buf, msg) {
				errs[idx] = fmt.Errorf("stream %d mismatch: got %q want %q", idx, buf, msg)
			}
		}(i)
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
}

// TestThroughput streams a 1 MiB payload through a tunnel and checks the echo is
// byte-exact.
func TestThroughput(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	consumer, tunnelID := setupSingleOwner(t, ctx, "")
	conn := dialTunnel(t, ctx, consumer, tunnelID)
	defer conn.Close()

	const size = 1 << 20 // 1 MiB
	payload := make([]byte, size)
	if _, err := rand.Read(payload); err != nil {
		t.Fatalf("rand: %v", err)
	}

	got := make([]byte, size)
	var readErr, writeErr error
	var wg sync.WaitGroup
	wg.Add(2)
	// Read concurrently so the echo server's writes never block on a full pipe.
	go func() {
		defer wg.Done()
		if _, err := io.ReadFull(conn, got); err != nil {
			readErr = fmt.Errorf("read: %w", err)
		}
	}()
	go func() {
		defer wg.Done()
		if _, err := conn.Write(payload); err != nil {
			writeErr = fmt.Errorf("write: %w", err)
		}
	}()
	wg.Wait()
	if readErr != nil {
		t.Fatal(readErr)
	}
	if writeErr != nil {
		t.Fatal(writeErr)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("payload mismatch over 1MB transfer")
	}
}
