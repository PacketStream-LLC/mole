package tower

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/PacketStream-LLC/mole/internal/model"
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

// A direct-only tunnel is refused where a direct one would be relayed: when
// peer-to-peer is unavailable, and when the consumer reports that its ICE failed.
func TestDirectOnlyTunnelIsNotRelayed(t *testing.T) {
	s, _ := newTrafficTestTower(t)
	for _, row := range []*model.Tunnel{
		{ID: "strict", ClientID: "exporter", Name: "strict", Mode: protocol.ModeDirect, DirectOnly: true},
		{ID: "loose", ClientID: "exporter", Name: "loose", Mode: protocol.ModeDirect},
	} {
		if err := s.db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	consumer, wire := newTestConn("consumer", protocol.RoleClient)
	consumer.admin = true
	consumer.transports = []string{"webrtc"}

	refusal := func(tunnelID string, forceRelay bool) string {
		t.Helper()
		wire.messages = nil
		payload, _ := json.Marshal(protocol.BrokerRequestPayload{TunnelID: tunnelID, ForceRelay: forceRelay})
		s.handleBrokerRequest(context.Background(), consumer, protocol.Envelope{Type: protocol.MsgBrokerRequest, ID: "1", Payload: payload})
		envs := wire.envelopes(t)
		if len(envs) != 1 || envs[0].Type != protocol.MsgError {
			t.Fatalf("%s: got %+v, want one error", tunnelID, envs)
		}
		var e protocol.ErrorPayload
		if err := json.Unmarshal(envs[0].Payload, &e); err != nil {
			t.Fatal(err)
		}
		return e.Message
	}

	// The exporter is offline, so peer-to-peer is unavailable.
	if got := refusal("strict", false); got != directOnlyReason {
		t.Fatalf("direct-only, peer-to-peer unavailable: %q", got)
	}
	// No server is connected either, so the relayed path answers for itself.
	if got := refusal("loose", false); !strings.HasPrefix(got, "no server available") {
		t.Fatalf("a direct tunnel did not fall back to relayed: %q", got)
	}

	exporter, exporterWire := newTestConn("exporter", protocol.RoleClient)
	exporter.peerToPeer = true
	s.hub.add(exporter)
	if got := refusal("strict", true); got != directOnlyReason {
		t.Fatalf("direct-only, force_relay: %q", got)
	}
	if got := refusal("loose", true); !strings.HasPrefix(got, "no server available") {
		t.Fatalf("a direct tunnel with force_relay did not fall back to relayed: %q", got)
	}
	if envs := exporterWire.envelopes(t); len(envs) != 0 {
		t.Fatalf("force_relay still offered the exporter a session: %+v", envs)
	}
}

// An agent from before UDP tunnels would treat one as TCP, so a session needs both ends to
// know them.
func TestUDPTunnelIsRefusedToAgentsFromBeforeIt(t *testing.T) {
	s, _ := newTrafficTestTower(t)
	if err := s.db.Create(&model.Tunnel{ID: "dns", ClientID: "exporter", Name: "dns", Mode: protocol.ModeDirect, Protocol: protocol.ProtocolUDP}).Error; err != nil {
		t.Fatal(err)
	}
	consumer, wire := newTestConn("consumer", protocol.RoleClient)
	consumer.admin = true
	exporter, exporterWire := newTestConn("exporter", protocol.RoleClient)
	exporter.peerToPeer = true
	s.hub.add(exporter)

	refusal := func() string {
		t.Helper()
		wire.messages = nil
		payload, _ := json.Marshal(protocol.BrokerRequestPayload{TunnelID: "dns", ForceRelay: true})
		s.handleBrokerRequest(context.Background(), consumer, protocol.Envelope{Type: protocol.MsgBrokerRequest, ID: "1", Payload: payload})
		envs := wire.envelopes(t)
		if len(envs) != 1 || envs[0].Type != protocol.MsgError {
			t.Fatalf("got %+v, want one error", envs)
		}
		var e protocol.ErrorPayload
		if err := json.Unmarshal(envs[0].Payload, &e); err != nil {
			t.Fatal(err)
		}
		return e.Message
	}
	if got := refusal(); !strings.Contains(got, "cannot open one") {
		t.Fatalf("an old consumer: %q", got)
	}
	consumer.datagrams = true
	if got := refusal(); !strings.Contains(got, "client serving it") {
		t.Fatalf("an old exporter: %q", got)
	}
	exporter.datagrams = true
	if got := refusal(); !strings.HasPrefix(got, "no server available") {
		t.Fatalf("both know UDP: %q", got)
	}
	if envs := exporterWire.envelopes(t); len(envs) != 0 {
		t.Fatalf("a refused session was offered: %+v", envs)
	}
}
