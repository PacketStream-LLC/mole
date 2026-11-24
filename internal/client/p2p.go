package client

import (
	"context"

	"github.com/PacketStream-LLC/mole/internal/transport"
)

// serveP2P answers peer-to-peer (WebRTC) sessions from consumers, for tunnels in
// "direct" mode.
//
// This is NOT a listener in the sense the client used to have one. WebRTC binds no
// port and has no address: "listening" here means watching this client's own tower
// signaling channel for offers. Both peers dial out, ICE negotiates a path between
// them, and once it is up the server and the tower are both out of the byte path
// entirely. That is what makes it the only genuine direct path.
//
// It degrades quietly. If WebRTC cannot be opened at all, this client simply never
// answers a peer-to-peer offer, and the tower brokers those consumers over the server
// instead -- so a tunnel asking for "direct" still carries bytes.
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
			// Each negotiated peer connection carries its own muxed session, served the
			// same way as the server's. The one difference is authorization: there is no
			// server in between, so the ticket the tower pushed here is checked here.
			go func() { _ = c.serveSession(ctx, sess, false) }()
		}
	}()
	return nil
}
