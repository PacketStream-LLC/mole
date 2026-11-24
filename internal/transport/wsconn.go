package transport

import (
	"io"
	"net"
	"sync"
	"time"
)

// wsConn is the subset of the gorilla/fasthttp websocket Conn API needed to
// expose a websocket as a streaming net.Conn. Both github.com/gorilla/websocket
// and github.com/fasthttp/websocket satisfy this, which lets the same yamux
// stack run on the client (gorilla) and the fasthttp-based server (fiber).
type wsConn interface {
	ReadMessage() (messageType int, p []byte, err error)
	WriteMessage(messageType int, data []byte) error
	SetReadDeadline(t time.Time) error
	SetWriteDeadline(t time.Time) error
	Close() error
	LocalAddr() net.Addr
	RemoteAddr() net.Addr
}

// binaryMessage is the websocket opcode for binary frames (RFC 6455). Declared
// locally to avoid importing a specific websocket package here.
const binaryMessage = 2

// wsNetConn adapts a websocket connection to net.Conn by treating each binary
// message as a chunk of a byte stream. yamux runs on top of this.
type wsNetConn struct {
	ws wsConn

	readMu sync.Mutex
	buf    []byte // leftover bytes from a partially consumed message

	writeMu sync.Mutex
}

// NewWSNetConn wraps a websocket connection as a net.Conn.
func NewWSNetConn(ws wsConn) net.Conn {
	return &wsNetConn{ws: ws}
}

func (c *wsNetConn) Read(p []byte) (int, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()

	if len(c.buf) == 0 {
		for {
			mt, data, err := c.ws.ReadMessage()
			if err != nil {
				return 0, err
			}
			if mt != binaryMessage {
				// Ignore non-binary frames (e.g. text pings used elsewhere).
				continue
			}
			c.buf = data
			break
		}
	}
	n := copy(p, c.buf)
	c.buf = c.buf[n:]
	return n, nil
}

func (c *wsNetConn) Write(p []byte) (int, error) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if err := c.ws.WriteMessage(binaryMessage, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (c *wsNetConn) Close() error { return c.ws.Close() }

func (c *wsNetConn) LocalAddr() net.Addr  { return c.ws.LocalAddr() }
func (c *wsNetConn) RemoteAddr() net.Addr { return c.ws.RemoteAddr() }

func (c *wsNetConn) SetDeadline(t time.Time) error {
	if err := c.ws.SetReadDeadline(t); err != nil {
		return err
	}
	return c.ws.SetWriteDeadline(t)
}

func (c *wsNetConn) SetReadDeadline(t time.Time) error  { return c.ws.SetReadDeadline(t) }
func (c *wsNetConn) SetWriteDeadline(t time.Time) error { return c.ws.SetWriteDeadline(t) }

var _ net.Conn = (*wsNetConn)(nil)
var _ io.ReadWriteCloser = (*wsNetConn)(nil)
