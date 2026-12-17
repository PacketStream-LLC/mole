package server

import (
	"context"
	"net"
	"testing"

	"github.com/PacketStream-LLC/mole/internal/protocol"
)

// A relay cut ends what the owner is billed for and leaves zero-rated sessions open.
func TestRelayCutLeavesZeroRatedSessions(t *testing.T) {
	r := newDataPlane()
	closed := map[bool]net.Conn{}
	for _, zero := range []bool{false, true} {
		name := map[bool]string{false: "billed", true: "zero"}[zero]
		r.recordOffer(protocol.BrokerOfferPayload{Ticket: name, TunnelID: "tun", ClientID: "c", ZeroRated: zero})
		r.recordForwardOffer(protocol.ForwardOfferPayload{Token: name, TunnelID: "tun", ClientID: "c", ZeroRated: zero})
		in, far := net.Pipe()
		out, _ := net.Pipe()
		t.Cleanup(func() { _ = in.Close(); _ = out.Close() })
		r.live[&liveStream{clientID: "c", zeroRated: zero, inbound: in, remote: out}] = struct{}{}
		closed[zero] = far
	}
	r.cutRelay(protocol.RelayCutPayload{ClientIDs: []string{"c"}})

	if _, ok := r.validate("billed", "tun"); ok {
		t.Error("the billed ticket survived the cut")
	}
	if _, ok := r.validateForward("billed", "tun"); ok {
		t.Error("the billed forward token survived the cut")
	}
	if tk, ok := r.validate("zero", "tun"); !ok || !tk.zeroRated {
		t.Error("the zero-rated ticket was cut")
	}
	if tk, ok := r.validateForward("zero", "tun"); !ok || !tk.zeroRated {
		t.Error("the zero-rated forward token was cut")
	}
	// Blocks until the billed stream is closed.
	if _, err := closed[false].Read(make([]byte, 1)); err == nil {
		t.Error("the billed stream was not closed")
	}
	go func() {
		for ls := range r.live {
			if ls.zeroRated {
				_, _ = ls.inbound.Write([]byte("x"))
			}
		}
	}()
	if _, err := closed[true].Read(make([]byte, 1)); err != nil {
		t.Errorf("the zero-rated stream was closed: %v", err)
	}

	m := newTrafficMeter()
	m.open(protocol.StreamHello{SessionID: "s"}, protocol.TrafficLegBoth, streamOrigin{}, true)
	if recs := m.collect(); len(recs) != 1 || !recs[0].ZeroRated {
		t.Errorf("records = %+v, want one zero-rated", recs)
	}
}

// A consumer cannot have its traffic counted under another session, such as a zero-rated
// one, by naming it in its hello.
func TestTrafficIsCountedUnderTheTicketsSession(t *testing.T) {
	r := newDataPlane()
	r.recordOffer(protocol.BrokerOfferPayload{SessionID: "mine", Ticket: "t", TunnelID: "tun", ClientID: "gone"})
	in, far := net.Pipe()
	defer far.Close()
	go r.serveInbound(context.Background(), in, protocol.StreamHello{SessionID: "someone-elses", Ticket: "t", TunnelID: "tun"})
	// The exporter is not attached, so the stream is refused, which is reported too.
	if _, err := far.Read(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	if recs := r.traffic.collect(); len(recs) != 1 || recs[0].SessionID != "mine" {
		t.Fatalf("records = %+v, want one for session mine", recs)
	}
}
