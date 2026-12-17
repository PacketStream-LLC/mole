package agent

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"

	"github.com/PacketStream-LLC/mole/internal/logs"
	"github.com/PacketStream-LLC/mole/internal/transport"
)

// Exporter serves a local listener (TCP or UDS) and forwards every accepted connection
// to a tunnel.
type Exporter struct {
	agent    *Agent
	tunnelID string
	ln       net.Listener
}

// Export starts forwarding connections accepted on ln to the given tunnel. It
// runs until the listener is closed or ctx is cancelled.
func (a *Agent) Export(ctx context.Context, tunnelID string, ln net.Listener) *Exporter {
	e := &Exporter{agent: a, tunnelID: tunnelID, ln: ln}
	go e.serve(ctx)
	return e
}

func (e *Exporter) serve(ctx context.Context) {
	go func() {
		<-ctx.Done()
		_ = e.ln.Close()
	}()
	logs.Debugf("exporting tunnel %s on %s", e.tunnelID, e.ln.Addr())
	for {
		conn, err := e.ln.Accept()
		if err != nil {
			// A closed listener is the normal way this ends.
			if ctx.Err() == nil && !errors.Is(err, net.ErrClosed) {
				logs.Errorf("tunnel %s: stopped accepting on %s: %v", e.tunnelID, e.ln.Addr(), err)
			}
			return
		}
		go e.handle(ctx, conn)
	}
}

func (e *Exporter) handle(ctx context.Context, local net.Conn) {
	defer local.Close()
	logs.Debugf("tunnel %s: accepted a local connection on %s", e.tunnelID, e.ln.Addr())

	remote, err := e.agent.Dial(ctx, e.tunnelID)
	if err != nil {
		// Without this log the far end sees only a bare "broken pipe", which does not say
		// which hop failed.
		logs.Errorf("tunnel %s: could not reach it, closing the connection from %s: %v",
			e.tunnelID, local.RemoteAddr(), err)
		return
	}
	defer remote.Close()
	if _, udp := remote.(*transport.DatagramConn); udp {
		logs.Errorf("tunnel %s: it is a UDP tunnel, which a TCP port or a socket cannot carry; closing the connection from %s",
			e.tunnelID, local.RemoteAddr())
		return
	}
	logs.Debugf("tunnel %s: carrying bytes", e.tunnelID)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _, _ = io.Copy(remote, local); closeWrite(remote) }()
	go func() { defer wg.Done(); _, _ = io.Copy(local, remote); closeWrite(local) }()
	wg.Wait()
}

// Close stops the exporter's listener.
func (e *Exporter) Close() error { return e.ln.Close() }

// closeWrite half-closes the write side when supported, otherwise no-ops.
func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
}
