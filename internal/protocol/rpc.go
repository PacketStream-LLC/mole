package protocol

import (
	"encoding/json"
	"time"
)

// RPC over the per-agent websocket (/v1/servers/:id/rpc and
// /v1/clients/:id/rpc). The tower uses this channel to broker tunnel sessions.
// Messages are JSON-encoded Envelopes; Type selects how Payload is interpreted.
//
// Only a server ever listens for inbound connections. A client -- whether it
// exports a tunnel or consumes one -- exclusively DIALS OUT, because an edge agent
// behind NAT, in a container or on a laptop has no port anyone can reach. An
// exporting client therefore dials a server and HOLDS that session open; the server
// opens streams back down it when a consumer arrives. Nothing here ever hands a
// consumer a client's address, because a client has none.

const (
	ProtocolVersion    = 1
	MinProtocolVersion = 1
)

// MessageType enumerates the RPC message kinds.
type MessageType string

const (
	// MsgHello is sent by the agent immediately after connecting its RPC
	// websocket so the tower can associate the socket with the agent id.
	MsgHello    MessageType = "hello"
	MsgHelloAck MessageType = "hello_ack"
	// MsgPing/MsgPong are application-level keepalives layered on top of the
	// websocket control frames (yamux keepalive handles the tunnel connection).
	MsgPing MessageType = "ping"
	MsgPong MessageType = "pong"

	// MsgBrokerRequest is sent by a consumer (client or server) to ask the
	// tower to broker a session to a tunnel it may reach.
	MsgBrokerRequest MessageType = "broker_request"
	// MsgBrokerOffer is pushed by the tower to the side that will SERVE a session,
	// instructing it to expect that session for a given tunnel.
	//
	// For a relayed tunnel it goes to the server, which then opens a stream
	// down the exporter's held session. For a peer-to-peer tunnel it goes to the
	// exporting client, which answers the consumer's WebRTC offer.
	MsgBrokerOffer MessageType = "broker_offer"
	// MsgBrokerOfferAck is returned by the serving side once it has RECORDED the
	// offer's ticket.
	//
	// The tower waits for it before answering the consumer. Without that, the offer
	// and the response travel on two independent sockets and the consumer can dial
	// before the serving side has stored the ticket, which it would then reject as
	// invalid.
	MsgBrokerOfferAck MessageType = "broker_offer_ack"
	// MsgBrokerResponse is returned to the consumer with the endpoint to dial and
	// the session ticket to present on connect.
	//
	// The endpoint is a SERVER's, or -- for a peer-to-peer tunnel -- the exporting
	// client's signaling id. It is never a client's listen address; clients do not
	// listen.
	MsgBrokerResponse MessageType = "broker_response"

	// MsgRenew extends an ephemeral client's lease, and MsgRenewed returns the
	// new deadline.
	//
	// It travels on the RPC socket rather than over REST because the socket is the
	// thing whose liveness the lease is really tracking. A renewal that arrived while
	// the socket was gone would extend the life of a row nothing is using, which is
	// the exact leak the lease exists to prevent.
	//
	// The socket alone is not enough to keep the row, though: a browser tab suspended
	// by a phone locking its screen holds a socket the tower still believes in for as
	// long as the TCP connection survives. Requiring an explicit renewal is what makes
	// "still there" an active claim instead of an assumption.
	MsgRenew   MessageType = "renew"
	MsgRenewed MessageType = "renewed"

	// MsgAssignment pushes a client its current tunnel assignment, so a tunnel defined
	// or edited on the tower takes effect without waiting for a reconnect.
	//
	// It is a full replacement rather than a delta, for the same reason MsgAnnounce is:
	// the tower is the single source of truth, so sending what it holds cannot drift
	// from it, whereas a sequence of deltas can.
	MsgAssignment MessageType = "assignment"

	// MsgAnnounce updates an agent's advertised tunnel endpoints after the hello.
	//
	// Only a server has endpoints to announce. Endpoints are not fixed at
	// connect time: a signaling-based transport advertises the agent's own id, which
	// the tower only issues at registration, and a transport may come up or go away
	// while the agent is running. Re-announcing keeps discovery current instead of
	// freezing it at the first message.
	MsgAnnounce MessageType = "announce"

	// MsgAttachRequest is sent by an exporting CLIENT to ask the tower to authorize it
	// attaching to a named server.
	//
	// It exists because a server's address is public, so the attach itself cannot be
	// self-asserted: anything that could reach the server and claim to be client C
	// would receive C's consumers. The tower is the only party that has an
	// authenticated channel to both, so it mints a one-time token, hands it to the
	// server, and returns it here. Exactly the reasoning behind the broker ticket,
	// applied to the other direction.
	MsgAttachRequest MessageType = "attach_request"
	// MsgAttachResponse returns the token the client must present to the server.
	MsgAttachResponse MessageType = "attach_response"
	// MsgAttachOffer is pushed by the tower to a server, telling it to expect an
	// exporting client to attach with the given token.
	MsgAttachOffer MessageType = "attach_offer"

	// MsgForwardOffer is pushed by the tower to the server that HOLDS an exporting
	// client's session, telling it to expect a peer server to forward a consumer's
	// session in.
	//
	// It is the mesh hop's half of the broker. Servers mesh, so the server a consumer
	// was brokered to is not always the one that can reach the exporter; the tower
	// pushes this to the far server and hands the near one a matching token and the
	// far server's endpoint. The far server then takes the forwarding server's
	// identity and the exporter it may reach from HERE rather than from the wire --
	// the same reason MsgAttachOffer exists for a client attach.
	MsgForwardOffer MessageType = "forward_offer"

	// MsgAttach is sent by an exporting CLIENT once it holds an open outbound session
	// to a server, so the tower knows where to broker consumers.
	//
	// This replaces advertising an address. The exporting client has no address; what
	// it has is a session it dialed and is holding open, and the server on the far end
	// of that session is the thing a consumer can actually reach. The tower records
	// the pairing and nothing more -- it still carries no bytes.
	MsgAttach        MessageType = "attach"
	MsgDrainRequest  MessageType = "drain_request"
	MsgDrainResponse MessageType = "drain_response"
	MsgServerEvict   MessageType = "server_evict"

	// MsgTrafficReport is sent by a SERVER with the bytes it relayed since its last
	// report, per session, and answered with MsgTrafficReportAck.
	//
	// Only servers report, because only a server carries tunnel bytes: a peer-to-peer
	// session never crosses one, so it is never counted, which is the point -- these
	// are statistics for the relayed path. The server sends deltas and the session
	// keys it already knows; who the session belongs to is resolved by the tower.
	MsgTrafficReport    MessageType = "traffic_report"
	MsgTrafficReportAck MessageType = "traffic_report_ack"

	// MsgSignal carries a transport's connection-setup message between two agents,
	// relayed by the tower.
	//
	// It exists because some transports cannot be set up by dialing an address: WebRTC
	// needs SDP and ICE candidates exchanged BEFORE any peer-to-peer path exists. The
	// tower already has an authenticated websocket to every agent, so it relays these
	// rather than requiring a separate signaling service.
	//
	// The tower does not interpret the payload -- same rule as Endpoint.Address.
	// It routes by agent id and transport name and passes the bytes through.
	MsgSignal MessageType = "signal"

	// MsgError carries a failure for a correlated request.
	MsgError MessageType = "error"
)

// Envelope is the framing for all RPC messages. ID correlates requests with
// responses; Payload is a type-specific JSON object.
type Envelope struct {
	Type    MessageType     `json:"type"`
	ID      string          `json:"id,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// HelloPayload authenticates and identifies a freshly opened RPC socket, and is
// where an agent registers what it can do with the tower.
//
// A SERVER opens whichever transports it can and reports an endpoint for each.
// A CLIENT reports no endpoints ever -- it does not listen -- but still reports the
// transports it can DIAL, which is what the tower intersects with a server's
// endpoints when brokering.
type HelloPayload struct {
	Role            Role   `json:"role"`
	ID              string `json:"id"`
	ProtocolVersion int    `json:"protocol_version"`
	// Endpoints are the ways this agent can be reached, one per open transport.
	// Only a server sets this; a client has no reachable address.
	Endpoints []Endpoint `json:"endpoints,omitempty"`
	// Transports are the transports this agent can dial, best-first. The tower
	// intersects this with the far side's endpoints.
	Transports []string `json:"transports,omitempty"`
	// PeerToPeer reports that this agent is ANSWERING peer-to-peer (WebRTC) offers,
	// so the tower may broker a "direct" session to it.
	//
	// It is distinct from having WebRTC in Transports: dialing WebRTC and answering
	// offers on it are separate capabilities, and an exporting client may well need to
	// dial a WebRTC server while not offering a peer-to-peer path itself. Stating it
	// explicitly is also what lets the tower skip a path that could never come up,
	// instead of brokering it and leaving the consumer to discover the failure only
	// after ICE times out.
	PeerToPeer bool `json:"peer_to_peer,omitempty"`
}

type HelloAckPayload struct {
	ProtocolVersion int `json:"protocol_version"`
}

// Endpoint is one advertised way to reach a SERVER's tunnel listener.
//
// Address is OPAQUE: only the named transport may interpret it. A websocket puts a
// full ws:// URL here (it needs a path), raw TCP puts host:port, WebRTC puts a
// signaling identifier. The tower relays it verbatim, which is what lets transports
// with incompatible addressing coexist without the tower knowing any of them.
type Endpoint struct {
	Transport string `json:"transport"`
	Address   string `json:"address"`
	// Audience, when set, is the only role that may use this endpoint. A server that
	// meets only other servers over WebRTC, or only clients, advertises it this way so
	// the tower never hands it to the other kind. Empty is everyone.
	Audience Role `json:"audience,omitempty"`
}

// UsableBy reports whether an agent of the given role may use this endpoint.
func (e Endpoint) UsableBy(role Role) bool { return e.Audience == "" || e.Audience == role }

// AnnouncePayload replaces a server's advertised endpoints.
//
// It is a full replacement rather than a delta: a transport that stopped listening
// must disappear from discovery, and expressing that as an absence is simpler and
// harder to get wrong than a remove list.
type AnnouncePayload struct {
	Endpoints []Endpoint `json:"endpoints"`
	// PeerURL is where OTHER SERVERS reach this one directly, bypassing the public
	// URL it may share with them (ws://<pod ip>:7100/data). A server that receives a
	// connection addressed to a peer forwards it there. Never given to clients.
	PeerURL string `json:"peer_url,omitempty"`
	// AllowIngress is a server's ServerConfig.AllowIngress. Absent allows ingress, as
	// every server did before it was announced.
	AllowIngress *bool `json:"allow_ingress,omitempty"`
}

// AttachPayload reports that an exporting client is holding an open outbound
// session to the named server, and is serving inbound streams on it.
//
// This is the replacement for advertising an address. The tower records which server
// can reach this client and brokers consumers to that server; the server opens a
// stream back down the held session. An exporter that has not attached is connected
// but not brokerable, which is accurate -- there is no path to it yet.
type AttachPayload struct {
	// ServerID is the server this client holds a session to.
	ServerID string `json:"server_id"`
	// Tunnels are the tunnel ids this client will serve on that session. The server
	// authorizes an inbound stream against the ticket the tower issued, so this is
	// discovery rather than authorization.
	Tunnels []string `json:"tunnels,omitempty"`
}

// AttachRequestPayload asks the tower to authorize attaching to a server.
type AttachRequestPayload struct {
	// ServerID is the server the client intends to dial.
	ServerID string `json:"server_id"`
}

// AttachResponsePayload carries the one-time token to present to the server.
type AttachResponsePayload struct {
	ServerID string `json:"server_id"`
	// Token proves to the server that the TOWER agrees this client is who it claims to
	// be. Without it the server would have to take the client's word for its own id.
	Token string `json:"token"`
}

// AttachOfferPayload tells a server to expect an exporting client to attach.
//
// The server matches an inbound attach on Token and takes ClientID from HERE rather
// than from the client, so a client cannot attach as somebody else.
type AttachOfferPayload struct {
	ClientID string `json:"client_id"`
	Token    string `json:"token"`
}

type DrainResponsePayload struct {
	EvictedClients int `json:"evicted_clients"`
}

type ServerEvictPayload struct {
	ServerID string `json:"server_id"`
	// Target is the server the tower wants this client on next. Empty leaves the
	// choice to the client, which takes the least loaded one discovery lists first.
	//
	// Naming it is what spreads a move: clients evicted together would otherwise all
	// discover the same least loaded server at the same moment and pile onto it.
	Target string `json:"target,omitempty"`
}

// BrokerRequestPayload is a consumer's request to reach a tunnel.
type BrokerRequestPayload struct {
	TunnelID string `json:"tunnel_id"`
	// ForceRelay refuses the peer-to-peer path for this session.
	//
	// A consumer sets it to fall back after ICE could not negotiate. The tower cannot
	// detect that itself -- it is out of the byte path by then, which is the entire
	// point of the direct mode -- so the consumer that watched it fail is what asks for
	// the server instead.
	ForceRelay bool `json:"force_relay,omitempty"`
}

// ModeDirect/ModeRelayed values live in rest.go alongside TunnelMode.

// BrokerOfferPayload tells the serving side to expect an inbound session.
//
// Who receives it depends on the mode: a server for ModeRelayed, the
// exporting client for ModeDirect (where it answers the consumer's WebRTC offer).
type BrokerOfferPayload struct {
	SessionID string `json:"session_id"`
	TunnelID  string `json:"tunnel_id"`
	// Transport names the transport the consumer will arrive over.
	Transport string `json:"transport"`
	// Mode is the tunnel's routing mode ("direct" or "relayed").
	Mode TunnelMode `json:"mode"`
	// Ticket is the one-time credential the consumer will present on the data
	// connection; the serving side validates the inbound StreamHello against it.
	Ticket string `json:"ticket"`
	// ClientID is the exporting client this session is for. A server uses it to pick
	// the held session to open a stream on; it is empty for a peer-to-peer offer,
	// where the recipient IS the exporting client.
	ClientID string `json:"client_id,omitempty"`
	// Forward, when set, tells the receiving server that it cannot serve this session
	// itself and must forward it to the named peer server.
	//
	// The tower fills it in when the exporting client holds its session to a
	// DIFFERENT server than the one the consumer was brokered to. Absent means the
	// receiving server holds the exporter's session and serves the consumer directly,
	// which is the single-hop path and pays nothing for this field existing.
	Forward *ForwardInstruction `json:"forward,omitempty"`
	// TrustOrigin lets the consumer state, in its stream hello, the end user it is
	// connecting on behalf of (SrcAddr, DstAddr). The tower sets it only for a consumer
	// signed in with an administrative credential -- a front proxy
	// that accepted the user's connection itself. For anyone else the
	// address is taken from the connection, whatever the hello says.
	TrustOrigin bool `json:"trust_origin,omitempty"`
}

// ForwardInstruction is everything the consumer's entry server needs to hand the
// session to the server that can actually reach the exporter.
//
// The tower resolves the whole hop before either server hears about it: it pushed a
// MsgForwardOffer to the far server and put the matching credential here. So the entry
// server performs a dial it has been told to perform, rather than discovering peers
// and deciding for itself -- the tower is the only party with an authenticated channel
// to every server, so it is the only one that can say a given address really is
// server B.
type ForwardInstruction struct {
	// ServerID is the peer server holding the exporting client's session.
	ServerID string `json:"server_id"`
	// Endpoint is how to reach that peer, on a transport the tower already confirmed
	// the forwarding server can dial. The address is opaque, exactly as it is for a
	// consumer.
	Endpoint Endpoint `json:"endpoint"`
	// Token authorizes the forward to the peer. The peer validates it against the
	// MsgForwardOffer the tower pushed it, so the forwarding server's identity is the
	// tower's word rather than its own claim.
	Token string `json:"token"`
}

// ForwardOfferPayload tells a server to expect a peer server to forward a consumer's
// session in for a tunnel it can reach.
//
// The receiving server matches an inbound forward on Token and takes both the
// forwarding server's id and the exporting client from HERE, so a peer cannot forward
// a session for an exporter the tower did not authorize it to reach.
type ForwardOfferPayload struct {
	// FromServerID is the peer server the tower authorized to forward.
	FromServerID string `json:"from_server_id"`
	// TunnelID is the tunnel the forwarded session is for.
	TunnelID string `json:"tunnel_id"`
	// ClientID is the exporting client whose held session the receiving server should
	// open a stream on.
	ClientID string `json:"client_id"`
	// Token is the one-time credential the forwarding server will present.
	Token string `json:"token"`
}

// BrokerResponsePayload gives the consumer everything needed to connect for this
// session.
type BrokerResponsePayload struct {
	SessionID string `json:"session_id"`
	TunnelID  string `json:"tunnel_id"`
	// Mode is how the bytes will travel. For "relayed" Endpoint is a server's
	// listener; for "direct" it is the exporting client's WebRTC signaling id, and
	// the two peers negotiate a path with no server in the byte path.
	Mode TunnelMode `json:"mode"`
	// Endpoint is the transport the tower chose plus the address to dial. The tower
	// selected a transport both peers support and is relaying the address the far
	// side advertised, unmodified.
	Endpoint Endpoint `json:"endpoint"`
	// Fallbacks are the same server's other endpoints the consumer can dial, in the
	// consumer's own preference order, for when Endpoint cannot be reached from where
	// the consumer is -- WebRTC without a usable ICE path, say. The ticket is good on
	// any of them: the server checks it, not the transport it arrived over. Empty for
	// a direct session.
	Fallbacks []Endpoint `json:"fallbacks,omitempty"`
	// Ticket is a one-time credential the consumer presents on the data
	// connection so the peer can authorize the brokered session.
	Ticket string `json:"ticket"`
}

// RenewedPayload returns an ephemeral client's extended lease.
type RenewedPayload struct {
	Lease Lease `json:"lease"`
}

// AssignmentPayload carries a client's full tunnel assignment.
//
// Tunnels is the complete set the tower holds for that client, targets included --
// the client is the party that dials them. A client applies it wholesale rather than
// merging, so what it serves is what the tower says it serves.
type AssignmentPayload struct {
	Tunnels []TunnelAssignment `json:"tunnels"`
}

// SignalPayload is one transport-specific setup message relayed between agents.
//
// The tower reads only the routing fields. Data is opaque: for WebRTC it carries SDP
// and ICE candidates, but nothing in the tower knows that, which is what keeps a new
// transport from requiring tower changes.
type SignalPayload struct {
	// Transport names the transport this message belongs to, so the receiving agent
	// hands it to the right implementation.
	Transport string `json:"transport"`
	// To is the agent id to deliver this to. On a relayed message the tower rewrites
	// it to the sender so the peer can reply.
	To string `json:"to,omitempty"`
	// From is filled in by the tower with the sending agent's id. An agent cannot set
	// it, so a peer's identity is the tower's word rather than the sender's claim.
	From string `json:"from,omitempty"`
	// FromRole is filled in by the tower with the sending agent's role, for the same
	// reason as From. A server uses it to meet peer servers and clients on different
	// addresses.
	FromRole Role `json:"from_role,omitempty"`
	// SessionID correlates a signaling exchange with the brokered session it is
	// setting up, so concurrent connections between the same pair do not interleave.
	SessionID string `json:"session_id"`
	// Data is the transport's own payload, uninterpreted by the tower.
	Data json.RawMessage `json:"data"`
}

// ErrorPayload describes a failure correlated to a request ID.
type ErrorPayload struct {
	Message string `json:"message"`
}

// TrafficLeg says which CLIENT-facing segment of a relayed session a server carried.
//
// What is worth measuring is where a session meets a client: the consumer's segment
// and the exporter's. A server-to-server hop between them is the mesh's internal
// plumbing and is not a segment of its own -- it is simply the far side of the two
// servers that carry the client segments. So a server reports by which client it
// faced:
//
//   - one server carrying the whole session faces both ends, and reports "both";
//   - in a meshed session the server the consumer dialed faces only the consumer, and
//     the server holding the exporter's session faces only the exporter.
//
// Each session therefore has exactly one consumer-side record and one exporter-side
// record per window ("both" being each), which is what lets a query count a session
// once without knowing whether it was meshed.
type TrafficLeg string

const (
	// TrafficLegConsumer is a server between the consumer and a peer server.
	TrafficLegConsumer TrafficLeg = "consumer"
	// TrafficLegExporter is a server between a peer server and the exporter.
	TrafficLegExporter TrafficLeg = "exporter"
	// TrafficLegBoth is a server carrying the session end to end.
	TrafficLegBoth TrafficLeg = "both"
)

// TrafficRecord is the bytes one server relayed for one session and leg over a report
// window. The counts are deltas since the previous report, not running totals, so the
// tower and anything downstream can sum records without knowing about sessions.
type TrafficRecord struct {
	SessionID string     `json:"session_id"`
	TunnelID  string     `json:"tunnel_id"`
	Leg       TrafficLeg `json:"leg"`
	// BytesUp flowed consumer -> exporter; BytesDown flowed exporter -> consumer.
	BytesUp   uint64 `json:"bytes_up"`
	BytesDown uint64 `json:"bytes_down"`
	// StreamsOpened and StreamsClosed count streams of this session that began and
	// ended within the window.
	StreamsOpened uint32 `json:"streams_opened"`
	StreamsClosed uint32 `json:"streams_closed"`
	// SrcIP/SrcPort are where the consumer connected from and DstIP/DstPort the
	// server address it reached; Protocol is "tcp" or "udp" (WebRTC). They are set on
	// the consumer's segment ("consumer" or "both") only: an "exporter" record would
	// otherwise carry the address of the peer server, which is the mesh's own hop.
	SrcIP    string `json:"src_ip,omitempty"`
	SrcPort  uint16 `json:"src_port,omitempty"`
	DstIP    string `json:"dst_ip,omitempty"`
	DstPort  uint16 `json:"dst_port,omitempty"`
	Protocol string `json:"protocol,omitempty"`
	// StreamsDenied counts consumer streams this server refused -- a bad or spent
	// ticket, an exporter that is gone -- and DenyReason says why. A refused stream
	// carried no bytes.
	StreamsDenied uint32 `json:"streams_denied,omitempty"`
	DenyReason    string `json:"deny_reason,omitempty"`
}

// TrafficReportPayload carries a server's relayed traffic for one report window.
//
// Seq increases by one per report the server has not yet had acknowledged, and is
// reused when a report is resent, so the tower can drop a report it already took.
type TrafficReportPayload struct {
	Seq         uint64          `json:"seq"`
	WindowStart time.Time       `json:"window_start"`
	WindowEnd   time.Time       `json:"window_end"`
	Records     []TrafficRecord `json:"records"`
}

// TrafficReportAckPayload acknowledges a traffic report. Once a server has it, the
// records in that report are the tower's to keep.
type TrafficReportAckPayload struct {
	Seq uint64 `json:"seq"`
}
