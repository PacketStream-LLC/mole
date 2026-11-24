package tunnelnet

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/PacketStream-LLC/mole/internal/logs"
	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/transport"
)

// stubSignaler satisfies transport.Signaler so WebRTC will open. It never carries a
// message; these tests only care about which listeners come up.
type stubSignaler struct{}

func (stubSignaler) AgentID() string { return "agent-under-test" }
func (stubSignaler) Send(context.Context, string, string, []byte) error {
	return nil
}
func (stubSignaler) Recv(string, string) (<-chan transport.SignalMessage, func(), error) {
	return make(chan transport.SignalMessage), func() {}, nil
}

// openedTransports indexes the advertised endpoints by transport name.
func openedTransports(t *testing.T, cfg Config) map[string]string {
	t.Helper()
	lns, err := Open(cfg)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(lns.Close)

	out := map[string]string{}
	for _, ep := range lns.Endpoints {
		out[ep.Transport] = ep.Address
	}
	return out
}

// Configuring a transport is what enables it, so each listen address opens exactly
// one transport and nothing else.
func TestListenAddressEnablesItsTransport(t *testing.T) {
	cases := []struct {
		name string
		cfg  Config
		want []string
	}{
		{"websocket only", Config{WSListen: "127.0.0.1:0"}, []string{transport.NameWebSocket}},
		{"tcp only", Config{TCPListen: "127.0.0.1:0"}, []string{transport.NameTCP}},
		{"webrtc only", Config{WebRTCClients: true, WebRTCPeers: true, Signaler: stubSignaler{}}, []string{transport.NameWebRTC}},
		{"websocket and tcp on separate ports",
			Config{WSListen: "127.0.0.1:0", TCPListen: "127.0.0.1:0"},
			[]string{transport.NameWebSocket, transport.NameTCP}},
		{"all three",
			Config{WSListen: "127.0.0.1:0", TCPListen: "127.0.0.1:0", WebRTCClients: true, WebRTCPeers: true, Signaler: stubSignaler{}},
			[]string{transport.NameWebSocket, transport.NameTCP, transport.NameWebRTC}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := openedTransports(t, c.cfg)
			if len(got) != len(c.want) {
				t.Fatalf("opened %v, want exactly %v", got, c.want)
			}
			for _, name := range c.want {
				if _, ok := got[name]; !ok {
					t.Errorf("transport %q was configured but not opened; got %v", name, got)
				}
			}
		})
	}
}

// An agent that configures nothing listens on nothing. That is not an error: a pure
// consumer only dials, and dialing needs no local port.
func TestNoListenersIsValidForAConsumer(t *testing.T) {
	lns, err := Open(Config{})
	if err != nil {
		t.Fatalf("a consumer with no listeners should be valid: %v", err)
	}
	defer lns.Close()

	if len(lns.Endpoints) != 0 {
		t.Errorf("expected no endpoints, got %v", lns.Endpoints)
	}
	// It can still dial every transport the binary has.
	if len(lns.Transports) != len(transport.Available()) {
		t.Errorf("dialable transports = %v, want all of %v", lns.Transports, transport.Available())
	}
}

// WebRTC needs signaling to be reachable at all, so without a signaler it cannot open.
// With nothing else configured that leaves no listeners, which is a startup error --
// the agent asked to be reachable and is not.
func TestWebRTCWithoutSignalerFails(t *testing.T) {
	if lns, err := Open(Config{WebRTCClients: true, WebRTCPeers: true}); err == nil {
		lns.Close()
		t.Error("expected webrtc without a signaler to fail")
	}
}

// A wildcard bind names no interface and cannot be discovered from inside the process,
// so it must be refused rather than advertised as loopback.
func TestWildcardWithoutPublicIPFails(t *testing.T) {
	if lns, err := Open(Config{WSListen: "0.0.0.0:0"}); err == nil {
		lns.Close()
		t.Error("expected a wildcard bind with no public IP override to fail")
	}
}

func TestWildcardWithPublicIPOverride(t *testing.T) {
	got := openedTransports(t, Config{
		WSListen:         "0.0.0.0:0",
		PublicIPOverride: "203.0.113.9",
	})
	ws := got[transport.NameWebSocket]
	if ws == "" {
		t.Fatalf("websocket did not open: %v", got)
	}
	if !strings.Contains(ws, "203.0.113.9") {
		t.Errorf("websocket advertised %q, want the public IP override", ws)
	}
}

func TestWebSocketAdvertiseURLOverridesBoundAddress(t *testing.T) {
	got := openedTransports(t, Config{
		WSListen:       "0.0.0.0:0",
		WSAdvertiseURL: "wss://relay.example.com/data",
	})
	if got[transport.NameWebSocket] != "wss://relay.example.com/data" {
		t.Fatalf("websocket advertised %q", got[transport.NameWebSocket])
	}
}

func TestPlaintextEndpointsExposedBeyondLoopback(t *testing.T) {
	endpoints := []protocol.Endpoint{
		{Transport: transport.NameWebSocket, Address: "ws://203.0.113.9:7100/data"},
		{Transport: transport.NameWebSocket, Address: "wss://relay.example.com/data"},
		{Transport: transport.NameWebSocket, Address: "ws://127.0.0.1:7100/data"},
		{Transport: transport.NameWebSocket, Address: "ws://localhost:7100/data"},
		{Transport: transport.NameTCP, Address: "203.0.113.9:7200"},
		{Transport: transport.NameTCP, Address: "[::1]:7200"},
		{Transport: transport.NameWebRTC, Address: "agent-under-test"},
	}
	got := exposedPlaintextEndpoints(endpoints)
	want := []string{"ws://203.0.113.9:7100/data", "203.0.113.9:7200"}
	if len(got) != len(want) {
		t.Fatalf("exposed %v, want %v", got, want)
	}
	for i, ep := range got {
		if ep.Address != want[i] {
			t.Errorf("exposed[%d] = %q, want %q", i, ep.Address, want[i])
		}
	}
}

func TestOpenWarnsAboutPublicPlaintextWebSocket(t *testing.T) {
	var buf bytes.Buffer
	restore := logs.SetOutput(&buf)
	defer restore()

	openedTransports(t, Config{WSListen: "0.0.0.0:0", PublicIPOverride: "203.0.113.9"})

	got := buf.String()
	if !strings.Contains(got, "warning") || !strings.Contains(got, "ws://203.0.113.9") || !strings.Contains(got, "wss://") {
		t.Fatalf("expected a plaintext warning naming the endpoint and the wss:// remedy, got %q", got)
	}
}

func TestOpenDoesNotWarnForWSS(t *testing.T) {
	var buf bytes.Buffer
	restore := logs.SetOutput(&buf)
	defer restore()

	openedTransports(t, Config{WSListen: "0.0.0.0:0", WSAdvertiseURL: "wss://relay.example.com/data"})

	if buf.Len() != 0 {
		t.Fatalf("unexpected warning for a wss:// endpoint: %q", buf.String())
	}
}

// One transport failing must not take down the others: offering fewer transports
// still works, whereas refusing to start does not.
func TestOneFailureDoesNotBlockOthers(t *testing.T) {
	got := openedTransports(t, Config{
		WSListen: "127.0.0.1:0",
		// A wildcard with no override, so TCP alone cannot advertise.
		TCPListen: "0.0.0.0:0",
	})
	if _, ok := got[transport.NameWebSocket]; !ok {
		t.Errorf("websocket should still be open; got %v", got)
	}
	if _, ok := got[transport.NameTCP]; ok {
		t.Errorf("tcp could not be advertised, so it must not appear; got %v", got)
	}
}

// WebRTC meets clients on the client bind and other servers on the peer bind.
func TestOpenPassesBothWebRTCBinds(t *testing.T) {
	cfg := Config{WebRTCClientBind: []string{"203.0.113.7"}, WebRTCPeerBind: []string{"10.0.0.7"}}
	lc := cfg.listenConfig(transport.NameWebRTC, "")
	if len(lc.ICEBind) != 1 || lc.ICEBind[0] != "203.0.113.7" {
		t.Errorf("clients are met on %v, want the client bind", lc.ICEBind)
	}
	peer, ok := lc.ICEBindByRole[string(protocol.RoleServer)]
	if !ok || len(peer) != 1 || peer[0] != "10.0.0.7" {
		t.Errorf("servers are met on %v, want the peer bind", lc.ICEBindByRole)
	}
	if lns, err := Open(Config{WebRTCClients: true, WebRTCPeers: true, Signaler: stubSignaler{}, WebRTCPeerBind: []string{"192.0.2.1"}}); err == nil {
		lns.Close()
		t.Error("a peer bind on an address this host lacks was accepted")
	}
}

// With one side closed, WebRTC is advertised for, and answers, the other side only.
func TestWebRTCSidesOpenSeparately(t *testing.T) {
	cases := []struct {
		name           string
		clients, peers bool
		audience       protocol.Role
		accept         []string
	}{
		{"both", true, true, "", nil},
		{"peers only", false, true, protocol.RoleServer, []string{string(protocol.RoleServer)}},
		{"clients only", true, false, protocol.RoleClient, []string{string(protocol.RoleClient)}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := Config{WebRTCClients: c.clients, WebRTCPeers: c.peers, Signaler: stubSignaler{}}
			lns, err := Open(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer lns.Close()
			if len(lns.Endpoints) != 1 || lns.Endpoints[0].Audience != c.audience {
				t.Fatalf("advertised %+v, want webrtc for %q", lns.Endpoints, c.audience)
			}
			got := cfg.listenConfig(transport.NameWebRTC, "").AcceptRoles
			if len(got) != len(c.accept) || (len(got) == 1 && got[0] != c.accept[0]) {
				t.Fatalf("accepts %v, want %v", got, c.accept)
			}
		})
	}
	lns, err := Open(Config{Signaler: stubSignaler{}})
	if err != nil {
		t.Fatal(err)
	}
	defer lns.Close()
	if len(lns.Endpoints) != 0 {
		t.Fatalf("both sides closed, yet advertised %+v", lns.Endpoints)
	}
}
