package transport

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

// TestTransportsRoundTrip runs the SAME test against every registered transport.
//
// That it can be written once is the whole point of the abstraction: websocket
// needs a URL with a path, raw TCP needs only host:port, and neither difference is
// visible here. A caller binds, reads Endpoint(), and dials it back.
func TestTransportsRoundTrip(t *testing.T) {
	for _, name := range Available() {
		t.Run(name, func(t *testing.T) {
			tr, err := Get(name)
			if err != nil {
				t.Fatalf("get %s: %v", name, err)
			}

			ln, err := tr.Listen(ListenConfig{Bind: "127.0.0.1:0"})
			if err != nil {
				// WebRTC is registered but needs signaling, so it cannot round-trip in
				// isolation. Skipping keeps this table honest without special-casing.
				t.Skipf("%s cannot listen standalone: %v", name, err)
			}
			defer ln.Close()

			ep := ln.Endpoint()
			if ep.Transport != name {
				t.Errorf("endpoint transport = %q, want %q", ep.Transport, name)
			}
			if ep.Address == "" {
				t.Fatal("endpoint address is empty")
			}

			// Echo one stream back, to prove the session is really multiplexed and
			// bidirectional rather than just connectable.
			go func() {
				sess, err := ln.Accept()
				if err != nil {
					return
				}
				defer sess.Close()
				stream, err := sess.Accept()
				if err != nil {
					return
				}
				defer stream.Close()
				_, _ = io.Copy(stream, stream)
			}()

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			// Dial the address the listener advertised, verbatim.
			sess, err := tr.Dial(ctx, DialConfig{Address: ep.Address})
			if err != nil {
				t.Fatalf("dial %s: %v", ep.Address, err)
			}
			defer sess.Close()

			stream, err := sess.Open(ctx)
			if err != nil {
				t.Fatalf("open stream: %v", err)
			}
			defer stream.Close()

			msg := []byte("hello over " + name)
			if _, err := stream.Write(msg); err != nil {
				t.Fatalf("write: %v", err)
			}
			buf := make([]byte, len(msg))
			if _, err := io.ReadFull(stream, buf); err != nil {
				t.Fatalf("read: %v", err)
			}
			if string(buf) != string(msg) {
				t.Errorf("echo mismatch: got %q want %q", buf, msg)
			}
		})
	}
}

// Each transport's advertised address is its own business, and they genuinely do
// not share a shape. This pins that: websocket needs a URL with a path, raw TCP must
// have neither. It is why a path cannot live in any shared type.
func TestEndpointAddressShapeIsPerTransport(t *testing.T) {
	ws, err := Get(NameWebSocket)
	if err != nil {
		t.Fatalf("get websocket: %v", err)
	}
	wsLn, err := ws.Listen(ListenConfig{Bind: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("websocket listen: %v", err)
	}
	defer wsLn.Close()

	wsAddr := wsLn.Endpoint().Address
	if !strings.HasPrefix(wsAddr, "ws://") || !strings.HasSuffix(wsAddr, dataPath) {
		t.Errorf("websocket address %q should be a ws:// URL ending in %q", wsAddr, dataPath)
	}

	tcp, err := Get(NameTCP)
	if err != nil {
		t.Fatalf("get tcp: %v", err)
	}
	tcpLn, err := tcp.Listen(ListenConfig{Bind: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("tcp listen: %v", err)
	}
	defer tcpLn.Close()

	tcpAddr := tcpLn.Endpoint().Address
	if strings.Contains(tcpAddr, "://") || strings.Contains(tcpAddr, "/") {
		t.Errorf("tcp address %q must be a bare host:port: raw TCP has no scheme or path", tcpAddr)
	}
}

// A wildcard bind with no public IP must fail for every address-based transport,
// since none of them can discover the routable address.
func TestListenWildcardWithoutPublicIPFails(t *testing.T) {
	for _, name := range []string{NameWebSocket, NameTCP} {
		tr, err := Get(name)
		if err != nil {
			t.Fatalf("get %s: %v", name, err)
		}
		ln, err := tr.Listen(ListenConfig{Bind: "0.0.0.0:0"})
		if err == nil {
			ln.Close()
			t.Errorf("%s: expected a wildcard bind with no public IP to fail", name)
		}
	}
}

// Every transport is compiled in, so all three are registered regardless of build
// tags. Which ones an agent uses is a runtime decision, not a compile-time one.
func TestAllTransportsAreCompiledIn(t *testing.T) {
	for _, name := range []string{NameWebSocket, NameTCP, NameWebRTC} {
		if _, err := Get(name); err != nil {
			t.Errorf("transport %q should always be compiled in: %v", name, err)
		}
	}
}

// Available must be preference-ordered so an agent's report doubles as its ranking.
func TestAvailableIsPreferenceOrdered(t *testing.T) {
	got := Available()
	if len(got) == 0 {
		t.Fatal("no transports registered")
	}
	rank := map[string]int{}
	for i, name := range preference {
		rank[name] = i
	}
	last := -1
	for _, name := range got {
		r, ok := rank[name]
		if !ok {
			continue // unranked transports sort after, by name
		}
		if r < last {
			t.Errorf("Available() = %v is not in preference order %v", got, preference)
		}
		last = r
	}
	// websocket is the fallback, so it must always be present and never first when
	// a cheaper transport is linked in.
	if got[len(got)-1] != NameWebSocket && len(got) > 1 {
		t.Errorf("websocket should rank last as the fallback, got %v", got)
	}
}
