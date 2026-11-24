package towerclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/PacketStream-LLC/mole/internal/id"
	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/gorilla/websocket"
)

const helloTimeout = 10 * time.Second

// RPC is the agent-side RPC websocket client.
type RPC struct {
	ws      *websocket.Conn
	writeMu sync.Mutex

	mu       sync.Mutex
	waiters  map[string]chan protocol.Envelope
	handlers Handlers
	// sig routes inbound signaling. It is set after construction because a Signaler
	// needs the RPC handle, so the read loop reads it under the mutex rather than
	// racing the assignment.
	sig *Signaler

	closeOnce sync.Once
	closed    chan struct{}
}

// SetSignaler installs the signaler that receives inbound setup messages.
func (r *RPC) SetSignaler(s *Signaler) {
	r.mu.Lock()
	r.sig = s
	r.mu.Unlock()
}

func (r *RPC) signaler() *Signaler {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sig
}

// rpcURL converts a tower base URL (http/https) and path into a ws/wss URL.
func rpcURL(baseURL, path string) string {
	u := strings.TrimRight(baseURL, "/")
	u = strings.Replace(u, "http://", "ws://", 1)
	u = strings.Replace(u, "https://", "wss://", 1)
	return u + path
}

// HelloInfo is what an agent registers with the tower on connect: where it can be
// reached, what it can dial, and whether it answers peer-to-peer offers. A client has
// no endpoints but still reports the rest.
type HelloInfo struct {
	Endpoints  []protocol.Endpoint
	Transports []string
	// PeerToPeer reports that this agent answers peer-to-peer (WebRTC) offers, so the
	// tower may broker a "direct" session to it.
	PeerToPeer bool
}

// DialRPC opens the RPC websocket for an agent of the given role/id and completes the
// hello handshake, registering the agent's tunnel connection with the tower.
//
// The tower authorizes the socket once, at the handshake: there is no way to
// re-authorize an established connection, so authorize is applied to the upgrade
// request and its result governs the socket's whole lifetime.
func DialRPC(ctx context.Context, baseURL string, role protocol.Role, id string, authorize auth.AuthorizeHook, hello HelloInfo, handlers Handlers) (*RPC, error) {
	path := "/v1/" + string(role) + "s/" + id + "/rpc"
	target := rpcURL(baseURL, path)

	// Build a throwaway HTTP request so the hook can attach credentials the same
	// way it does for REST, then carry the results onto the websocket handshake.
	// Any query parameters the hook adds are preserved.
	probe, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	if authorize != nil {
		if err := authorize(ctx, probe); err != nil {
			return nil, fmt.Errorf("authorize rpc handshake: %w", err)
		}
	}

	ws, _, err := websocket.DefaultDialer.DialContext(ctx, probe.URL.String(), probe.Header)
	if err != nil {
		return nil, err
	}
	r := &RPC{
		ws:       ws,
		waiters:  make(map[string]chan protocol.Envelope),
		handlers: handlers,
		closed:   make(chan struct{}),
	}
	go r.readLoop()

	helloCtx, cancel := context.WithTimeout(ctx, helloTimeout)
	defer cancel()
	ack, err := Call[protocol.HelloAckPayload](helloCtx, r, protocol.MsgHello, protocol.HelloPayload{
		Role:            role,
		ID:              id,
		ProtocolVersion: protocol.ProtocolVersion,
		Endpoints:       hello.Endpoints,
		Transports:      hello.Transports,
		PeerToPeer:      hello.PeerToPeer,
	})
	if err != nil {
		_ = r.Close()
		var rejected *RejectedError
		if errors.As(err, &rejected) {
			return nil, fmt.Errorf("%w: %s", ErrUnsupportedProtocol, rejected.Message)
		}
		return nil, fmt.Errorf("rpc hello: %w", err)
	}
	if ack.ProtocolVersion < protocol.MinProtocolVersion {
		_ = r.Close()
		return nil, fmt.Errorf("%w: tower speaks version %d, this agent needs at least %d",
			ErrUnsupportedProtocol, ack.ProtocolVersion, protocol.MinProtocolVersion)
	}
	return r, nil
}

func (r *RPC) send(env protocol.Envelope) error {
	data, err := json.Marshal(env)
	if err != nil {
		return err
	}
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	return r.ws.WriteMessage(websocket.TextMessage, data)
}

func (r *RPC) readLoop() {
	defer r.close(nil)
	for {
		_, data, err := r.ws.ReadMessage()
		if err != nil {
			return
		}
		var env protocol.Envelope
		if err := json.Unmarshal(data, &env); err != nil {
			continue
		}
		// Signals are routed to the signaler, not to waiters or handlers: a handshake
		// exchanges several messages with no request/response correlation, so it owns
		// its own subscription model.
		if env.Type == protocol.MsgSignal {
			if sig := r.signaler(); sig != nil {
				sig.Dispatch(env)
			}
			continue
		}

		r.mu.Lock()
		ch, ok := r.waiters[env.ID]
		if ok {
			delete(r.waiters, env.ID)
		}
		r.mu.Unlock()
		if ok {
			ch <- env
			continue
		}
		handle, ok := r.handlers[env.Type]
		if !ok {
			continue
		}
		handle(env.Payload)
		// An offer is acknowledged HERE, after its handler has returned and therefore
		// after the credential is recorded. The tower holds the other party until this
		// arrives, which is what stops a consumer dialing a ticket the peer has not
		// stored yet. Doing it in this layer means no handler can forget it.
		if acknowledgedOffers[env.Type] {
			_ = r.send(protocol.Envelope{Type: protocol.MsgBrokerOfferAck, ID: env.ID})
		}
	}
}

var acknowledgedOffers = map[protocol.MessageType]bool{
	protocol.MsgBrokerOffer:  true,
	protocol.MsgAttachOffer:  true,
	protocol.MsgForwardOffer: true,
}

// Request sends an envelope with a fresh correlation id and waits for the reply
// or context cancellation.
func (r *RPC) Request(ctx context.Context, msgType protocol.MessageType, payload any) (protocol.Envelope, error) {
	corrID := id.New()
	data, err := json.Marshal(payload)
	if err != nil {
		return protocol.Envelope{}, err
	}
	ch := make(chan protocol.Envelope, 1)
	r.mu.Lock()
	r.waiters[corrID] = ch
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.waiters, corrID)
		r.mu.Unlock()
	}()

	if err := r.send(protocol.Envelope{Type: msgType, ID: corrID, Payload: data}); err != nil {
		return protocol.Envelope{}, err
	}
	select {
	case <-ctx.Done():
		return protocol.Envelope{}, ctx.Err()
	case <-r.closed:
		return protocol.Envelope{}, errors.New("towerclient: rpc connection closed")
	case env := <-ch:
		return env, nil
	}
}

// Send sends a one-way envelope (used for replies to pushed messages).
func (r *RPC) Send(env protocol.Envelope) error { return r.send(env) }

// Ping sends an application-level keepalive.
func (r *RPC) Ping(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err := r.Request(ctx, protocol.MsgPing, struct{}{})
	return err
}

// Closed returns a channel closed when the connection drops.
func (r *RPC) Closed() <-chan struct{} { return r.closed }

func (r *RPC) close(_ error) {
	r.closeOnce.Do(func() {
		close(r.closed)
		_ = r.ws.Close()
	})
}

// Close terminates the RPC connection.
func (r *RPC) Close() error { r.close(nil); return nil }
