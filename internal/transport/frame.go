package transport

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"

	"github.com/PacketStream-LLC/mole/internal/protocol"
)

// maxFrameLen bounds a length-prefixed control frame to guard against abuse.
const maxFrameLen = 1 << 16 // 64 KiB

// writeFrame writes a 4-byte big-endian length prefix followed by the JSON
// encoding of v.
func writeFrame(w io.Writer, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(data) > maxFrameLen {
		return fmt.Errorf("transport: frame too large (%d bytes)", len(data))
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(data)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}

// readFrame reads a length-prefixed JSON frame into v.
func readFrame(r io.Reader, v any) error {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n > maxFrameLen {
		return fmt.Errorf("transport: frame too large (%d bytes)", n)
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(r, data); err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

// WriteStreamHello sends the stream handshake on a freshly opened stream.
func WriteStreamHello(w io.Writer, h protocol.StreamHello) error {
	return writeFrame(w, h)
}

// ReadStreamHello reads the stream handshake from a stream.
func ReadStreamHello(r io.Reader) (protocol.StreamHello, error) {
	var h protocol.StreamHello
	err := readFrame(r, &h)
	return h, err
}

// WriteStreamHelloAck sends the exporting client's acknowledgement of a stream.
func WriteStreamHelloAck(w io.Writer, a protocol.StreamHelloAck) error {
	return writeFrame(w, a)
}

// ReadStreamHelloAck reads the exporting client's acknowledgement.
func ReadStreamHelloAck(r io.Reader) (protocol.StreamHelloAck, error) {
	var a protocol.StreamHelloAck
	err := readFrame(r, &a)
	return a, err
}
