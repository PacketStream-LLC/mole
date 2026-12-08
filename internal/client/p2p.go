package client

import (
	"context"

	"github.com/PacketStream-LLC/mole/internal/transport"
)

// serveP2P answers peer-to-peer (WebRTC) sessions from consumers, for tunnels in
// "direct" mode. It binds no port: it watches this client's tower signaling channel for
// offers. If WebRTC cannot be opened the client never answers an offer, and the tower
// brokers those consumers over the server.
func (c *Client) serveP2P(ctx context.Context) error {
	t, err := transport.Get(transport.NameWebRTC)
	if err != nil {
		return err
	}
	ln, err := t.Listen(transport.ListenConfig{
		Signaler:   c.agent.Signaler(),
		ICEServers: c.cfg.ICEServers,
	})
	if err != nil {
		return err
	}
	c.p2p = ln

	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()

	go func() {
		for {
			sess, err := ln.Accept()
			if err != nil {
				return
			}
			// There is no server in between, so the ticket the tower pushed here is checked here.
			go func() { _ = c.serveSession(ctx, sess, false) }()
		}
	}()
	return nil
}
