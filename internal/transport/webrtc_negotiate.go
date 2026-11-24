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
	pc       *webrtc.PeerConnection
	signaler Signaler
	// peer is the agent id on the other end.
	peer string
	// sessionID scopes the candidate exchange for this handshake.
	sessionID   string
	remoteOffer string
	// channel receives the data channel: the caller creates one up front, the callee
	// gets one when OnDataChannel fires.
	channel chan *webrtc.DataChannel
}

func (n negotiation) offering() bool { return n.remoteOffer == "" }

// negotiate runs the SDP and ICE exchange and returns a Session over the resulting
// data channel.
//
// Signaling runs in its own goroutine for the whole handshake, deliberately. Waiting
// for the data channel and processing signaling cannot be interleaved in one select:
// the caller already holds its data channel before ICE connects, so a select would
// take that branch immediately and then block waiting for an open that can never
// happen, because the answer it needs is still sitting unread in the signaling queue.
//
// Both sides share this code because the halves are near-identical, which avoids the
// classic bug where caller and callee drift apart.
func negotiate(ctx context.Context, n negotiation) (Session, error) {
	msgs, release, err := n.signaler.Recv(n.peer, n.sessionID)
	if err != nil {
		return nil, err
	}
	defer release()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Buffer candidates discovered before the remote description is applied: pion
	// emits them as soon as the local description is set, but a peer cannot accept any
	// until it has our SDP. Dropping them would silently reduce connectivity to
	// whatever candidates happened to arrive at a convenient moment.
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

	// Surface a failed connection instead of waiting out the deadline.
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
					// A rejected candidate is not fatal: ICE only needs one viable pair,
					// so failing the handshake over one bad candidate would be worse.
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

	// The ICE caller drives the yamux client side and the answerer serves. One must be
	// each, and the offer/answer roles are the only asymmetry available to decide it.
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
//
// Detaching happens inside OnOpen because pion requires it there when
// DetachDataChannels is enabled; detaching later logs a warning and risks losing
// messages delivered in between.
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
