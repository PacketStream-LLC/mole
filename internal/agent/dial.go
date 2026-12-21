package agent

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"

	"github.com/PacketStream-LLC/mole/internal/logs"
	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/towerclient"
	"github.com/PacketStream-LLC/mole/internal/transport"
)

// Dial opens a tunnel. A UDP tunnel's connection is a *transport.DatagramConn, whose reads
// and writes are one datagram each.
func (a *Agent) Dial(ctx context.Context, tunnelID string) (net.Conn, error) {
	return a.DialFrom(ctx, tunnelID, netip.AddrPort{}, netip.AddrPort{})
}

// DialFrom dials a tunnel on behalf of an end user: src is where the user connected
// from and dst the address it reached, as a front proxy saw them. They replace this
// agent's own address in traffic statistics and the PROXY protocol header, but only
// when this agent signed in with an administrative credential. Zero values name no one.
func (a *Agent) DialFrom(ctx context.Context, tunnelID string, src, dst netip.AddrPort) (net.Conn, error) {
	return a.dial(ctx, tunnelID, dialOrigin{src: src, dst: dst})
}

// ErrNotUDP is the answer to a dial for datagrams of a tunnel that carries TCP.
var ErrNotUDP = errors.New("it is a TCP tunnel, which cannot carry datagrams")

// DialPacketFrom is DialFrom for datagrams: it fails with ErrNotUDP for a TCP tunnel, as
// soon as the tower says what the tunnel carries and before anything reaches its target.
func (a *Agent) DialPacketFrom(ctx context.Context, tunnelID string, src, dst netip.AddrPort) (net.Conn, error) {
	return a.dial(ctx, tunnelID, dialOrigin{src: src, dst: dst, packet: true})
}

func (a *Agent) dial(ctx context.Context, tunnelID string, o dialOrigin) (net.Conn, error) {
	if cached, ok := a.brokers.reusable(tunnelID); ok {
		conn, err := a.connect(ctx, &cached, o)
		if err == nil || errors.Is(err, ErrNotUDP) {
			return conn, err
		}
		a.brokers.forget(tunnelID, cached.Ticket)
		if ctx.Err() != nil {
			return nil, err
		}
		logs.Debugf("tunnel %s: reused session %s no longer carries streams, brokering again: %v",
			tunnelID, cached.SessionID, err)
	}

	resp, err := a.broker(ctx, tunnelID, false)
	if err != nil {
		return nil, err
	}
	logs.Debugf("tunnel %s: tower brokered %s over %s to %s",
		tunnelID, resp.Mode, resp.Endpoint.Transport, resp.Endpoint.Address)

	conn, err := a.connect(ctx, &resp, o)
	if err == nil {
		a.brokers.remember(tunnelID, resp)
		return conn, nil
	}
	logs.Debugf("tunnel %s: dialing %s over %s failed: %v",
		tunnelID, resp.Endpoint.Address, resp.Endpoint.Transport, err)
	if resp.Mode != protocol.ModeDirect || errors.Is(err, ErrNotUDP) {
		return nil, err
	}

	relayed, rerr := a.broker(ctx, tunnelID, true)
	if rerr != nil {
		return nil, fmt.Errorf("peer-to-peer failed (%w) and no server was available: %v", err, rerr)
	}
	conn, rerr = a.connect(ctx, &relayed, o)
	if rerr != nil {
		return nil, fmt.Errorf("peer-to-peer failed (%w) and so did the server: %v", err, rerr)
	}
	a.brokers.remember(tunnelID, relayed)
	return conn, nil
}

func (a *Agent) broker(ctx context.Context, tunnelID string, forceRelay bool) (protocol.BrokerResponsePayload, error) {
	resp, err := a.brokers.shared(ctx, tunnelID, forceRelay, func(ctx context.Context) (protocol.BrokerResponsePayload, error) {
		return Request[protocol.BrokerResponsePayload](ctx, a, protocol.MsgBrokerRequest,
			protocol.BrokerRequestPayload{TunnelID: tunnelID, ForceRelay: forceRelay})
	})
	var rejected *towerclient.RejectedError
	if errors.As(err, &rejected) {
		return resp, fmt.Errorf("broker denied: %s", rejected.Message)
	}
	if err != nil {
		return resp, fmt.Errorf("broker request: %w", err)
	}
	return resp, nil
}

// dialOrigin is the end user a stream is opened for, when a front proxy names one, and
// whether the caller sends datagrams.
type dialOrigin struct {
	src, dst netip.AddrPort
	packet   bool
}

func (o dialOrigin) addr(ap netip.AddrPort) string {
	if !ap.IsValid() {
		return ""
	}
	return ap.String()
}

// connect opens a stream on the brokered session, over the endpoint the tower chose or,
// if that one cannot be reached from here, over each fallback in turn. On success resp
// names the endpoint that worked, so a reused session goes straight to it.
func (a *Agent) connect(ctx context.Context, resp *protocol.BrokerResponsePayload, o dialOrigin) (net.Conn, error) {
	if o.packet && resp.Protocol != protocol.ProtocolUDP {
		return nil, ErrNotUDP
	}
	conn, err := a.connectVia(ctx, resp.Endpoint, *resp, o)
	for _, ep := range resp.Fallbacks {
		if err == nil || ctx.Err() != nil {
			break
		}
		logs.Debugf("tunnel %s: %s to %s failed, falling back to %s: %v",
			resp.TunnelID, resp.Endpoint.Transport, resp.Endpoint.Address, ep.Transport, err)
		conn, err = a.connectVia(ctx, ep, *resp, o)
		if err == nil {
			resp.Endpoint = ep
		}
	}
	return conn, err
}

func (a *Agent) connectVia(ctx context.Context, ep protocol.Endpoint, resp protocol.BrokerResponsePayload, o dialOrigin) (net.Conn, error) {
	sess, err := a.pool.Get(ctx, ep, transport.DialConfig{
		Signaler:   a.signaler,
		ICEServers: a.cfg.ICEServers,
	})
	if err != nil {
		return nil, fmt.Errorf("connect %s: %w", ep.Transport, err)
	}

	stream, err := sess.Open(ctx)
	if err != nil {
		if ctx.Err() == nil {
			a.pool.Drop(ep)
		}
		return nil, fmt.Errorf("open stream: %w", err)
	}
	hello := protocol.StreamHello{
		SessionID: resp.SessionID, TunnelID: resp.TunnelID, Ticket: resp.Ticket,
		SrcAddr: o.addr(o.src), DstAddr: o.addr(o.dst),
	}
	conn := stream
	if resp.Protocol == protocol.ProtocolUDP {
		dc := transport.NewDatagramConn(stream)
		// A server relays only the stream, so the lossy channel is for a peer.
		if resp.Mode == protocol.ModeDirect {
			hello.DatagramFlow = dc.OpenFlow(sess)
		}
		conn = dc
	}
	if err := transport.WriteStreamHello(stream, hello); err != nil {
		_ = conn.Close()
		return nil, err
	}
	ack, err := transport.ReadStreamHelloAck(stream)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if !ack.OK {
		_ = conn.Close()
		return nil, fmt.Errorf("stream rejected: %s", ack.Error)
	}
	return conn, nil
}
