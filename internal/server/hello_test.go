package server

import (
	"slices"
	"testing"

	"github.com/PacketStream-LLC/mole/internal/transport"
	"github.com/PacketStream-LLC/mole/pkg/config"
)

// A server that keeps WebRTC away from other servers does not tell the tower it can
// dial one over it, so the tower never forwards a session to a peer that way.
func TestHelloLeavesOutWebRTCWhenPeersAreOff(t *testing.T) {
	on := New(config.ServerConfig{WebRTC: config.ServerWebRTCConfig{Client: config.WebRTCClientConfig{Disable: true}}})
	if !slices.Contains(on.hello().Transports, transport.NameWebRTC) {
		t.Fatalf("closing the client side dropped webrtc from what the server dials: %v", on.hello().Transports)
	}
	for _, cfg := range []config.ServerConfig{
		{WebRTC: config.ServerWebRTCConfig{Peer: config.WebRTCPeerConfig{Disable: true}}},
		{DisableWebRTC: true},
	} {
		got := New(cfg).hello().Transports
		if slices.Contains(got, transport.NameWebRTC) || len(got) == 0 {
			t.Fatalf("%+v dials %v, want everything but webrtc", cfg.WebRTC, got)
		}
	}
}
