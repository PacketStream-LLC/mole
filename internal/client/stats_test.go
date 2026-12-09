package client

import (
	"io"
	"net"
	"testing"
)

// What crosses a stream is counted by direction, on the path it took.
func TestPipeCountsEachDirection(t *testing.T) {
	consumer, stream := net.Pipe()
	local, target := net.Pipe()
	var st pathCounters
	done := make(chan struct{})
	go func() { pipe(stream, local, &st, nil); close(done) }()

	go func() { _, _ = consumer.Write([]byte("hello")) }()
	if _, err := io.ReadFull(target, make([]byte, 5)); err != nil {
		t.Fatal(err)
	}
	go func() { _, _ = target.Write([]byte("abc")) }()
	if _, err := io.ReadFull(consumer, make([]byte, 3)); err != nil {
		t.Fatal(err)
	}
	consumer.Close()
	target.Close()
	<-done
	if up, down := st.up.Load(), st.down.Load(); up != 5 || down != 3 {
		t.Fatalf("up=%d down=%d, want 5 and 3", up, down)
	}
}
