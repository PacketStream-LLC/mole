package towerclient

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/transport"
)

// Signaler carries a transport's connection-setup messages over the agent's tower RPC
// socket. It implements transport.Signaler.
type Signaler struct {
	id string

	mu sync.Mutex
	// rpc is attached after construction: a WebRTC listener must exist before the RPC
	// hello, which advertises its endpoint.
	rpc *RPC
	// subs routes inbound messages by sender and session id. The zero key is the listener's
	// subscription, which receives anything not matching an in-flight handshake.
	subs map[signalKey]chan transport.SignalMessage
}

type signalKey struct{ peer, session string }

// NewSignaler returns a Signaler for an agent id. Attach must be called with the RPC
// socket before any message can be sent.
func NewSignaler(agentID string) *Signaler {
	return &Signaler{
		id:   agentID,
		subs: make(map[signalKey]chan transport.SignalMessage),
	}
}

// Attach installs the RPC socket that carries signaling, and registers this signaler
// to receive inbound messages from it.
func (s *Signaler) Attach(rpc *RPC) {
	s.mu.Lock()
	s.rpc = rpc
	s.mu.Unlock()
	rpc.SetSignaler(s)
}

func (s *Signaler) AgentID() string { return s.id }

// Send delivers a transport's setup message to a peer via the tower.
func (s *Signaler) Send(ctx context.Context, to, sessionID string, data []byte) error {
	s.mu.Lock()
	rpc := s.rpc
	s.mu.Unlock()
	if rpc == nil {
		return fmt.Errorf("towerclient: signaling is not connected yet")
	}

	payload, err := json.Marshal(protocol.SignalPayload{
		Transport: transport.NameWebRTC,
		To:        to,
		SessionID: sessionID,
		Data:      data,
	})
	if err != nil {
		return err
	}
	return rpc.Send(protocol.Envelope{Type: protocol.MsgSignal, Payload: payload})
}

// Recv subscribes to inbound messages from a peer for a session, returning a release
// function. The channel is buffered because a peer can send several ICE candidates
// while the handshake goroutine is busy applying an SDP.
func (s *Signaler) Recv(peer, sessionID string) (<-chan transport.SignalMessage, func(), error) {
	key := signalKey{peer: peer, session: sessionID}
	ch := make(chan transport.SignalMessage, 64)

	s.mu.Lock()
	if _, taken := s.subs[key]; taken {
		s.mu.Unlock()
		return nil, nil, transport.ErrSignalSubscribed
	}
	s.subs[key] = ch
	s.mu.Unlock()

	return ch, func() {
		s.mu.Lock()
		if cur, ok := s.subs[key]; ok && cur == ch {
			delete(s.subs, key)
		}
		s.mu.Unlock()
		// Not closed: unsubscribing races with an in-flight Dispatch, and readers select on
		// their own lifetime.
	}, nil
}

// Dispatch routes an inbound signal envelope to the waiting subscription. It runs on
// the RPC read loop and must not block, so a full subscriber buffer drops the message.
// ICE tolerates a lost candidate.
func (s *Signaler) Dispatch(env protocol.Envelope) {
	var sig protocol.SignalPayload
	if err := json.Unmarshal(env.Payload, &sig); err != nil {
		return
	}
	if sig.From == "" || sig.SessionID == "" {
		return
	}
	msg := transport.SignalMessage{From: sig.From, FromRole: string(sig.FromRole), Session: sig.SessionID, Data: sig.Data}

	s.mu.Lock()
	ch, ok := s.subs[signalKey{peer: sig.From, session: sig.SessionID}]
	if !ok {
		// No handshake is waiting on this session, so it is a new inbound connection for the
		// listener's subscription.
		ch, ok = s.subs[signalKey{}]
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

var _ transport.Signaler = (*Signaler)(nil)
