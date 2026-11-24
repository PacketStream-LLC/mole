package server

import (
	"context"
	"strings"
	"testing"

	"github.com/PacketStream-LLC/mole/internal/protocol"
)

// TestForwardedStreamIsNeverForwardedAgain is the loop prevention.
//
// Servers mesh, and a mesh with no hop accounting can route a stream in a cycle until
// something exhausts. The rule that prevents it is structural: a stream arriving with
// StreamKindForward has already crossed a server hop, and the tower names the server
// holding the exporter's session directly, so such a stream is at its destination by
// construction. This asserts a second hop is refused rather than attempted.
func TestForwardedStreamIsNeverForwardedAgain(t *testing.T) {
	r := newDataPlane()
	r.setServerID("server-b")

	// Authorize the hop properly, so what is being tested is the hop limit and not a
	// credential failure.
	r.recordForwardOffer(protocol.ForwardOfferPayload{
		FromServerID: "server-a",
		TunnelID:     "tunnel-1",
		ClientID:     "exporter-1",
		Token:        "forward-token",
	})

	_, _, err := r.route(context.Background(), protocol.StreamHello{
		Kind:         protocol.StreamKindForward,
		TunnelID:     "tunnel-1",
		ForwardToken: "forward-token",
		// One hop is already spent. Anything above the limit must be refused outright.
		Hops: maxForwardHops + 1,
	})
	if err == nil {
		t.Fatal("a stream past the hop limit was accepted: a meshed session could cycle")
	}
	if !strings.Contains(err.Error(), "hop limit") {
		t.Fatalf("expected a hop-limit refusal, got: %v", err)
	}
}

// TestForwardAtHopLimitIsRefused covers the other side of the same rule: a stream that
// has spent its hop must not be forwarded ON, even if a forward instruction says to.
//
// This is what stops A -> B -> C -> ... from being possible at all. The refusal happens
// before any peer is dialed, so a stale or wrong instruction costs nothing.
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

// TestForwardToSelfIsRefused rejects the shortest possible cycle.
//
// The tower only sets a forward instruction when the exporter is on another server, so
// this should never be brokered. Refusing it here means a stale or wrong instruction
// becomes an immediate error rather than a server handing a session to itself.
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

// TestForwardTokenIsScopedToItsTunnel pins the authorization on the mesh hop.
//
// A server's address is as public to another server as it is to a client, so the
// receiving server takes the exporter it may reach from the TOWER's offer. The token is
// scoped to one tunnel, so a peer legitimately authorized to forward one session cannot
// reuse the credential to reach a different exporter on the same server.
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

// TestUnauthorizedForwardIsRejected checks the routing entry point, not just the token
// store: a forward stream with no tower-issued credential must not reach an exporter.
func TestUnauthorizedForwardIsRejected(t *testing.T) {
	r := newDataPlane()
	r.setServerID("server-b")

	for _, tc := range []struct{ name, token string }{
		{"no token at all", ""},
		{"a made-up token", "not-a-token-the-tower-issued"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := r.route(context.Background(), protocol.StreamHello{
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
