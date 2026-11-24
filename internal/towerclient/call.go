package towerclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/PacketStream-LLC/mole/internal/logs"
	"github.com/PacketStream-LLC/mole/internal/protocol"
)

var (
	ErrRejected            = errors.New("rejected by the tower")
	ErrUnsupportedProtocol = errors.New("tower does not support this agent's protocol version")
)

type RejectedError struct {
	Message string
}

func (e *RejectedError) Error() string { return e.Message }

func (e *RejectedError) Unwrap() error { return ErrRejected }

type Handlers map[protocol.MessageType]func(json.RawMessage)

func On[T any](h Handlers, msgType protocol.MessageType, fn func(T)) {
	h[msgType] = func(raw json.RawMessage) {
		var payload T
		if err := json.Unmarshal(raw, &payload); err != nil {
			logs.Debugf("rpc: dropping malformed %s push: %v", msgType, err)
			return
		}
		fn(payload)
	}
}

func Call[Resp any](ctx context.Context, r *RPC, msgType protocol.MessageType, req any) (Resp, error) {
	var resp Resp
	env, err := r.Request(ctx, msgType, req)
	if err != nil {
		return resp, err
	}
	if env.Type == protocol.MsgError {
		return resp, rejection(env)
	}
	if len(env.Payload) == 0 {
		return resp, nil
	}
	if err := json.Unmarshal(env.Payload, &resp); err != nil {
		return resp, fmt.Errorf("decode %s reply: %w", msgType, err)
	}
	return resp, nil
}

func rejection(env protocol.Envelope) *RejectedError {
	var payload protocol.ErrorPayload
	_ = json.Unmarshal(env.Payload, &payload)
	if payload.Message == "" {
		payload.Message = "request refused"
	}
	return &RejectedError{Message: payload.Message}
}
