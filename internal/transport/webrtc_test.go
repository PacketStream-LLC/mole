package transport

import (
	"context"
	"io"
	"sync"
	"testing"
	"time"
)

// memSignaler is an in-memory Signaler pairing two agents.
//
// It exists so the WebRTC handshake is testable without a tower. That it can be
// substituted at all is the point of the Signaler seam: the transport does not know
// or care that signaling normally travels over the agent's RPC websocket.
type memSignaler struct {
	id   string
	role string
	peer *memSignaler
	// sent, when set, sees every message this side sends.
	sent func(data []byte)

	mu   sync.Mutex
	subs map[[2]string]chan SignalMessage
}

func newSignalerPair(a, b string) (*memSignaler, *memSignaler) {
	sa := &memSignaler{id: a, subs: map[[2]string]chan SignalMessage{}}
	sb := &memSignaler{id: b, subs: map[[2]string]chan SignalMessage{}}
	sa.peer, sb.peer = sb, sa
	return sa, sb
}

func (s *memSignaler) AgentID() string { return s.id }

func (s *memSignaler) Send(_ context.Context, to, sessionID string, data []byte) error {
	if s.sent != nil {
		s.sent(data)
	}
	s.peer.deliver(SignalMessage{From: s.id, FromRole: s.role, Session: sessionID, Data: data})
	return nil
}

func (s *memSignaler) deliver(msg SignalMessage) {
	if msg.From == "" || msg.Session == "" {
		return
	}
	s.mu.Lock()
	ch, ok := s.subs[[2]string{msg.From, msg.Session}]
	if !ok {
		ch, ok = s.subs[[2]string{}]
	}
	s.mu.Unlock()
	if !ok {
		return
	}
	select {
	case ch <- msg:
	default:
	}
}

func (s *memSignaler) Recv(peer, sessionID string) (<-chan SignalMessage, func(), error) {
	key := [2]string{peer, sessionID}
	ch := make(chan SignalMessage, 32)
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, taken := s.subs[key]; taken {
		return nil, nil, ErrSignalSubscribed
	}
	s.subs[key] = ch
	return ch, func() {
		s.mu.Lock()
		if cur, ok := s.subs[key]; ok && cur == ch {
			delete(s.subs, key)
		}
		s.mu.Unlock()
	}, nil
}

func (s *memSignaler) inject(msg SignalMessage) { s.deliver(msg) }

// TestWebRTCRoundTrip runs a real ICE handshake between two peers and carries bytes
// over the resulting data channel.
//
// Both peers are local, so ICE connects on host candidates without needing STUN. That
// still exercises the parts most likely to be wrong: SDP exchange, candidate
// buffering before the remote description arrives, data channel detachment, and yamux
// over the resulting net.Conn.
func TestWebRTCRoundTrip(t *testing.T) {
	sigListen, sigDial := newSignalerPair("agent-listen", "agent-dial")

	tr := &webrtcTransport{}
	ln, err := tr.Listen(ListenConfig{Signaler: sigListen})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	// The advertised address is the agent's id, not a host:port: a peer reaches it by
	// signaling. Nothing above the transport could interpret this, which is why
	// Endpoint.Address is opaque.
	ep := ln.Endpoint()
	if ep.Transport != NameWebRTC {
		t.Errorf("endpoint transport = %q, want %q", ep.Transport, NameWebRTC)
	}
	if ep.Address != "agent-listen" {
		t.Errorf("endpoint address = %q, want the agent id", ep.Address)
	}

	// Echo one stream back.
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

	sess, err := tr.Dial(ctx, DialConfig{
		Address:  ep.Address,
		Signaler: sigDial,
	})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer sess.Close()

	stream, err := sess.Open(ctx)
	if err != nil {
		t.Fatalf("open stream: %v", err)
	}
	defer stream.Close()

	msg := []byte("hello over webrtc, no address in sight")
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
}

// Without a Signaler this transport cannot be reached at all, so it declines to
// listen. Open() treats that as unavailable and degrades to the others rather than
// advertising an endpoint nothing can dial.
func TestWebRTCRequiresSignaler(t *testing.T) {
	tr := &webrtcTransport{}
	if ln, err := tr.Listen(ListenConfig{}); err == nil {
		ln.Close()
		t.Error("expected listen without a signaler to fail")
	}
	if _, err := tr.Dial(context.Background(), DialConfig{Address: "peer"}); err == nil {
		t.Error("expected dial without a signaler to fail")
	}
}

func TestWebRTCRequiresPeer(t *testing.T) {
	sig, _ := newSignalerPair("a", "b")
	tr := &webrtcTransport{}
	if _, err := tr.Dial(context.Background(), DialConfig{Signaler: sig}); err == nil {
		t.Error("expected dial without a peer to fail")
	}
}

func TestWebRTCSessionIDsAreUnique(t *testing.T) {
	a, err := newSessionID()
	if err != nil {
		t.Fatal(err)
	}
	b, err := newSessionID()
	if err != nil {
		t.Fatal(err)
	}
	if a == "" || a == b {
		t.Fatalf("session ids must be random and non-empty: %q %q", a, b)
	}
}

func TestWebRTCListenerSurvivesSessionlessOffer(t *testing.T) {
	sigListen, sigDial := newSignalerPair("agent-listen", "agent-dial")
	tr := &webrtcTransport{}
	ln, err := tr.Listen(ListenConfig{Signaler: sigListen})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	for i := 0; i < 3; i++ {
		sigListen.inject(SignalMessage{From: "agent-dial", Session: "", Data: []byte(`{"kind":"offer","session":""}`)})
	}
	time.Sleep(50 * time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	go func() {
		if sess, err := ln.Accept(); err == nil {
			_ = sess.Close()
		}
	}()
	sess, err := tr.Dial(ctx, DialConfig{Address: ln.Endpoint().Address, Signaler: sigDial})
	if err != nil {
		t.Fatalf("dial after a session-less offer: %v", err)
	}
	_ = sess.Close()
}

func TestSignalerRefusesDuplicateSubscription(t *testing.T) {
	sig, _ := newSignalerPair("a", "b")
	_, release, err := sig.Recv("b", "s")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, _, err := sig.Recv("b", "s"); err != ErrSignalSubscribed {
		t.Fatalf("duplicate Recv err = %v, want ErrSignalSubscribed", err)
	}
}

func TestICEServerParsing(t *testing.T) {
	cases := []struct {
		raw        string
		url        string
		user, pass string
	}{
		{"stun:stun.example.com:3478", "stun:stun.example.com:3478", "", ""},
		{"turn:alice:s3cret@turn.example.com:3478", "turn:turn.example.com:3478", "alice", "s3cret"},
		{"turns:bob:p%40ss@turn.example.com:5349?transport=tcp", "turns:turn.example.com:5349?transport=tcp", "bob", "p@ss"},
		{"turn:turn.example.com:3478", "turn:turn.example.com:3478", "", ""},
	}
	for _, c := range cases {
		got := iceServer(c.raw)
		var wantCredential any
		if c.pass != "" {
			wantCredential = c.pass
		}
		if len(got.URLs) != 1 || got.URLs[0] != c.url || got.Username != c.user || got.Credential != wantCredential {
			t.Errorf("iceServer(%q) = %+v", c.raw, got)
		}
	}

	cfg := iceConfig([]string{"stun:a.example:3478", "turn:u:p@b.example:3478"})
	if len(cfg.ICEServers) != 2 {
		t.Fatalf("want one ICEServer per URL, got %d", len(cfg.ICEServers))
	}
	if _, err := (&webrtcTransport{}).peerAPI(iceBind{}).NewPeerConnection(cfg); err != nil {
		t.Fatalf("pion rejected a TURN config with credentials: %v", err)
	}
}
