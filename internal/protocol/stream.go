package protocol

// Stream handshake.
//
// Every tunnel session is established by DIALING OUT, by both ends. An exporting
// client dials a server and sends a StreamHello with Kind StreamKindAttach, then holds
// that session open and serves streams the server opens back down it. A consumer dials
// (a server, or the exporter's WebRTC signaling id) and sends Kind StreamKindConsume on
// each stream it opens. Raw bytes flow in both directions after the ack.
//
// The tower is never in this path.

// StreamKind distinguishes what the side opening a session or stream wants.
//
// It exists because a server's listener receives structurally different arrivals --
// an exporter offering to serve, a consumer asking to be served, and a peer server
// carrying a consumer it cannot serve itself -- and they must not be confused for one
// another.
type StreamKind string

const (
	// StreamKindConsume asks the far side to carry this stream to a tunnel's target.
	// It is the default, so a zero value reads as a consumer stream.
	StreamKindConsume StreamKind = ""
	// StreamKindAttach registers the dialing side as the EXPORTER of the named
	// tunnels. The server holds the session and opens streams back down it, which is
	// what lets an exporter with no reachable port serve a tunnel.
	StreamKindAttach StreamKind = "attach"
	// StreamKindForward is one SERVER handing a session to another because the
	// exporting client holds its session to the other one. Servers mesh, so a
	// consumer's entry server is not necessarily the server that can reach the
	// exporter.
	//
	// It is distinct from StreamKindConsume even though the bytes that follow are
	// identical, for two reasons. The receiving server takes the arriving server's
	// identity from the TOWER's offer rather than from the wire, and it must be able
	// to tell that a session already crossed a server hop so it does not forward it
	// again -- neither of which is expressible if a forward looks like a consumer.
	StreamKindForward StreamKind = "forward"
)

// StreamHello is the first message on a tunnel stream, length-prefixed and
// JSON-encoded (see ReadStreamHello/WriteStreamHello in package transport).
type StreamHello struct {
	// Kind selects attach (exporter offering to serve) or consume (default).
	Kind StreamKind `json:"kind,omitempty"`

	SessionID string `json:"session_id"`
	TunnelID  string `json:"tunnel_id"`
	// Ticket is the one-time credential issued by the tower in
	// BrokerResponsePayload; the serving side validates it against the offer.
	Ticket string `json:"ticket"`

	// AttachToken authorizes an attach. The tower issued it to this client and pushed
	// the matching client id to the server, so the server learns WHICH client is
	// attaching from the tower rather than from the client's own claim.
	//
	// A server's address is public, so a self-asserted id would let anything that can
	// reach the server claim to be an exporter and receive its consumers.
	AttachToken string `json:"attach_token,omitempty"`

	// ForwardToken authorizes a StreamKindForward stream from a peer server. The
	// tower issued it to the forwarding server and pushed the matching pairing to the
	// receiving server, so the receiver learns which server is forwarding and which
	// exporter the session is for from the TOWER rather than from the wire.
	//
	// This is the attach token's reasoning applied to the server-to-server hop: a
	// server's address is just as public to another server as it is to a client.
	ForwardToken string `json:"forward_token,omitempty"`

	// Hops counts the SERVER-TO-SERVER hops this stream has already taken. A
	// consumer sends zero; a forwarding server sends one.
	//
	// It exists so a receiving server can refuse to forward again. Servers mesh, and
	// a mesh with no hop accounting can route a stream in a cycle until something
	// exhausts; refusing at a fixed limit turns that into an immediate, reportable
	// error instead.
	Hops int `json:"hops,omitempty"`

	// SrcAddr and DstAddr ("ip:port") are where the consumer connected from and the
	// address it reached, as the server it dialed saw the connection: the end user and
	// its way into the mesh.
	//
	// That server sets them from the connection itself and ignores whatever a
	// consumer sent, so they are never the consumer's own claim. They travel onward
	// unchanged -- to a peer server, whose hop is authorized by the forward token, and
	// to the exporting client -- because the exporter is what reaches the tunnel's
	// target, and a PROXY protocol header to that target would carry exactly these.
	// Empty when the transport has no address to give (WebRTC before ICE settles).
	SrcAddr string `json:"src_addr,omitempty"`
	DstAddr string `json:"dst_addr,omitempty"`
}

// StreamHelloAck is returned by the serving side to confirm the stream or the
// attachment is accepted.
type StreamHelloAck struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}
