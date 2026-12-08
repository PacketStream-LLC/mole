// Package transport carries tunnel traffic between two agents. An agent
// advertises an Endpoint per open transport and the tower relays it to the
// peer that dials it. An Endpoint's Address is opaque outside its transport.
package transport

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
)

// Session is a multiplexed connection between two agents. Each tunnel stream
// is an independent net.Conn.
type Session interface {
	Open(ctx context.Context) (net.Conn, error)
	Accept() (net.Conn, error)
	// Close tears down the session and all its streams.
	Close() error
}

// Endpoint is one advertised way to reach an agent's tunnel connection.
type Endpoint struct {
	// Transport names the implementation that produced this endpoint and must
	// dial it.
	Transport string `json:"transport"`
	// Address is whatever that transport needs to connect: a ws:// URL, a
	// host:port, a signaling id. Nothing outside the transport parses it.
	Address string `json:"address"`
}

// Signaler exchanges a transport's connection-setup messages with a peer
// through the tower. WebRTC needs it to trade SDP and ICE candidates before any
// direct path exists. It is an interface so this package does not depend on the
// tower protocol.
type Signaler interface {
	// AgentID is this agent's own id, which is how a peer addresses it.
	AgentID() string
	// Send delivers data to the named peer for a given session.
	Send(ctx context.Context, to, sessionID string, data []byte) error
	// Recv returns the inbound messages for a session and a function to release
	// it. Scoping by session keeps concurrent handshakes with one peer apart.
	Recv(peer, sessionID string) (<-chan SignalMessage, func(), error)
}

var ErrSignalSubscribed = errors.New("transport: signaling session is already subscribed")

// SignalMessage is one inbound setup message.
type SignalMessage struct {
	// From is the peer's agent id, as asserted by the tower rather than the sender.
	From string
	// FromRole is the peer's role ("server", "client"), also asserted by the
	// tower. See ListenConfig.ICEBindByRole.
	FromRole string
	Session  string
	Data     []byte
}

// ListenConfig parameterizes binding a tunnel listener.
type ListenConfig struct {
	// Signaler lets a transport exchange setup messages with peers. A transport
	// that needs one and gets none declines to listen.
	Signaler Signaler
	// Bind is the local address to bind. Empty binds loopback on an ephemeral port.
	Bind             string
	AdvertiseAddress string
	// HTTPHandlers are extra HTTP paths served next to the data path by a
	// transport that speaks HTTP (websocket), such as a health check.
	HTTPHandlers map[string]http.Handler
	// DataRouter sees every request for the websocket data path before the upgrade
	// and reports whether it handled it. A server uses it to pass on a connection
	// meant for another server behind the same public URL.
	DataRouter func(http.ResponseWriter, *http.Request) bool
	// PublicIP is the routable host or IP peers reach this agent at: a bare host,
	// no port, scheme or path. Behind NAT or in a container it cannot be
	// discovered and must be stated. May be empty when Bind names a routable
	// address. WebRTC ignores it.
	PublicIP string
	// ICEServers are STUN/TURN URLs for transports that traverse NAT. Empty uses a
	// public STUN server.
	ICEServers []string
	// ICEBind restricts the local addresses ICE gathers candidates on to these
	// IPs. Empty gathers on every address. Each must be assigned to this host, or
	// the listener refuses to open.
	ICEBind []string
	// ICEBindByRole replaces ICEBind for a peer of the given role
	// (SignalMessage.FromRole). An absent role uses ICEBind; one mapped to an empty
	// list gathers on every address.
	ICEBindByRole map[string][]string
	// ProxyProtocol says the listener sits behind an L4 load balancer that
	// prefixes every connection with a PROXY protocol header. The header is then
	// required. tcp and websocket only.
	ProxyProtocol bool
	// TrustedProxies are the HTTP proxies in front of a websocket listener whose
	// forwarding header is believed. Empty believes no one.
	TrustedProxies []netip.Prefix
	// ProxyHeader is the header those proxies name the client in. Empty is
	// X-Forwarded-For.
	ProxyHeader string
	// AcceptRoles are the only peer roles (SignalMessage.FromRole) whose offers
	// are answered. Nil answers everyone.
	AcceptRoles []string
}

// Listener accepts inbound tunnel sessions and knows how to be reached.
type Listener interface {
	Accept() (Session, error)
	// Endpoint is what peers are told to dial. The transport builds it.
	Endpoint() Endpoint
	Close() error
}

// DialConfig parameterizes dialing a peer's advertised endpoint.
type DialConfig struct {
	// Address is the peer's advertised Endpoint address, passed through verbatim.
	Address    string
	Signaler   Signaler
	ICEServers []string
	// ICEBind: see ListenConfig.ICEBind.
	ICEBind []string
}

// Transport is one wire protocol for tunnel traffic. It both listens and
// dials, so the two halves cannot disagree about the address format.
type Transport interface {
	// Name is the wire identifier carried in an Endpoint and in broker signaling.
	Name() string
	Listen(cfg ListenConfig) (Listener, error)
	// Dial connects to an address produced by this transport's Listener.
	Dial(ctx context.Context, cfg DialConfig) (Session, error)
}
