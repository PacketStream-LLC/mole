package transport

import "time"

// MessageConn is a minimal message-oriented websocket abstraction used by the
// RPC control channel (text/JSON frames). Both github.com/gorilla/websocket
// and github.com/fasthttp/websocket *Conn satisfy this via WriteMessage/
// ReadMessage, so the tower (fasthttp) and agents (gorilla) share the same RPC
// code.
type MessageConn interface {
	ReadMessage() (messageType int, p []byte, err error)
	WriteMessage(messageType int, data []byte) error
	Close() error
}

// TextMessage is the websocket opcode for UTF-8 text frames (RFC 6455).
const TextMessage = 1

// RPCConn wraps a MessageConn to send and receive JSON RPC envelopes as text
// frames.
type RPCConn struct {
	ws MessageConn
}

// NewRPCConn wraps a websocket message connection for RPC use.
func NewRPCConn(ws MessageConn) *RPCConn { return &RPCConn{ws: ws} }

// WriteMessage sends a single text frame.
func (c *RPCConn) WriteMessage(data []byte) error {
	return c.ws.WriteMessage(TextMessage, data)
}

// ReadMessage reads the next text/binary frame payload, skipping control
// frames handled by the underlying library.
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

// ReadDeadliner exposes the underlying socket's read deadline, when it has one.
//
// It exists because Close is not always enough to end a connection. A hijacked fasthttp
// connection has a Close that does nothing -- the socket is closed when the hijack
// handler returns -- so the only way to end one from another goroutine is to make its
// blocked read return, and expiring the read deadline is how that is done portably.
//
// The second return reports whether the socket supports it, since MessageConn does not
// require it.
func (c *RPCConn) ReadDeadliner() (interface{ SetReadDeadline(time.Time) error }, bool) {
	d, ok := c.ws.(interface{ SetReadDeadline(time.Time) error })
	return d, ok
}
