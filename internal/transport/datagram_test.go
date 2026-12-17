package transport

import (
	"bytes"
	"context"
	"net"
	"testing"
	"time"
)

// Over a stream alone, each Write is one Read: the empty datagram and the largest included,
// and one longer than the reader's buffer is cut rather than spilled into the next.
func TestDatagramsKeepTheirBoundariesOverAStream(t *testing.T) {
	near, far := net.Pipe()
	a, b := NewDatagramConn(near), NewDatagramConn(far)
	defer a.Close()
	defer b.Close()
	sent := [][]byte{[]byte("one"), {}, bytes.Repeat([]byte("x"), MaxDatagram), []byte("last")}
	go func() {
		for _, p := range sent {
			_, _ = a.Write(p)
		}
	}()
	buf := make([]byte, MaxDatagram)
	for i, want := range sent[:3] {
		n, err := b.Read(buf)
		if err != nil || !bytes.Equal(buf[:n], want) {
			t.Fatalf("datagram %d: got %d bytes (%v), want %d", i, n, err, len(want))
		}
	}
	if n, err := b.Read(buf[:2]); err != nil || string(buf[:n]) != "la" {
		t.Fatalf("short read: %q, %v", buf[:n], err)
	}
	if _, err := a.Write(make([]byte, MaxDatagram+1)); err == nil {
		t.Fatal("a datagram over the limit was accepted")
	}
	_ = b.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
	if _, err := b.Read(buf); err == nil {
		t.Fatal("a read deadline did not end the read")
	}
	_ = b.SetReadDeadline(time.Time{})
	_ = a.Close()
	if _, err := b.Read(buf); err == nil {
		t.Fatal("the far end closing did not end the read")
	}
}

// Between peers the datagrams leave the stream for the lossy channel, and two flows on one
// connection do not mix.
func TestDatagramsUseTheLossyChannelBetweenPeers(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	sa, sb := newSignalerPair("a", "b")
	tr := &webrtcTransport{}
	ln, err := tr.Listen(ListenConfig{Signaler: sb})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	dialed, err := tr.Dial(ctx, DialConfig{Address: "b", Signaler: sa})
	if err != nil {
		t.Fatal(err)
	}
	defer dialed.Close()
	accepted, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer accepted.Close()

	flow := func() (near, far *DatagramConn) {
		stream, err := dialed.Open(ctx)
		if err != nil {
			t.Fatal(err)
		}
		near = NewDatagramConn(stream)
		id := near.OpenFlow(dialed)
		if id == 0 {
			t.Fatal("a WebRTC session gave no flow")
		}
		other, err := accepted.Accept()
		if err != nil {
			t.Fatal(err)
		}
		far = NewDatagramConn(other)
		far.JoinFlow(accepted, id)
		return near, far
	}
	a1, b1 := flow()
	a2, b2 := flow()
	defer a1.Close()
	defer a2.Close()

	for _, s := range []Session{dialed, accepted} {
		mux := s.(*webrtcSession).datagrams
		deadline := time.Now().Add(10 * time.Second)
		for {
			mux.mu.RLock()
			open, dc := mux.rw != nil, mux.dc
			mux.mu.RUnlock()
			if open {
				if dc.Ordered() || dc.MaxRetransmits() == nil || *dc.MaxRetransmits() != 0 {
					t.Fatal("the datagram channel is ordered or resends")
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("the datagram channel did not open")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	// With the streams' write side expired only the channel can carry these.
	for _, c := range []*DatagramConn{a1, b1, a2, b2} {
		_ = c.SetWriteDeadline(time.Now().Add(-time.Second))
	}
	big := bytes.Repeat([]byte("y"), 60000)
	buf := make([]byte, MaxDatagram)
	for _, hop := range []struct {
		from, to *DatagramConn
		payload  []byte
	}{{a1, b1, []byte("first")}, {a2, b2, []byte("second")}, {b1, a1, []byte("back")}, {b2, a2, big}} {
		if _, err := hop.from.Write(hop.payload); err != nil {
			t.Fatal(err)
		}
		_ = hop.to.SetReadDeadline(time.Now().Add(5 * time.Second))
		n, err := hop.to.Read(buf)
		if err != nil || !bytes.Equal(buf[:n], hop.payload) {
			t.Fatalf("got %d bytes (%v), want %d", n, err, len(hop.payload))
		}
	}

	// A second channel is not taken, and the first goes on.
	extra, err := dialed.(*webrtcSession).datagrams.pc.CreateDataChannel(datagramChannel, nil)
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{})
	extra.OnOpen(func() {
		rw, err := extra.Detach()
		if err != nil {
			return
		}
		if _, err := rw.Read(make([]byte, 16)); err != nil {
			close(closed)
		}
	})
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("a second datagram channel was kept")
	}
	if _, err := a2.Write([]byte("still")); err != nil {
		t.Fatal(err)
	}
	_ = b2.SetReadDeadline(time.Now().Add(5 * time.Second))
	if n, err := b2.Read(buf); err != nil || string(buf[:n]) != "still" {
		t.Fatalf("after a second channel: %q, %v", buf[:n], err)
	}

	_ = a1.Close()
	mux := dialed.(*webrtcSession).datagrams
	mux.mu.RLock()
	left := len(mux.flows)
	mux.mu.RUnlock()
	if left != 1 {
		t.Fatalf("%d flows are held after one of two closed", left)
	}
}

// A frame cut short would shift everything after it, so the flow ends instead.
func TestDatagramFlowEndsWhenAFrameIsCutShort(t *testing.T) {
	near, far := net.Pipe()
	a := NewDatagramConn(near)
	defer far.Close()
	go func() { _, _ = far.Read(make([]byte, 5)) }()
	_ = a.SetWriteDeadline(time.Now().Add(50 * time.Millisecond))
	if _, err := a.Write([]byte("cut short")); err == nil {
		t.Fatal("a write that could not finish succeeded")
	}
	_ = a.SetWriteDeadline(time.Time{})
	if _, err := a.Write([]byte("next")); err == nil {
		t.Fatal("the flow went on after a frame cut short")
	}
	if _, err := a.Read(make([]byte, 10)); err == nil {
		t.Fatal("the flow can still be read")
	}
}
