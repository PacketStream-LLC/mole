package protocol

import (
	"encoding/json"
	"time"
)

// RPC over the per-agent websocket (/v1/servers/:id/rpc and
// /v1/clients/:id/rpc). Messages are JSON Envelopes; Type selects how Payload
// is read. Only servers listen: a client's address never appears here.

const (
	ProtocolVersion    = 1
	MinProtocolVersion = 1
)

// MessageType is an RPC message kind.
type MessageType string

const (
	// MsgHello is the agent's first message, binding the socket to its agent id.
	MsgHello    MessageType = "hello"
	MsgHelloAck MessageType = "hello_ack"
	// MsgPing and MsgPong are application-level keepalives on top of the websocket
	// control frames.
	MsgPing MessageType = "ping"
	MsgPong MessageType = "pong"

	// MsgBrokerRequest asks the tower to broker a session to a tunnel.
	MsgBrokerRequest MessageType = "broker_request"
	// MsgBrokerOffer is pushed by the tower to the side that will serve the
	// session: the server for a relayed tunnel, the exporting client for a direct one.
	MsgBrokerOffer MessageType = "broker_offer"
	// MsgBrokerOfferAck is sent by the serving side once it has recorded the
	// offer's ticket. The tower waits for it before answering the consumer, so the
	// consumer cannot dial before the ticket is known.
	MsgBrokerOfferAck MessageType = "broker_offer_ack"
	// MsgBrokerResponse gives the consumer the endpoint to dial and the ticket to
	// present. The endpoint is a server's, or for a direct tunnel the exporting
	// client's signaling id.
	MsgBrokerResponse MessageType = "broker_response"

	// MsgRenew extends an ephemeral client's lease and MsgRenewed returns the new
	// deadline. It travels on the RPC socket so a lease cannot outlive the socket,
	// and it is explicit because a suspended browser tab can hold a socket open.
	MsgRenew   MessageType = "renew"
	MsgRenewed MessageType = "renewed"

	// MsgAssignment pushes a client its full tunnel assignment, replacing the
	// previous one, so tower edits apply without a reconnect.
	MsgAssignment MessageType = "assignment"

	// MsgAnnounce replaces a server's advertised endpoints after the hello, since
	// transports come and go while the server runs.
	MsgAnnounce MessageType = "announce"

	// MsgAttachRequest is sent by an exporting client to have the tower authorize
	// its attach to a named server. Server addresses are public, so the tower mints
	// a one-time token and gives it to both sides.
	MsgAttachRequest MessageType = "attach_request"
	// MsgAttachResponse returns the token the client must present to the server.
	MsgAttachResponse MessageType = "attach_response"
	// MsgAttachOffer tells a server to expect a client to attach with the given token.
	MsgAttachOffer MessageType = "attach_offer"

	// MsgForwardOffer is pushed by the tower to the server holding an exporting
	// client's session, telling it to expect a peer server to forward a consumer's
	// session in.
	MsgForwardOffer MessageType = "forward_offer"

	// MsgAttach is sent by an exporting client once it holds a session to a server,
	// so the tower knows where to broker its consumers.
	MsgAttach        MessageType = "attach"
	MsgDrainRequest  MessageType = "drain_request"
	MsgDrainResponse MessageType = "drain_response"
	MsgServerEvict   MessageType = "server_evict"

	// MsgRelayCut is pushed by the tower to every server when exporting clients may no
	// longer use the relayed path, such as an owner whose relay budget ran out. The
	// server closes their relayed streams and forgets their tickets. A server from
	// before it ignores it. Never answered.
	MsgRelayCut MessageType = "relay_cut"

	// MsgTrafficReport is sent by a server with the bytes it relayed per session
	// since its last report, as deltas, and by an exporting client with the bytes it
	// served peer to peer. Answered with MsgTrafficReportAck. Which path a report is
	// for comes from the sender's role, never from the report.
	MsgTrafficReport    MessageType = "traffic_report"
	MsgTrafficReportAck MessageType = "traffic_report_ack"

	// MsgSignal carries a transport's connection-setup message (WebRTC SDP and ICE
	// candidates) between two agents. The tower routes it by agent id and transport
	// name without reading the payload.
	MsgSignal MessageType = "signal"

	// MsgError carries a failure for a correlated request.
	MsgError MessageType = "error"
)

// Envelope frames every RPC message. ID correlates requests with responses.
type Envelope struct {
	Type    MessageType     `json:"type"`
	ID      string          `json:"id,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// HelloPayload identifies a freshly opened RPC socket and states what the agent
// can do.
type HelloPayload struct {
	Role            Role   `json:"role"`
	ID              string `json:"id"`
	ProtocolVersion int    `json:"protocol_version"`
	// Endpoints are how this agent can be reached, one per open transport. Only a
	// server sets it.
	Endpoints []Endpoint `json:"endpoints,omitempty"`
	// Transports are the transports this agent can dial, best first. The tower
	// intersects them with the far side's endpoints.
	Transports []string `json:"transports,omitempty"`
	// PeerToPeer reports that this agent answers WebRTC offers, so the tower may
	// broker a "direct" session to it. Dialing WebRTC (Transports) does not imply it.
	PeerToPeer bool `json:"peer_to_peer,omitempty"`
	// Datagrams reports that this agent can serve and consume "udp" tunnels. The tower
	// refuses those to an agent from before them, which would treat one as TCP.
	Datagrams bool `json:"datagrams,omitempty"`
}

type HelloAckPayload struct {
	ProtocolVersion int `json:"protocol_version"`
}

// Endpoint is one advertised way to reach a server's tunnel listener. Address
// is opaque to all but the named transport: a ws:// URL for websocket,
// host:port for TCP, a signaling id for WebRTC. The tower relays it verbatim.
type Endpoint struct {
	Transport string `json:"transport"`
	Address   string `json:"address"`
	// Audience, when set, is the only role the tower hands this endpoint to. Empty
	// is everyone.
	Audience Role `json:"audience,omitempty"`
}

// UsableBy reports whether an agent of the given role may use this endpoint.
func (e Endpoint) UsableBy(role Role) bool { return e.Audience == "" || e.Audience == role }

// AnnouncePayload replaces a server's advertised endpoints. A transport that
// stopped listening is dropped by leaving it out.
type AnnouncePayload struct {
	Endpoints []Endpoint `json:"endpoints"`
	// PeerURL is where other servers reach this one directly, e.g.
	// ws://<pod ip>:7100/data. Never given to clients.
	PeerURL string `json:"peer_url,omitempty"`
	// AllowIngress is the server's ServerConfig.AllowIngress. Absent allows ingress.
	AllowIngress *bool `json:"allow_ingress,omitempty"`
}

// AttachPayload reports that an exporting client holds an open session to the
// named server and serves inbound streams on it.
type AttachPayload struct {
	ServerID string `json:"server_id"`
	// Tunnels are the tunnel ids the client serves on that session. This is
	// discovery only: streams are authorized by the tower's ticket.
	Tunnels []string `json:"tunnels,omitempty"`
}

// AttachRequestPayload asks the tower to authorize attaching to a server.
type AttachRequestPayload struct {
	ServerID string `json:"server_id"`
}

// AttachResponsePayload carries the one-time token to present to the server.
type AttachResponsePayload struct {
	ServerID string `json:"server_id"`
	// Token is the tower's proof to the server of this client's id.
	Token string `json:"token"`
}

// AttachOfferPayload tells a server to expect an exporting client to attach.
// The server matches the attach on Token and takes ClientID from here, never
// from the client.
type AttachOfferPayload struct {
	ClientID string `json:"client_id"`
	Token    string `json:"token"`
}

type DrainResponsePayload struct {
	EvictedClients int `json:"evicted_clients"`
}

type ServerEvictPayload struct {
	ServerID string `json:"server_id"`
	// Target is the server the tower wants this client on next, so clients evicted
	// together do not all pick the same one. Empty leaves the choice to the client.
	Target string `json:"target,omitempty"`
}

// BrokerRequestPayload is a consumer's request to reach a tunnel.
type BrokerRequestPayload struct {
	TunnelID string `json:"tunnel_id"`
	// ForceRelay refuses the peer-to-peer path. A consumer sets it after ICE
	// failed, since the tower cannot see that failure.
	ForceRelay bool `json:"force_relay,omitempty"`
}

// BrokerOfferPayload tells the serving side to expect an inbound session: a
// server for ModeRelayed, the exporting client for ModeDirect.
type BrokerOfferPayload struct {
	SessionID string `json:"session_id"`
	TunnelID  string `json:"tunnel_id"`
	// Transport is the transport the consumer will arrive over.
	Transport string     `json:"transport"`
	Mode      TunnelMode `json:"mode"`
	// Ticket is the one-time credential the consumer presents in its StreamHello.
	Ticket string `json:"ticket"`
	// ClientID is the exporting client whose held session the server opens a
	// stream on. Empty for a peer-to-peer offer.
	ClientID string `json:"client_id,omitempty"`
	// Forward, when set, tells the receiving server to forward the session to the
	// named peer, which holds the exporter's session. Absent means serve it directly.
	Forward *ForwardInstruction `json:"forward,omitempty"`
	// TrustOrigin lets the consumer's stream hello state the end user's SrcAddr and
	// DstAddr. The tower sets it only for a consumer with an administrative
	// credential, such as a front proxy. Otherwise the connection's address is used.
	TrustOrigin bool `json:"trust_origin,omitempty"`
	// ZeroRated marks a relayed session its owner is not billed for: a relay cut leaves
	// it open, and the server says so in its traffic records.
	ZeroRated bool `json:"zero_rated,omitempty"`
}

// ForwardInstruction tells the consumer's entry server which peer to forward
// the session to. The tower has already pushed that peer a matching
// MsgForwardOffer.
type ForwardInstruction struct {
	// ServerID is the peer server holding the exporting client's session.
	ServerID string `json:"server_id"`
	// Endpoint is how to reach that peer, on a transport the forwarding server can
	// dial. The address is opaque.
	Endpoint Endpoint `json:"endpoint"`
	// Token authorizes the forward. The peer checks it against its MsgForwardOffer.
	Token string `json:"token"`
}

// ForwardOfferPayload tells a server to expect a peer server to forward a
// consumer's session in. The server matches the forward on Token and takes
// FromServerID and ClientID from here, never from the peer.
type ForwardOfferPayload struct {
	FromServerID string `json:"from_server_id"`
	TunnelID     string `json:"tunnel_id"`
	// ClientID is the exporting client whose held session the server opens a
	// stream on.
	ClientID string `json:"client_id"`
	// Token is the one-time credential the forwarding server will present.
	Token string `json:"token"`
	// ZeroRated is as in BrokerOfferPayload.
	ZeroRated bool `json:"zero_rated,omitempty"`
}

// BrokerResponsePayload gives the consumer what it needs to connect.
type BrokerResponsePayload struct {
	SessionID string `json:"session_id"`
	TunnelID  string `json:"tunnel_id"`
	// Mode is how the bytes travel. For "relayed" Endpoint is a server's listener;
	// for "direct" it is the exporting client's WebRTC signaling id.
	Mode TunnelMode `json:"mode"`
	// Endpoint is the transport the tower chose and the address the far side
	// advertised, unmodified.
	Endpoint Endpoint `json:"endpoint"`
	// Fallbacks are the same server's other endpoints, in the consumer's preference
	// order, for when Endpoint is unreachable. The ticket is good on any of them.
	// Empty for a direct session.
	Fallbacks []Endpoint `json:"fallbacks,omitempty"`
	// Ticket is the one-time credential the consumer presents on the data connection.
	Ticket string `json:"ticket"`
	// Protocol is the tunnel's, so the consumer knows how to frame what it sends.
	Protocol TunnelProtocol `json:"protocol,omitempty"`
}

// RenewedPayload returns an ephemeral client's extended lease.
type RenewedPayload struct {
	Lease Lease `json:"lease"`
}

// AssignmentPayload carries a client's full tunnel assignment, targets
// included. The client replaces what it serves with it.
type AssignmentPayload struct {
	Tunnels []TunnelAssignment `json:"tunnels"`
}

// SignalPayload is one transport-specific setup message relayed between agents.
// The tower reads only the routing fields.
type SignalPayload struct {
	// Transport names the transport the receiving agent hands this to.
	Transport string `json:"transport"`
	// To is the agent id to deliver this to.
	To string `json:"to,omitempty"`
	// From is set by the tower to the sending agent's id. A sender's own value is
	// overwritten, so receivers can trust it.
	From string `json:"from,omitempty"`
	// FromRole is set by the tower to the sending agent's role, like From.
	FromRole Role `json:"from_role,omitempty"`
	// SessionID ties the exchange to its brokered session, so concurrent
	// connections between the same pair do not interleave.
	SessionID string `json:"session_id"`
	// Data is the transport's own payload. The tower does not read it.
	Data json.RawMessage `json:"data"`
}

// ErrorPayload describes a failure correlated to a request ID.
type ErrorPayload struct {
	Message string `json:"message"`
}

// TrafficReportServerOnly is how a tower from before clients reported traffic refuses
// a client's report. Released towers say exactly this, so a client can tell "never"
// from "not now".
const TrafficReportServerOnly = "only a server may report traffic"

// TrafficLeg says which client-facing segment of a relayed session a server
// carried. Each session has one consumer-side and one exporter-side record per
// window ("both" counts as each), meshed or not.
type TrafficLeg string

const (
	// TrafficLegConsumer is the server the consumer dialed in a meshed session.
	TrafficLegConsumer TrafficLeg = "consumer"
	// TrafficLegExporter is the server holding the exporter's session in a meshed one.
	TrafficLegExporter TrafficLeg = "exporter"
	// TrafficLegBoth is a server carrying the session end to end.
	TrafficLegBoth TrafficLeg = "both"
)

// TrafficRecord is the bytes one server relayed for one session and leg over a
// report window, or the bytes one exporting client served peer to peer for one
// session, which has no leg. Counts are deltas since the previous report.
type TrafficRecord struct {
	SessionID string     `json:"session_id"`
	TunnelID  string     `json:"tunnel_id"`
	Leg       TrafficLeg `json:"leg"`
	// BytesUp flowed consumer -> exporter; BytesDown flowed exporter -> consumer.
	BytesUp   uint64 `json:"bytes_up"`
	BytesDown uint64 `json:"bytes_down"`
	// StreamsOpened and StreamsClosed count streams that began and ended within
	// the window.
	StreamsOpened uint32 `json:"streams_opened"`
	StreamsClosed uint32 `json:"streams_closed"`
	// SrcIP/SrcPort are where the consumer connected from, DstIP/DstPort the server
	// address it reached; Protocol is "tcp" or "udp" (WebRTC). Set only on the
	// consumer's segment ("consumer" or "both").
	SrcIP    string `json:"src_ip,omitempty"`
	SrcPort  uint16 `json:"src_port,omitempty"`
	DstIP    string `json:"dst_ip,omitempty"`
	DstPort  uint16 `json:"dst_port,omitempty"`
	Protocol string `json:"protocol,omitempty"`
	// StreamsDenied counts consumer streams this server refused, and DenyReason
	// says why.
	StreamsDenied uint32 `json:"streams_denied,omitempty"`
	DenyReason    string `json:"deny_reason,omitempty"`
	// ZeroRated repeats what the tower's offer said, for a tower that has since
	// forgotten the session.
	ZeroRated bool `json:"zero_rated,omitempty"`
}

// TrafficReportPayload carries a server's relayed traffic for one report
// window. A resent report reuses its Seq, so the tower can drop duplicates.
type TrafficReportPayload struct {
	Seq         uint64          `json:"seq"`
	WindowStart time.Time       `json:"window_start"`
	WindowEnd   time.Time       `json:"window_end"`
	Records     []TrafficRecord `json:"records"`
}

// TrafficReportAckPayload acknowledges a traffic report. The server may then
// discard its records.
type TrafficReportAckPayload struct {
	Seq uint64 `json:"seq"`
}

// RelayCutPayload names the exporting clients whose relayed sessions a server must cut. Zero-rated
// sessions stay open.
type RelayCutPayload struct {
	ClientIDs []string `json:"client_ids"`
}
