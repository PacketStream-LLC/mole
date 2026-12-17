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

// Attach retry backoff. The first retries are fast because the usual failure is
// starting before the server finished registering. It then backs off so a client
// running against a tower with no server does not spin.
const (
	attachRetryMin = 100 * time.Millisecond
	attachRetryMax = 5 * time.Second
)

// serveServer keeps this client's outbound session to a server and serves the streams
// the server opens back down it, until ctx ends. It reconnects forever, so a server
// restart or network blip does not unexport a tunnel.
func (c *Client) serveServer(ctx context.Context) {
	backoff := attachRetryMin
	for {
		// Only a session that could not be established backs off. A held session that dropped
		// reconnects at once, so a server restart does not leave a tunnel down for minutes.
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
// client's tunnels, and serves streams until the session drops. It reports whether the
// attachment was ever established.
func (c *Client) attachOnce(ctx context.Context) bool {
	srv, err := c.rest.PickServer(ctx, c.takeMoveTo())
	if err != nil {
		logs.Debugf("no server to attach to: %v", err)
		return false
	}

	// The server's address is public, so it cannot take this client's word for its
	// identity. The tower vouches for it with a one-time token.
	token, err := c.requestAttach(ctx, srv.ID)
	if err != nil {
		logs.Debugf("tower refused attaching to server %s: %v", srv.ID, err)
		return false
	}

	sess, _, err := c.dialServer(ctx, srv)
	if err != nil {
		logs.Debugf("dial server %s: %v", srv.ID, err)
		return false
	}
	// The server keys the held session by the client id the tower gave it.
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

	// Until this lands the client is connected but not brokerable.
	if err := c.attach(srv.ID); err != nil {
		logs.Debugf("report attachment to server %s: %v", srv.ID, err)
		c.clearAttachedSession(sess)
		_ = sess.Close()
		return false
	}
	c.attachSeq.Add(1)
	logs.Debugf("attached to server %s", srv.ID)

	// Streams are counted so an evicted session knows when nothing flows through it.
	counted := &countingSession{Session: sess}
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = c.serveSession(ctx, counted, true)
	}()

	select {
	case <-served:
		// The session dropped.
		c.clearAttachedSession(sess)
		_ = sess.Close()
		_ = c.attach("")
	case <-detach:
		logs.Debugf("moving off server %s", srv.ID)
		// Evicted: return so the caller attaches elsewhere straight away, and keep serving
		// this session meanwhile. The tower is not told we detached, because until the new
		// attachment replaces it the old server is where our tunnels are brokered to.
		c.clearAttachedSession(sess)
		go c.releaseEvicted(counted, served, c.attachSeq.Load())
	}
	return true
}

// evictedLinger caps how long an evicted session is kept for streams still in it.
const evictedLinger = 60 * time.Second

// releaseEvicted closes an evicted session once the tower has confirmed a newer
// attachment and no stream is left in it. A server in maintenance never closes the
// session itself, so consumers that cached the old path would keep using it.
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
// dial, in this client's preference order.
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
			// Signaling is passed because a WebRTC server is reached by signaling, not by address.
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
// presenting the tower-issued token.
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
// ctx ends. relayed is true on the server session, where the server validated the
// ticket, and false on a peer-to-peer session, where this client must.
func (c *Client) serveSession(ctx context.Context, sess transport.Session, relayed bool) error {
	// Close the session when the context ends so the blocking Accept below returns.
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
		go c.serveStream(sess, stream, relayed)
	}
}

func (c *Client) serveStream(sess transport.Session, stream net.Conn, relayed bool) {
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
	network := "tcp"
	if c.isUDP(hello.TunnelID) {
		network = "udp"
	}
	local, err := dialLocal(network, target)
	if err != nil {
		_ = transport.WriteStreamHelloAck(stream, protocol.StreamHelloAck{OK: false, Error: "dial local failed"})
		return
	}
	defer local.Close()

	// The header is written before the consumer is told the stream is open, so a failure
	// here is a refusal.
	if version := c.proxyProtocolFor(hello.TunnelID); network == "tcp" && version != protocol.ProxyProtocolNone {
		src, dst := streamOrigin(stream, hello, relayed, !relayed && c.ticketTrustsOrigin(hello.Ticket))
		if err := sendProxyHeader(local, version, src, dst); err != nil {
			_ = transport.WriteStreamHelloAck(stream, protocol.StreamHelloAck{OK: false, Error: "send PROXY protocol header failed"})
			return
		}
	}

	// The flow is joined before the consumer is told it may send on it.
	served := stream
	if network == "udp" {
		dc := transport.NewDatagramConn(stream)
		dc.JoinFlow(sess, hello.DatagramFlow)
		defer dc.Close()
		served = dc
	}
	if err := transport.WriteStreamHelloAck(stream, protocol.StreamHelloAck{OK: true}); err != nil {
		return
	}
	st := &c.direct
	var reported *p2pSession
	if relayed {
		st = &c.relayed
	} else if c.p2pTraffic != nil {
		// The session is the one the tower brokered, not whatever the consumer's hello says.
		reported = c.p2pTraffic.begin(c.ticketSession(hello.Ticket), hello.TunnelID)
		defer c.p2pTraffic.end(reported)
	}
	st.streams.Add(1)
	st.open.Add(1)
	defer st.open.Add(-1)
	pipe(served, local, st, reported)
}

// pathCounters counts the streams served over one path, as they flow.
type pathCounters struct {
	up, down, streams atomic.Uint64
	open              atomic.Int64
}

// PathStats is what this client served over one path since it started. Up is consumer to
// target, Down target to consumer.
type PathStats struct {
	Up      uint64 `json:"bytes_up"`
	Down    uint64 `json:"bytes_down"`
	Streams uint64 `json:"streams_opened"`
	Open    int64  `json:"streams_open"`
}

// Stats is what this client served itself, whether or not it reports the peer-to-peer
// part to the tower.
type Stats struct {
	Relayed PathStats `json:"relayed"`
	Direct  PathStats `json:"direct"`
}

// Stats reports what this client has served since it started.
func (c *Client) Stats() Stats {
	read := func(p *pathCounters) PathStats {
		return PathStats{Up: p.up.Load(), Down: p.down.Load(), Streams: p.streams.Load(), Open: p.open.Load()}
	}
	return Stats{Relayed: read(&c.relayed), Direct: read(&c.direct)}
}

// countingWriter adds what it wrote to this client's running total and, for a
// peer-to-peer stream that is reported to the tower, to its session.
type countingWriter struct {
	io.Writer
	n, session *atomic.Uint64
}

func (w countingWriter) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	w.n.Add(uint64(n))
	if w.session != nil {
		w.session.Add(uint64(n))
	}
	return n, err
}

// pipe copies between the consumer's stream and the local target until either ends.
// sess is nil for a stream that is not reported to the tower.
func pipe(stream, local net.Conn, st *pathCounters, sess *p2pSession) {
	var sessUp, sessDown *atomic.Uint64
	if sess != nil {
		sessUp, sessDown = &sess.up, &sess.down
	}
	copyAll := func(dst io.Writer, src io.Reader) { _, _ = io.Copy(dst, src) }
	if _, udp := stream.(*transport.DatagramConn); udp {
		copyAll = transport.CopyDatagrams
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		copyAll(countingWriter{stream, &st.down, sessDown}, local)
		_ = stream.SetDeadline(time.Now())
	}()
	go func() {
		defer wg.Done()
		copyAll(countingWriter{local, &st.up, sessUp}, stream)
		_ = local.SetDeadline(time.Now())
	}()
	wg.Wait()
}
