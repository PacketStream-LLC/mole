package protocol

// Stream handshake. An exporting client dials a server, sends a StreamHello of
// StreamKindAttach and serves the streams the server opens back down that
// session. A consumer sends StreamKindConsume on each stream it opens. Raw
// bytes flow both ways after the ack.

// StreamKind is what the side opening a session or stream wants.
type StreamKind string

const (
	// StreamKindConsume asks the far side to carry this stream to a tunnel's
	// target. It is the zero value.
	StreamKindConsume StreamKind = ""
	// StreamKindAttach registers the dialing side as the exporter of its tunnels.
	// The server holds the session and opens streams back down it.
	StreamKindAttach StreamKind = "attach"
	// StreamKindForward is a server handing a consumer's session to the peer server
	// that holds the exporter's session. The receiver takes the sender's identity
	// from the tower's offer and does not forward the session again.
	StreamKindForward StreamKind = "forward"
)

// StreamHello is the first message on a tunnel stream, length-prefixed JSON
// (see ReadStreamHello/WriteStreamHello in package transport).
type StreamHello struct {
	Kind StreamKind `json:"kind,omitempty"`

	SessionID string `json:"session_id"`
	TunnelID  string `json:"tunnel_id"`
	// Ticket is the one-time credential from BrokerResponsePayload. The serving
	// side validates it against the offer.
	Ticket string `json:"ticket"`

	// AttachToken authorizes an attach. The server takes the client id from the
	// tower's matching offer, never from the client.
	AttachToken string `json:"attach_token,omitempty"`

	// ForwardToken authorizes a StreamKindForward stream. The receiving server
	// takes the forwarding server and the exporter from the tower's matching offer.
	ForwardToken string `json:"forward_token,omitempty"`

	// Hops counts the server-to-server hops this stream has taken: zero from a
	// consumer, one from a forwarding server. A receiver uses it to refuse to
	// forward again, which prevents routing cycles.
	Hops int `json:"hops,omitempty"`

	// SrcAddr and DstAddr ("ip:port") are where the consumer connected from and
	// the address it reached. The server the consumer dialed sets them from the
	// connection and ignores what the consumer sent, unless the broker offer set
	// TrustOrigin. They travel unchanged to a peer server and the exporting client,
	// which uses them for the PROXY protocol header. Empty when the transport has
	// no address (WebRTC before ICE settles).
	SrcAddr string `json:"src_addr,omitempty"`
	DstAddr string `json:"dst_addr,omitempty"`

	// DatagramFlow, on a peer-to-peer stream of a "udp" tunnel, is the number that tags
	// this stream's datagrams on the connection's lossy channel. Zero keeps them all on
	// the stream.
	DatagramFlow uint32 `json:"datagram_flow,omitempty"`
}

// StreamHelloAck is the serving side's answer to a stream or an attach.
type StreamHelloAck struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}
