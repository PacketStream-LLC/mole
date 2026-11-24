package tower

import (
	"encoding/json"
	"testing"

	"github.com/PacketStream-LLC/mole/internal/protocol"
)

// The tower stamps who sent a signal and as what, overwriting whatever the sender
// claimed: a server picks the addresses it meets a peer on by that role.
func TestRelaySignalAssertsTheSendersRole(t *testing.T) {
	s := &Server{hub: newHub()}
	server, _ := newTestConn("srv", protocol.RoleServer)
	client, wire := newTestConn("cli", protocol.RoleClient)
	s.hub.add(client)

	payload, _ := json.Marshal(protocol.SignalPayload{
		To: "cli", From: "someone-else", FromRole: protocol.RoleClient, SessionID: "s", Data: json.RawMessage(`{}`),
	})
	s.relaySignal(server, protocol.Envelope{Type: protocol.MsgSignal, Payload: payload})

	envs := wire.envelopes(t)
	if len(envs) != 1 {
		t.Fatalf("got %d envelopes, want the relayed signal", len(envs))
	}
	var got protocol.SignalPayload
	if err := json.Unmarshal(envs[0].Payload, &got); err != nil {
		t.Fatal(err)
	}
	if got.From != "srv" || got.FromRole != protocol.RoleServer || got.To != "" {
		t.Fatalf("relayed %+v, want it from srv as a server", got)
	}
}

// An endpoint meant for one role is never picked for, or listed to, the other.
func TestEndpointAudienceIsRespected(t *testing.T) {
	srv, _ := newTestConn("srv", protocol.RoleServer)
	srv.setEndpoints([]protocol.Endpoint{
		{Transport: "webrtc", Address: "srv", Audience: protocol.RoleServer},
		{Transport: "tcp", Address: "127.0.0.1:1"},
	})
	client, _ := newTestConn("cli", protocol.RoleClient)
	client.transports = []string{"webrtc", "tcp"}
	peer, _ := newTestConn("peer", protocol.RoleServer)
	peer.transports = []string{"webrtc", "tcp"}

	if ep, ok := srv.pickEndpoint(client); !ok || ep.Transport != "tcp" {
		t.Fatalf("a client was given %+v, want tcp", ep)
	}
	if ep, ok := srv.pickEndpoint(peer); !ok || ep.Transport != "webrtc" {
		t.Fatalf("a server was given %+v, want webrtc", ep)
	}
	if eps := srv.endpointsFor(protocol.RoleClient); len(eps) != 1 || eps[0].Transport != "tcp" {
		t.Fatalf("clients are shown %+v, want only tcp", eps)
	}
}
