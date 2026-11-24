package transport

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParseICEBind(t *testing.T) {
	b, err := parseICEBind([]string{"127.0.0.1", " 127.0.0.1 "})
	if err != nil {
		t.Fatal(err)
	}
	if len(b.ips) != 1 || b.key != "127.0.0.1" {
		t.Fatalf("a repeated address was not collapsed: %+v", b)
	}
	if b, err := parseICEBind(nil); err != nil || b.key != "" {
		t.Fatalf("an empty list should gather everywhere, got %+v, %v", b, err)
	}
	for _, bad := range []string{"eth0", "127.0.0.1:7200", "0.0.0.0", "::", "192.0.2.1"} {
		if _, err := parseICEBind([]string{bad}); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

// candidateRecorder collects the ICE candidates one side sends.
type candidateRecorder struct {
	mu         sync.Mutex
	candidates []string
}

func (r *candidateRecorder) record(data []byte) {
	var sig webrtcSignal
	if json.Unmarshal(data, &sig) != nil || sig.Kind != signalCandidate || sig.Candidate == nil {
		return
	}
	r.mu.Lock()
	r.candidates = append(r.candidates, sig.Candidate.Candidate)
	r.mu.Unlock()
}

func (r *candidateRecorder) all() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.candidates...)
}

// A listener meets a peer with the bind set for that peer's role: here a server
// peer gets loopback only, while clients would get every address. Both ends connect
// over the bound address and offer no candidate on any other.
func TestWebRTCBindsByPeerRole(t *testing.T) {
	sigListen, sigDial := newSignalerPair("agent-listen", "agent-dial")
	sigDial.role = "server"
	var listened, dialed candidateRecorder
	sigListen.sent, sigDial.sent = listened.record, dialed.record

	tr := &webrtcTransport{}
	ln, err := tr.Listen(ListenConfig{
		Signaler:      sigListen,
		ICEBindByRole: map[string][]string{"server": {"127.0.0.1"}},
	})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	accepted := make(chan error, 1)
	go func() {
		sess, err := ln.Accept()
		if err != nil {
			accepted <- err
			return
		}
		defer sess.Close()
		stream, err := sess.Accept()
		if err != nil {
			accepted <- err
			return
		}
		defer stream.Close()
		_, err = io.Copy(stream, stream)
		accepted <- err
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	sess, err := tr.Dial(ctx, DialConfig{Address: ln.Endpoint().Address, Signaler: sigDial, ICEBind: []string{"127.0.0.1"}})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer sess.Close()
	stream, err := sess.Open(ctx)
	if err != nil {
		t.Fatalf("open stream: %v", err)
	}
	defer stream.Close()
	msg := []byte("bound to loopback")
	if _, err := stream.Write(msg); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len(msg))
	if _, err := io.ReadFull(stream, buf); err != nil {
		t.Fatal(err)
	}

	for side, rec := range map[string]*candidateRecorder{"listener": &listened, "dialer": &dialed} {
		got := rec.all()
		if len(got) == 0 {
			t.Fatalf("%s sent no candidates", side)
		}
		for _, c := range got {
			if !strings.Contains(c, " 127.0.0.1 ") {
				t.Errorf("%s offered a candidate off the bound address: %s", side, c)
			}
		}
	}
}

func TestWebRTCRefusesAForeignBind(t *testing.T) {
	sig, _ := newSignalerPair("a", "b")
	tr := &webrtcTransport{}
	if ln, err := tr.Listen(ListenConfig{Signaler: sig, ICEBindByRole: map[string][]string{"server": {"192.0.2.1"}}}); err == nil {
		ln.Close()
		t.Fatal("a listener bound to an address this host lacks was opened")
	}
	if _, err := tr.Dial(context.Background(), DialConfig{Address: "b", Signaler: sig, ICEBind: []string{"192.0.2.1"}}); err == nil {
		t.Fatal("a dial bound to an address this host lacks was attempted")
	}
}

// A listener that serves only servers ignores a client's offer, and still answers a
// server's.
func TestWebRTCAcceptsOnlyItsRoles(t *testing.T) {
	sigListen, sigDial := newSignalerPair("agent-listen", "agent-dial")
	tr := &webrtcTransport{}
	ln, err := tr.Listen(ListenConfig{Signaler: sigListen, AcceptRoles: []string{"server"}})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			sess, err := ln.Accept()
			if err != nil {
				return
			}
			_ = sess.Close()
		}
	}()

	sigDial.role = "client"
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if sess, err := tr.Dial(ctx, DialConfig{Address: ln.Endpoint().Address, Signaler: sigDial}); err == nil {
		_ = sess.Close()
		t.Fatal("a client reached a listener that serves only servers")
	}

	sigDial.role = "server"
	ctx, cancel = context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	sess, err := tr.Dial(ctx, DialConfig{Address: ln.Endpoint().Address, Signaler: sigDial})
	if err != nil {
		t.Fatalf("a server was refused: %v", err)
	}
	_ = sess.Close()
}
