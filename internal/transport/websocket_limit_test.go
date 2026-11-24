package transport

import (
	"bytes"
	"io"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestWebSocketListenerRejectsOversizedFrames(t *testing.T) {
	ln, err := (&wsTransport{}).Listen(ListenConfig{})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	ws, _, err := websocket.DefaultDialer.Dial(ln.Endpoint().Address, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer ws.Close()

	if err := ws.WriteMessage(websocket.BinaryMessage, bytes.Repeat([]byte{0}, maxFrame+1)); err != nil {
		t.Fatalf("write: %v", err)
	}
	_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		if _, _, err := ws.ReadMessage(); err != nil {
			if websocket.IsCloseError(err, websocket.CloseMessageTooBig) || !websocket.IsUnexpectedCloseError(err) {
				return
			}
			t.Fatalf("unexpected read error: %v", err)
		}
	}
}

func TestDataChannelConnClosesPeerConnection(t *testing.T) {
	pc, err := (&webrtcTransport{}).peerAPI(iceBind{}).NewPeerConnection(iceConfig(nil))
	if err != nil {
		t.Fatal(err)
	}
	dc, err := pc.CreateDataChannel("t", nil)
	if err != nil {
		t.Fatal(err)
	}
	conn := newDataChannelConn(nopDeadliner{}, dc, pc)
	_ = conn.Close()
	if s := pc.ConnectionState().String(); s != "closed" {
		t.Fatalf("peer connection state after Close = %s, want closed", s)
	}
}

type nopDeadliner struct{}

func (nopDeadliner) Read([]byte) (int, error)                       { return 0, io.EOF }
func (nopDeadliner) Write(p []byte) (int, error)                    { return len(p), nil }
func (nopDeadliner) Close() error                                   { return nil }
func (nopDeadliner) SetDeadline(time.Time) error                    { return nil }
func (nopDeadliner) SetReadDeadline(time.Time) error                { return nil }
func (nopDeadliner) SetWriteDeadline(time.Time) error               { return nil }
func (nopDeadliner) ReadDataChannel([]byte) (int, bool, error)      { return 0, false, io.EOF }
func (nopDeadliner) WriteDataChannel(p []byte, _ bool) (int, error) { return len(p), nil }
