package transport

import "time"

// MessageConn is the websocket surface the RPC channel needs. Both
// gorilla/websocket and fasthttp/websocket conns satisfy it, so the tower and
// agents share the RPC code.
type MessageConn interface {
	ReadMessage() (messageType int, p []byte, err error)
	WriteMessage(messageType int, data []byte) error
	Close() error
}

// TextMessage is the websocket opcode for text frames (RFC 6455).
const TextMessage = 1

// RPCConn sends and receives JSON RPC envelopes as text frames.
type RPCConn struct {
	ws MessageConn
}

// NewRPCConn wraps a websocket message connection for RPC use.
func NewRPCConn(ws MessageConn) *RPCConn { return &RPCConn{ws: ws} }

// WriteMessage sends a single text frame.
func (c *RPCConn) WriteMessage(data []byte) error {
	return c.ws.WriteMessage(TextMessage, data)
}

// ReadMessage returns the next text or binary frame payload.
func (c *RPCConn) ReadMessage() ([]byte, error) {
	for {
		mt, data, err := c.ws.ReadMessage()
		if err != nil {
			return nil, err
		}
		if mt == TextMessage || mt == binaryMessage {
			return data, nil
		}
	}
}

// Close closes the underlying websocket.
func (c *RPCConn) Close() error { return c.ws.Close() }

// ReadDeadliner returns the underlying socket's read deadline setter, if it has
// one. A hijacked fasthttp connection's Close does nothing, so expiring the
// read deadline is the only way to end it from another goroutine.
func (c *RPCConn) ReadDeadliner() (interface{ SetReadDeadline(time.Time) error }, bool) {
	d, ok := c.ws.(interface{ SetReadDeadline(time.Time) error })
	return d, ok
}
