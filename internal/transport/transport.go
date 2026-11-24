// Package transport carries tunnel traffic between two agents.
//
// The tower is service discovery: it never carries bytes. An agent opens whichever
// transports it can, ADVERTISES an Endpoint for each one, and the tower hands those
// to a consumer that then dials one directly.
//
// The key rule is that an Endpoint's Address is OPAQUE above the transport that
// produced it. A websocket needs a URL with a path, a raw TCP socket needs only
// host:port, WebRTC needs signaling data and no address at all in the usual sense.
// So the listening half of a transport builds its own Address and the dialing half
// consumes it verbatim, with the tower relaying it untouched. Nothing between them
// parses it, which is what allows transports that look nothing alike to coexist.
package transport

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
)

// Session is a multiplexed, keepalive'd connection between two agents. Each
// logical tunnel stream is an independent net.Conn.
type Session interface {
	// Open initiates a new outbound stream.
	Open(ctx context.Context) (net.Conn, error)
	// Accept blocks for the next inbound stream.
	Accept() (net.Conn, error)
	// Close tears down the whole session and all its streams.
	Close() error
}

// Endpoint is one advertised way to reach an agent's tunnel connection.
//
// This is the unit of service discovery: an agent reports one per transport it has
// open, and a consumer picks whichever it also supports.
type Endpoint struct {
	// Transport names the implementation that produced this endpoint and must be
	// used to dial it.
	Transport string `json:"transport"`
	// Address is whatever that transport needs in order to connect, in whatever
	// form it chooses -- a ws:// URL, a host:port, a signaling identifier.
	//
	// It is deliberately a bare string, and deliberately never inspected outside
	// the transport: the moment another layer parses it, that layer has to be
	// taught about every transport, which is the coupling this avoids.
	Address string `json:"address"`
}

// Signaler exchanges a transport's connection-setup messages with a peer, through
// the tower.
//
// It exists because not every transport can be set up by dialing an address. WebRTC
// must trade SDP and ICE candidates with its peer BEFORE any direct path exists, and
// the only channel available at that point is the agent's tower connection. This
// interface is the seam: the transport says what to send and to whom, and something
// above it (the agent's RPC socket) does the carrying.
//
// Keeping it an interface rather than reaching for the RPC client directly is what
// keeps this package free of any dependency on the tower protocol, and makes the
// handshake testable with an in-memory implementation.
type Signaler interface {
	// AgentID is this agent's own id, which is how a peer addresses it.
	AgentID() string
	// Send delivers data to the named peer for a given session. data is opaque to
	// everything between here and the peer's transport.
	Send(ctx context.Context, to, sessionID string, data []byte) error
	// Recv returns the channel of inbound messages for a session, and a function to
	// release it. Scoping by session keeps concurrent handshakes with the same peer
	// from interleaving.
	Recv(peer, sessionID string) (<-chan SignalMessage, func(), error)
}

var ErrSignalSubscribed = errors.New("transport: signaling session is already subscribed")

// SignalMessage is one inbound setup message.
type SignalMessage struct {
	// From is the peer's agent id, as asserted by the tower rather than the sender.
	From string
	// FromRole is the kind of agent the peer is ("server", "client"), also asserted by
	// the tower. A listener uses it to pick how to meet the peer; see
	// ListenConfig.ICEBindByRole.
	FromRole string
	Session  string
	// Data is the transport's own payload.
	Data []byte
}

// ListenConfig parameterizes binding a tunnel listener.
type ListenConfig struct {
	// Signaler, when set, lets a transport exchange setup messages with peers. A
	// transport that needs one and does not get it declines to listen, which the
	// tunnel connection treats as "this transport is unavailable" and degrades past.
	Signaler Signaler
	// Bind is the local address to bind. Empty lets the transport choose a sane
	// default (loopback, ephemeral port).
	Bind             string
	AdvertiseAddress string
	// HTTPHandlers are extra HTTP paths served next to the data path by a transport
	// that speaks HTTP (websocket), such as a health check. Others ignore it.
	HTTPHandlers map[string]http.Handler
	// DataRouter, when set, sees every request for the websocket data path before it
	// is upgraded, and reports whether it handled the request itself. A server uses it
	// to hand a connection meant for another server sharing its public URL to that
	// server.
	DataRouter func(http.ResponseWriter, *http.Request) bool
	// PublicIP is the routable host or IP that peers should reach this agent at.
	//
	// It is a BARE HOST: no port, no scheme, no path. Those are not configuration --
	// the transport knows its own port from the bind, and the scheme and path are its
	// own wire details. This one value exists because it is the only part that is
	// genuinely undiscoverable from inside the process: behind NAT or in a container
	// the routable address is not on any local interface, so nothing the agent can
	// inspect will reveal it and it has to be stated.
	//
	// Empty is valid when Bind names a concrete, routable address, and for transports
	// that discover their own reachability (WebRTC does this with STUN, which is why
	// it ignores this field).
	PublicIP string
	// ICEServers are STUN/TURN URLs for transports that traverse NAT. Empty uses a
	// public STUN server; a TURN entry is what makes connections work when hole
	// punching fails entirely.
	ICEServers []string
	// ICEBind restricts the local addresses ICE gathers candidates on -- host, STUN
	// and TURN alike -- to these IPs. Empty gathers on every address. Each must be an
	// IP assigned to this host, or the listener refuses to open.
	ICEBind []string
	// ICEBindByRole replaces ICEBind for a peer of the given role (SignalMessage.FromRole).
	// A server meets other servers and clients on different networks, so it can
	// keep them apart. A role that is absent uses ICEBind; one that maps to an empty
	// list gathers on every address.
	ICEBindByRole map[string][]string
	// ProxyProtocol says the listener sits behind an L4 load balancer that prefixes
	// every connection with a PROXY protocol header. The header is then required, and
	// a connection reports the client it names. For the address-based transports
	// (tcp, websocket); WebRTC ignores it.
	ProxyProtocol bool
	// TrustedProxies are the HTTP proxies in front of a websocket listener whose
	// X-Forwarded-For is believed; a connection from one reports the client the header
	// names. Empty believes no one.
	TrustedProxies []netip.Prefix
	// ProxyHeader is the header those proxies name the client in; empty is
	// X-Forwarded-For.
	ProxyHeader string
	// AcceptRoles, when set, are the only peer roles (SignalMessage.FromRole) whose
	// offers are answered; the rest are ignored. Nil answers everyone.
	AcceptRoles []string
}

// Listener accepts inbound tunnel sessions and knows how to be reached.
type Listener interface {
	// Accept blocks for the next inbound session.
	Accept() (Session, error)
	// Endpoint is what peers should be told in order to reach this listener. The
	// transport builds it, including any wire detail (scheme, path, signaling) that
	// only it knows about.
	Endpoint() Endpoint
	// Close stops accepting and releases the bound address.
	Close() error
}

// DialConfig parameterizes dialing a peer's advertised endpoint.
type DialConfig struct {
	// Address is the peer's advertised address, passed through verbatim from the
	// Endpoint its transport produced.
	Address string
	// Signaler, when set, is how a transport reaches the peer for setup messages.
	Signaler Signaler
	// ICEServers are STUN/TURN URLs, for transports that traverse NAT.
	ICEServers []string
	// ICEBind restricts the local addresses ICE gathers candidates on; see
	// ListenConfig.ICEBind.
	ICEBind []string
}

// Transport is one concrete wire protocol for carrying tunnel traffic. It owns BOTH
// halves: it accepts sessions and it dials them, so the two can never disagree about
// a detail no one else can see.
type Transport interface {
	// Name is the wire identifier that travels in an Endpoint and in broker
	// signaling, so both peers resolve the same implementation.
	Name() string
	// Listen binds and starts accepting.
	Listen(cfg ListenConfig) (Listener, error)
	// Dial connects to an address produced by this same transport's Listener.
	Dial(ctx context.Context, cfg DialConfig) (Session, error)
}
