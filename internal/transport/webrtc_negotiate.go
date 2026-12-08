package transport

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/pion/datachannel"
	"github.com/pion/webrtc/v4"
)

// negotiation is one side's view of an ICE handshake.
type negotiation struct {
	pc          *webrtc.PeerConnection
	signaler    Signaler
	peer        string
	sessionID   string
	remoteOffer string
	// channel receives the data channel: the caller creates one up front, the
	// callee gets one when OnDataChannel fires.
	channel chan *webrtc.DataChannel
}

func (n negotiation) offering() bool { return n.remoteOffer == "" }

// negotiate runs the SDP and ICE exchange and returns a Session over the
// resulting data channel. Signaling runs in its own goroutine: the caller holds
// its data channel before ICE connects, so a single select would stop reading
// signals and never see the answer it needs.
func negotiate(ctx context.Context, n negotiation) (Session, error) {
	msgs, release, err := n.signaler.Recv(n.peer, n.sessionID)
	if err != nil {
		return nil, err
	}
	defer release()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Hold candidates found before the peer has our SDP. pion emits them as soon
	// as the local description is set, and the peer cannot accept any until then.
	var (
		mu       sync.Mutex
		pending  []webrtc.ICECandidateInit
		remoteOK bool
	)

	sendCandidate := func(c webrtc.ICECandidateInit) {
		_ = sendSignal(ctx, n, webrtcSignal{
			Kind:      signalCandidate,
			Session:   n.sessionID,
			Candidate: &c,
		})
	}

	n.pc.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c == nil {
			return
		}
		init := c.ToJSON()
		mu.Lock()
		if !remoteOK {
			pending = append(pending, init)
			mu.Unlock()
			return
		}
		mu.Unlock()
		sendCandidate(init)
	})

	flushPending := func() {
		mu.Lock()
		queued := pending
		pending = nil
		remoteOK = true
		mu.Unlock()
		for _, c := range queued {
			sendCandidate(c)
		}
	}

	// Report a failed connection without waiting out the deadline.
	failed := make(chan struct{})
	var failOnce sync.Once
	n.pc.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
		switch s {
		case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
			failOnce.Do(func() { close(failed) })
		}
	})

	local, err := n.describeLocal()
	if err != nil {
		return nil, err
	}
	localKind := signalAnswer
	if n.offering() {
		localKind = signalOffer
	}
	if err := sendSignal(ctx, n, webrtcSignal{
		Kind:    localKind,
		Session: n.sessionID,
		SDP:     local,
	}); err != nil {
		return nil, err
	}
	if !n.offering() {
		flushPending()
	}

	sigErr := make(chan error, 1)
	fail := func(err error) {
		select {
		case sigErr <- err:
		default:
		}
	}
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-msgs:
				if !ok {
					fail(fmt.Errorf("transport: signaling channel closed during handshake"))
					return
				}
				if msg.From != n.peer {
					continue
				}
				var sig webrtcSignal
				if err := json.Unmarshal(msg.Data, &sig); err != nil || sig.Session != n.sessionID {
					continue
				}
				switch sig.Kind {
				case signalAnswer:
					mu.Lock()
					already := remoteOK
					mu.Unlock()
					if already || !n.offering() {
						continue
					}
					if err := n.pc.SetRemoteDescription(webrtc.SessionDescription{
						Type: webrtc.SDPTypeAnswer,
						SDP:  sig.SDP,
					}); err != nil {
						fail(fmt.Errorf("transport: apply remote description: %w", err))
						return
					}
					flushPending()
				case signalCandidate:
					if sig.Candidate == nil {
						continue
					}
					// A rejected candidate is not fatal: ICE needs only one viable pair.
					_ = n.pc.AddICECandidate(*sig.Candidate)
				}
			}
		}
	}()

	var dc *webrtc.DataChannel
	select {
	case dc = <-n.channel:
	case err := <-sigErr:
		return nil, err
	case <-failed:
		return nil, fmt.Errorf("transport: webrtc connection to %s failed", n.peer)
	case <-ctx.Done():
		return nil, fmt.Errorf("transport: webrtc handshake with %s timed out: %w", n.peer, ctx.Err())
	}

	conn, err := openDataChannel(ctx, n.pc, dc, failed, sigErr, n.peer)
	if err != nil {
		return nil, err
	}

	// The offerer is the yamux client and the answerer the server.
	if n.offering() {
		return ClientSession(conn)
	}
	return ServerSession(conn)
}

func (n negotiation) describeLocal() (string, error) {
	if n.offering() {
		offer, err := n.pc.CreateOffer(nil)
		if err != nil {
			return "", err
		}
		if err := n.pc.SetLocalDescription(offer); err != nil {
			return "", err
		}
		return offer.SDP, nil
	}
	if err := n.pc.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeOffer,
		SDP:  n.remoteOffer,
	}); err != nil {
		return "", err
	}
	answer, err := n.pc.CreateAnswer(nil)
	if err != nil {
		return "", err
	}
	if err := n.pc.SetLocalDescription(answer); err != nil {
		return "", err
	}
	return answer.SDP, nil
}

func sendSignal(ctx context.Context, n negotiation, sig webrtcSignal) error {
	data, err := json.Marshal(sig)
	if err != nil {
		return err
	}
	return n.signaler.Send(ctx, n.peer, n.sessionID, data)
}

// openDataChannel waits for the channel to open and returns it as a net.Conn.
// pion requires the detach to happen inside OnOpen.
func openDataChannel(
	ctx context.Context,
	pc *webrtc.PeerConnection,
	dc *webrtc.DataChannel,
	failed <-chan struct{},
	sigErr <-chan error,
	peer string,
) (*dataChannelConn, error) {
	type result struct {
		rw  datachannel.ReadWriteCloserDeadliner
		err error
	}
	done := make(chan result, 1)
	var once sync.Once

	dc.OnOpen(func() {
		once.Do(func() {
			rw, err := dc.DetachWithDeadline()
			done <- result{rw: rw, err: err}
		})
	})

	select {
	case res := <-done:
		if res.err != nil {
			return nil, fmt.Errorf("transport: detach data channel: %w", res.err)
		}
		return newDataChannelConn(res.rw, dc, pc), nil
	case err := <-sigErr:
		return nil, err
	case <-failed:
		return nil, fmt.Errorf("transport: webrtc connection to %s failed", peer)
	case <-ctx.Done():
		return nil, fmt.Errorf("transport: data channel to %s did not open: %w", peer, ctx.Err())
	}
}
