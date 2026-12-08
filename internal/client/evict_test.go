package client

import (
	"context"
	"net"
	"testing"

	"github.com/PacketStream-LLC/mole/pkg/config"
)

type evictionSession struct {
	closed bool
}

func (session *evictionSession) Open(context.Context) (net.Conn, error) { return nil, nil }
func (session *evictionSession) Accept() (net.Conn, error)              { return nil, nil }
func (session *evictionSession) Close() error {
	session.closed = true
	return nil
}

// An eviction moves the client off a draining server without closing the session.
func TestEvictServerSignalsDetachWithoutClosing(t *testing.T) {
	client := New(config.ClientConfig{})
	current := &evictionSession{}
	detach := make(chan struct{})
	client.setAttachedSession("server-1", current, detach)

	client.evictServer("server-2", "")
	select {
	case <-detach:
		t.Fatal("eviction for another server detached the current attachment")
	default:
	}

	client.evictServer("server-1", "")
	select {
	case <-detach:
	default:
		t.Fatal("current server eviction did not signal the attach loop to move")
	}
	if current.closed {
		t.Fatal("eviction closed the session, cutting the streams still flowing through it")
	}

	// The tower re-sends an eviction on a racing attach, which must not panic on an
	// already-closed channel.
	client.evictServer("server-1", "")
}
