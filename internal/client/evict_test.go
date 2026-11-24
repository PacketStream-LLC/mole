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

// An eviction moves the client off a draining server without cutting the session: the
// attach loop re-attaches elsewhere first, and the old session keeps carrying the
// streams already in it until the server closes it.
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

	// A repeated eviction (the tower re-sends on a racing attach) must not panic on an
	// already-closed channel.
	client.evictServer("server-1", "")
}
