package server

import (
	"context"
	"strings"
	"testing"

	"github.com/PacketStream-LLC/mole/internal/protocol"
)

// A forwarded stream is at its destination, so a second hop is refused. This is what
// prevents a routing loop in the mesh.
func TestForwardedStreamIsNeverForwardedAgain(t *testing.T) {
	r := newDataPlane()
	r.setServerID("server-b")

	// A valid forward token, so the refusal is the hop limit and not a credential failure.
	r.recordForwardOffer(protocol.ForwardOfferPayload{
		FromServerID: "server-a",
		TunnelID:     "tunnel-1",
		ClientID:     "exporter-1",
		Token:        "forward-token",
	})

	_, _, _, err := r.route(context.Background(), protocol.StreamHello{
		Kind:         protocol.StreamKindForward,
		TunnelID:     "tunnel-1",
		ForwardToken: "forward-token",
		// One hop is already spent.
		Hops: maxForwardHops + 1,
	})
	if err == nil {
		t.Fatal("a stream past the hop limit was accepted: a meshed session could cycle")
	}
	if !strings.Contains(err.Error(), "hop limit") {
		t.Fatalf("expected a hop-limit refusal, got: %v", err)
	}
}

// A stream that has spent its hop is not forwarded on even if an instruction says to,
// and the refusal comes before any peer is dialed.
func TestForwardAtHopLimitIsRefused(t *testing.T) {
	r := newDataPlane()
	r.setServerID("server-b")

	_, err := r.forwardToPeer(context.Background(),
		protocol.StreamHello{TunnelID: "tunnel-1", Hops: maxForwardHops},
		protocol.ForwardInstruction{
			ServerID: "server-c",
			Endpoint: protocol.Endpoint{Transport: "tcp", Address: "203.0.113.9:1"},
			Token:    "forward-token",
		})
	if err == nil {
		t.Fatal("a session at the hop limit was forwarded on")
	}
	if !strings.Contains(err.Error(), "limit") {
		t.Fatalf("expected a hop-limit refusal, got: %v", err)
	}
}

// The tower never brokers a forward to the same server, so this guards against a stale
// or wrong instruction.
func TestForwardToSelfIsRefused(t *testing.T) {
	r := newDataPlane()
	r.setServerID("server-a")

	_, err := r.forwardToPeer(context.Background(),
		protocol.StreamHello{TunnelID: "tunnel-1"},
		protocol.ForwardInstruction{
			ServerID: "server-a",
			Endpoint: protocol.Endpoint{Transport: "tcp", Address: "203.0.113.9:1"},
			Token:    "forward-token",
		})
	if err == nil {
		t.Fatal("a server forwarded a session to itself")
	}
	if !strings.Contains(err.Error(), "same server") {
		t.Fatalf("expected a self-forward refusal, got: %v", err)
	}
}

// A forward token is scoped to one tunnel, so a peer authorized for one session cannot
// reuse it to reach a different exporter on the same server.
func TestForwardTokenIsScopedToItsTunnel(t *testing.T) {
	r := newDataPlane()
	r.recordForwardOffer(protocol.ForwardOfferPayload{
		FromServerID: "server-a",
		TunnelID:     "tunnel-1",
		ClientID:     "exporter-1",
		Token:        "forward-token",
	})

	if _, ok := r.validateForward("forward-token", "tunnel-1"); !ok {
		t.Fatal("the tunnel the tower authorized was rejected")
	}
	if clientID, ok := r.validateForward("forward-token", "tunnel-2"); ok {
		t.Errorf("a forward token authorized a different tunnel, reaching %q", clientID)
	}
	if _, ok := r.validateForward("not-a-token-the-tower-issued", "tunnel-1"); ok {
		t.Error("an unissued forward token was accepted: any peer could reach any exporter")
	}
	if _, ok := r.validateForward("", "tunnel-1"); ok {
		t.Error("an empty forward token was accepted")
	}
}

// A forward stream with no tower-issued credential must not reach an exporter.
func TestUnauthorizedForwardIsRejected(t *testing.T) {
	r := newDataPlane()
	r.setServerID("server-b")

	for _, tc := range []struct{ name, token string }{
		{"no token at all", ""},
		{"a made-up token", "not-a-token-the-tower-issued"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, _, err := r.route(context.Background(), protocol.StreamHello{
				Kind:         protocol.StreamKindForward,
				TunnelID:     "tunnel-1",
				ForwardToken: tc.token,
			})
			if err == nil {
				t.Fatal("an unauthorized forward was routed to an exporter")
			}
			if !strings.Contains(err.Error(), "invalid forward token") {
				t.Fatalf("expected an invalid-token refusal, got: %v", err)
			}
		})
	}
}
