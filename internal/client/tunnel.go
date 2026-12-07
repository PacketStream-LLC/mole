package client

import (
	"context"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/PacketStream-LLC/mole/internal/logs"
	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/transport"
)

// Attach retry backoff. Until the attach lands the tunnel is unreachable, so the first
// retries are fast: the overwhelmingly common failure is simply starting before the
// server finished registering, which resolves in well under a second. It then backs off
// so a client left running against a tower with no server at all does not spin.
const (
	attachRetryMin = 100 * time.Millisecond
	attachRetryMax = 5 * time.Second
)

// serveServer maintains this client's outbound session to a server and serves the
// streams the server opens back down it, until ctx ends.
//
// This is the inversion. The client cannot accept an inbound connection -- behind NAT,
// in a container or on a laptop there is no port to accept on -- so instead it DIALS
// the server and holds the session. yamux is symmetric, so the server can open streams
// on a session it accepted just as easily as the dialer can, and this side simply
// Accepts them. The bytes still never touch the tower.
//
// It reconnects forever rather than returning an error: a server restart or a network
// blip should not permanently unexport a tunnel.
func (c *Client) serveServer(ctx context.Context) {
	backoff := attachRetryMin
	for {
		// attached distinguishes "the session was held and then dropped" from "it could
		// not be established". Only the latter should back off: a dropped session is an
		// expected reconnect, and making it wait longer each time would leave a tunnel
		// down for minutes after a server restart.
		if attached := c.attachOnce(ctx); attached {
			backoff = attachRetryMin
		} else if backoff *= 2; backoff > attachRetryMax {
			backoff = attachRetryMax
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
	}
}

// attachOnce dials the server the tower named, registers as the exporter of this
// client's tunnels, and serves streams until the session drops.
//
// It reports whether the attachment was ever established, which is what tells the
// caller apart a reconnect from a failure to connect at all.
func (c *Client) attachOnce(ctx context.Context) bool {
	srv, err := c.rest.PickServer(ctx, c.takeMoveTo())
	if err != nil {
		logs.Debugf("no server to attach to: %v", err)
		return false
	}

	// Have the tower authorize this attachment first. The server's address is public, so
	// it cannot take this client's word for its own identity -- the tower vouches for it
	// with a one-time token.
	token, err := c.requestAttach(ctx, srv.ID)
	if err != nil {
		logs.Debugf("tower refused attaching to server %s: %v", srv.ID, err)
		return false
	}

	// Dial whichever of the server's advertised transports this client can also
	// speak, in this client's preference order.
	sess, _, err := c.dialServer(ctx, srv)
	if err != nil {
		logs.Debugf("dial server %s: %v", srv.ID, err)
		return false
	}
	// Register as the exporter on the session's first stream. The server keys the held
	// session by the client id the TOWER gave it, which is what a brokered consumer is
	// matched to.
	if err := c.registerExport(ctx, sess, token); err != nil {
		logs.Debugf("register as exporter on server %s: %v", srv.ID, err)
		_ = sess.Close()
		return false
	}

	// Remember it before telling the tower, so a pushed assignment can re-announce the
	// tunnel list to the same server and an eviction answering the attach below finds
	// the session to move off.
	detach := make(chan struct{})
	c.setAttachedSession(srv.ID, sess, detach)

	// Tell the tower which server can now reach us. This is the client's substitute
	// for advertising an address: until it lands the client is connected but not
	// brokerable, which is accurate.
	if err := c.attach(srv.ID); err != nil {
		logs.Debugf("report attachment to server %s: %v", srv.ID, err)
		c.clearAttachedSession(sess)
		_ = sess.Close()
		return false
	}
	c.attachSeq.Add(1)
	logs.Debugf("attached to server %s", srv.ID)

	// Serve the streams the server opens back down the held session, which is the
	// mirror image of accepting connections on a listener we cannot have. Streams are
	// counted so an evicted session knows when nothing flows through it any more.
	counted := &countingSession{Session: sess}
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = c.serveSession(ctx, counted, true)
	}()

	select {
	case <-served:
		// The session dropped: nothing can reach us through it any more.
		c.clearAttachedSession(sess)
		_ = sess.Close()
		_ = c.attach("")
	case <-detach:
		logs.Debugf("moving off server %s", srv.ID)
		// Evicted: the server is draining or in maintenance. Make before break: return
		// so the caller attaches somewhere else straight away, and keep serving this
		// session meanwhile. The tower is NOT told we detached -- until the new
		// attachment replaces it, the old server is still where our tunnels are
		// brokered to.
		c.clearAttachedSession(sess)
		go c.releaseEvicted(counted, served, c.attachSeq.Load())
	}
	return true
}

// evictedLinger caps how long an evicted session is kept for streams still in it.
const evictedLinger = 60 * time.Second

// releaseEvicted closes an evicted session once it is no longer needed: the tower has
// confirmed a newer attachment (so nothing new is brokered to it) and no stream is left
// in it. A server in maintenance never closes the session itself, so without this the
// old path would stay usable -- and in use by consumers that cached it -- indefinitely.
func (c *Client) releaseEvicted(sess *countingSession, served <-chan struct{}, seqAtEviction uint64) {
	defer sess.Close()
	deadline := time.After(evictedLinger)
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-served:
			return
		case <-deadline:
			return
		case <-ticker.C:
			if c.attachSeq.Load() != seqAtEviction && sess.active.Load() == 0 {
				return
			}
		}
	}
}

// countingSession counts the inbound streams currently open on a session.
type countingSession struct {
	transport.Session
	active atomic.Int64
}

func (s *countingSession) Accept() (net.Conn, error) {
	conn, err := s.Session.Accept()
	if err != nil {
		return nil, err
	}
	s.active.Add(1)
	return &countedConn{Conn: conn, release: func() { s.active.Add(-1) }}, nil
}

type countedConn struct {
	net.Conn
	once    sync.Once
	release func()
}

func (c *countedConn) Close() error {
	c.once.Do(c.release)
	return c.Conn.Close()
}

// dialServer connects to the first of a server's advertised endpoints this client can
// dial, honouring this client's own preference order.
//
// A server may offer several transports and this client may not have all of them
// usable, so trying them in order is what makes the pairing work without the tower
// having to understand any of them.
func (c *Client) dialServer(ctx context.Context, srv protocol.DiscoveredServer) (transport.Session, protocol.Endpoint, error) {
	var errs []error
	for _, want := range transport.Available() {
		for _, ep := range srv.Endpoints {
			if ep.Transport != want {
				continue
			}
			t, err := transport.Get(ep.Transport)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			// The address is passed through untouched: only its own transport knows
			// its shape. Signaling is supplied because a server may advertise WebRTC,
			// which this client reaches by signaling rather than by address.
			sess, err := t.Dial(ctx, transport.DialConfig{
				Address:    ep.Address,
				Signaler:   c.agent.Signaler(),
				ICEServers: c.cfg.ICEServers,
			})
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", ep.Transport, err))
				continue
			}
			return sess, ep, nil
		}
	}
	if len(errs) == 0 {
		return nil, protocol.Endpoint{}, fmt.Errorf("server advertises no transport this client can dial")
	}
	return nil, protocol.Endpoint{}, fmt.Errorf("no usable transport: %v", errs)
}

// registerExport performs the attach handshake on a freshly dialed server session,
// presenting the tower-issued token that proves which client this is.
func (c *Client) registerExport(ctx context.Context, sess transport.Session, token string) error {
	stream, err := sess.Open(ctx)
	if err != nil {
		return err
	}
	defer stream.Close()

	hello := protocol.StreamHello{
		Kind:        protocol.StreamKindAttach,
		AttachToken: token,
	}
	if err := transport.WriteStreamHello(stream, hello); err != nil {
		return err
	}
	ack, err := transport.ReadStreamHelloAck(stream)
	if err != nil {
		return err
	}
	if !ack.OK {
		return fmt.Errorf("server rejected the attachment: %s", ack.Error)
	}
	return nil
}

// serveSession serves streams the far side opens on a held session, until it drops or
// ctx ends.
//
// relayed says who authorized the stream, which differs by path and cannot be inferred
// from the stream itself:
//
//   - On the held SERVER session the tower pushed its offer to the server, so the server
//     is what validated the ticket. This client never saw it and could not check it
//     even in principle.
//   - On a peer-to-peer session the tower pushed the offer HERE, so this client holds
//     the ticket and must validate it itself.
func (c *Client) serveSession(ctx context.Context, sess transport.Session, relayed bool) error {
	// Close the session when the context ends so the blocking Accept below returns
	// rather than outliving the client.
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = sess.Close()
		case <-done:
		}
	}()

	for {
		stream, err := sess.Accept()
		if err != nil {
			return err
		}
		go c.serveStream(stream, relayed)
	}
}

// serveStream validates the stream hello and pipes bytes to the local target.
func (c *Client) serveStream(stream net.Conn, relayed bool) {
	defer stream.Close()

	hello, err := transport.ReadStreamHello(stream)
	if err != nil {
		return
	}
	target, ok := c.authorizeStream(hello, relayed)
	if !ok {
		_ = transport.WriteStreamHelloAck(stream, protocol.StreamHelloAck{OK: false, Error: "invalid ticket"})
		return
	}
	local, err := dialLocal(target)
	if err != nil {
		_ = transport.WriteStreamHelloAck(stream, protocol.StreamHelloAck{OK: false, Error: "dial local failed"})
		return
	}
	defer local.Close()

	// The header goes before anything else on the connection, and before the
	// consumer is told the stream is open, so a failure here is a refusal rather than a
	// session whose target sees garbage.
	if version := c.proxyProtocolFor(hello.TunnelID); version != protocol.ProxyProtocolNone {
		src, dst := streamOrigin(stream, hello, relayed, !relayed && c.ticketTrustsOrigin(hello.Ticket))
		if err := sendProxyHeader(local, version, src, dst); err != nil {
			_ = transport.WriteStreamHelloAck(stream, protocol.StreamHelloAck{OK: false, Error: "send PROXY protocol header failed"})
			return
		}
	}

	if err := transport.WriteStreamHelloAck(stream, protocol.StreamHelloAck{OK: true}); err != nil {
		return
	}
	pipe(stream, local)
}

// pipe copies bytes bidirectionally between two connections until either side
// closes.
func pipe(a, b net.Conn) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(a, b)
		_ = a.SetDeadline(time.Now())
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(b, a)
		_ = b.SetDeadline(time.Now())
	}()
	wg.Wait()
}
