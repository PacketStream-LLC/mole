// Package molesdk is the public Go SDK for connecting to mole tunnels. A program
// signs in (as a client or a server), then calls Dial to obtain a net.Conn to a
// tunnel it can reach. The tower brokers the connection but never carries bytes.
//
// A consumer always DIALS OUT: Dial connects to a server, or -- for a tunnel in
// "direct" mode where both peers can speak WebRTC -- negotiates a peer-to-peer path
// straight to the exporting client, falling back to a server when that path will not
// come up.
//
// Reach follows the role: a client reaches tunnels its credential's owner OWNS; a
// server reaches ALL tunnels across every owner.
package molesdk

import (
	"context"
	"net"
	"net/netip"

	"github.com/PacketStream-LLC/mole/internal/agent"
	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/towerclient"
	"github.com/PacketStream-LLC/mole/pkg/auth"
)

type Role string

const (
	RoleClient Role = Role(protocol.RoleClient)
	RoleServer Role = Role(protocol.RoleServer)
)

type Mode string

const (
	ModeDirect  Mode = Mode(protocol.ModeDirect)
	ModeRelayed Mode = Mode(protocol.ModeRelayed)
)

var ErrUnsupportedProtocol = towerclient.ErrUnsupportedProtocol

type Options struct {
	TowerURL       string
	Token          string
	Authorize      auth.AuthorizeHook
	Name           string
	StateFile      string
	Role           Role
	DialTransports []string
	ICEServers     []string
}

type Tunnel struct {
	ID       string
	Name     string
	ClientID string
	Mode     Mode
}

type Client struct {
	agent *agent.Agent
}

func Connect(ctx context.Context, opts Options) (*Client, error) {
	authorize := opts.Authorize
	if authorize == nil {
		authorize = auth.BearerAuthorizer(opts.Token)
	}
	a, err := agent.Register(ctx, agent.Config{
		TowerURL:   opts.TowerURL,
		Authorize:  authorize,
		Role:       protocol.Role(opts.Role),
		Name:       opts.Name,
		StateFile:  opts.StateFile,
		ICEServers: opts.ICEServers,
	})
	if err != nil {
		return nil, err
	}
	if err := a.Open(ctx, towerclient.HelloInfo{Transports: opts.DialTransports}, nil); err != nil {
		return nil, err
	}
	return &Client{agent: a}, nil
}

func (c *Client) ID() string { return c.agent.ID() }

func (c *Client) Closed() <-chan struct{} { return c.agent.Closed() }

// ErrForgotten is returned by Rejoin when the tower no longer knows this client: it
// was deleted. Connect again for a new identity.
var ErrForgotten = agent.ErrForgotten

// Rejoin reopens the tower connection after Closed fired, under the same identity,
// retrying until the tower is back or ctx ends. Exports and open tunnel connections
// carry on across it. A caller that prefers a fresh client per connection can ignore
// it and Connect again instead.
func (c *Client) Rejoin(ctx context.Context) error { return c.agent.Reconnect(ctx) }

func (c *Client) ListTunnels(ctx context.Context, query string) ([]Tunnel, error) {
	infos, err := c.agent.ListTunnels(ctx, query)
	if err != nil {
		return nil, err
	}
	tunnels := make([]Tunnel, len(infos))
	for i, info := range infos {
		tunnels[i] = tunnelFrom(info)
	}
	return tunnels, nil
}

func (c *Client) GetTunnel(ctx context.Context, tunnelID string) (Tunnel, error) {
	info, err := c.agent.REST().GetTunnel(ctx, tunnelID)
	if err != nil {
		return Tunnel{}, err
	}
	return tunnelFrom(info), nil
}

func (c *Client) Dial(ctx context.Context, tunnelID string) (net.Conn, error) {
	return c.agent.Dial(ctx, tunnelID)
}

// DialFrom dials a tunnel on behalf of an end user, for a front proxy
// that accepted the user's connection itself. src is where the user
// connected from and dst the address it reached; the mole side records them in traffic
// statistics and sends them in the tunnel's PROXY protocol header, in place of this
// client's own address.
//
// They are believed only when this client signed in with an administrative
// credential. Any other client's are ignored, so an ordinary consumer cannot pose as
// someone else.
func (c *Client) DialFrom(ctx context.Context, tunnelID string, src, dst netip.AddrPort) (net.Conn, error) {
	return c.agent.DialFrom(ctx, tunnelID, src, dst)
}

func (c *Client) Export(ctx context.Context, tunnelID string, ln net.Listener) *Exporter {
	return &Exporter{inner: c.agent.Export(ctx, tunnelID, ln)}
}

func (c *Client) Close() error { return c.agent.Close() }

type Exporter struct {
	inner *agent.Exporter
}

func (e *Exporter) Close() error { return e.inner.Close() }

func tunnelFrom(info protocol.TunnelInfo) Tunnel {
	return Tunnel{ID: info.ID, Name: info.Name, ClientID: info.ClientID, Mode: Mode(info.Mode)}
}
