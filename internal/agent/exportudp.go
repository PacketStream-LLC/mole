package agent

import (
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/PacketStream-LLC/mole/internal/logs"
	"github.com/PacketStream-LLC/mole/internal/transport"
)

// UDP has no connections, so a sender's address stands for one: each gets a flow of its
// own through the tunnel, and the answers go back to that address.
const (
	// flowQueue is how many datagrams of a new sender wait for the tunnel to open.
	flowQueue = 64
	// maxFlows bounds what a spoofed or scanning sender can open.
	maxFlows = 4096
	// flowRetry keeps a sender whose tunnel would not open from asking the tower again
	// with every datagram.
	flowRetry = 2 * time.Second
)

// FlowIdle is how long a flow lasts with nothing sent either way. It is longer than the
// keepalives that keep UDP protocols through NATs. A var so tests can shorten it.
var FlowIdle = 2 * time.Minute

// PacketExporter serves a local UDP socket and forwards each sender's datagrams to a UDP
// tunnel.
type PacketExporter struct {
	agent    *Agent
	tunnelID string
	pc       net.PacketConn
	idle     time.Duration

	mu    sync.Mutex
	flows map[string]*udpFlow
}

type udpFlow struct {
	addr net.Addr
	out  chan []byte
	// sent is when the sender last sent, in Unix nanoseconds.
	sent atomic.Int64
}

// ExportPacket starts forwarding datagrams received on pc to the given UDP tunnel. It runs
// until pc is closed or ctx is cancelled.
func (a *Agent) ExportPacket(ctx context.Context, tunnelID string, pc net.PacketConn) *PacketExporter {
	e := &PacketExporter{agent: a, tunnelID: tunnelID, pc: pc, idle: FlowIdle, flows: make(map[string]*udpFlow)}
	go e.serve(ctx)
	return e
}

func (e *PacketExporter) serve(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel() // ends the flows
	go func() {
		<-ctx.Done()
		_ = e.pc.Close()
	}()
	logs.Debugf("exporting UDP tunnel %s on %s", e.tunnelID, e.pc.LocalAddr())
	// Over IPv6 a datagram can be longer than a tunnel carries, and Windows fails the read of
	// one longer than the buffer.
	buf := make([]byte, 65535)
	for {
		n, addr, err := e.pc.ReadFrom(buf)
		if err != nil {
			if ctx.Err() == nil && !errors.Is(err, net.ErrClosed) {
				logs.Errorf("tunnel %s: stopped receiving on %s: %v", e.tunnelID, e.pc.LocalAddr(), err)
			}
			return
		}
		if n > transport.MaxDatagram {
			continue
		}
		f := e.flow(ctx, addr)
		if f == nil {
			continue
		}
		f.sent.Store(time.Now().UnixNano())
		select {
		case f.out <- append([]byte(nil), buf[:n]...):
		default: // the tunnel does not keep up
		}
	}
}

// flow returns the sender's flow, opening one for a new sender. Nil when there are too many.
func (e *PacketExporter) flow(ctx context.Context, addr net.Addr) *udpFlow {
	key := addr.String()
	e.mu.Lock()
	defer e.mu.Unlock()
	if f, ok := e.flows[key]; ok {
		return f
	}
	if len(e.flows) >= maxFlows {
		logs.Debugf("tunnel %s: %d senders already, ignoring %s", e.tunnelID, maxFlows, key)
		return nil
	}
	f := &udpFlow{addr: addr, out: make(chan []byte, flowQueue)}
	e.flows[key] = f
	go func() {
		e.carry(ctx, f)
		e.mu.Lock()
		delete(e.flows, key)
		e.mu.Unlock()
	}()
	return f
}

// carry opens the tunnel for one sender and carries its datagrams until the flow is idle or
// the tunnel closes.
func (e *PacketExporter) carry(ctx context.Context, f *udpFlow) {
	remote, err := e.agent.Dial(ctx, e.tunnelID)
	if err == nil {
		if _, udp := remote.(*transport.DatagramConn); !udp {
			_ = remote.Close()
			err = errors.New("it is a TCP tunnel, which a UDP port cannot carry")
		}
	}
	if err != nil {
		logs.Errorf("tunnel %s: could not reach it, dropping what %s sends: %v", e.tunnelID, f.addr, err)
		select {
		case <-ctx.Done():
		case <-time.After(flowRetry):
		}
		return
	}
	defer remote.Close() // unblocks a write waiting below
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		defer remote.Close() // unblocks the reads below
		for {
			select {
			case <-ctx.Done():
				return
			case p := <-f.out:
				if _, err := remote.Write(p); err != nil {
					return
				}
			}
		}
	}()

	buf := make([]byte, transport.MaxDatagram)
	for {
		_ = remote.SetReadDeadline(time.Now().Add(e.idle))
		n, err := remote.Read(buf)
		var timeout net.Error
		if errors.As(err, &timeout) && timeout.Timeout() {
			// Nothing came back for that long, but the sender may still be sending.
			if time.Since(time.Unix(0, f.sent.Load())) < e.idle {
				continue
			}
			return
		}
		if err != nil {
			return
		}
		// An error here is about this datagram or this sender, never about the flow.
		_, _ = e.pc.WriteTo(buf[:n], f.addr)
	}
}

// Close stops the exporter: its socket and every sender's flow.
func (e *PacketExporter) Close() error { return e.pc.Close() }
