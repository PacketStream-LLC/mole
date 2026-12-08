package tower

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/transport"
)

// fakeConn is a MessageConn that only records whether it was closed.
type fakeConn struct {
	mu       sync.Mutex
	closed   bool
	messages [][]byte
}

func (f *fakeConn) ReadMessage() (int, []byte, error) { return 0, nil, nil }
func (f *fakeConn) WriteMessage(_ int, message []byte) error {
	f.mu.Lock()
	f.messages = append(f.messages, append([]byte(nil), message...))
	f.mu.Unlock()
	return nil
}
func (f *fakeConn) Close() error { f.closed = true; return nil }

func (f *fakeConn) envelopes(t *testing.T) []protocol.Envelope {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	envelopes := make([]protocol.Envelope, 0, len(f.messages))
	for _, message := range f.messages {
		var envelope protocol.Envelope
		if err := json.Unmarshal(message, &envelope); err != nil {
			t.Fatal(err)
		}
		envelopes = append(envelopes, envelope)
	}
	return envelopes
}

func newTestConn(id string, role protocol.Role) (*rpcConn, *fakeConn) {
	f := &fakeConn{}
	return &rpcConn{
		id:      id,
		role:    role,
		nc:      transport.NewRPCConn(f),
		waiters: make(map[string]chan protocol.Envelope),
	}, f
}

// A second socket for one client id displaces the first and closes it. Without the
// close the displaced agent never learns that nothing can be brokered to it.
func TestHubAddClosesTheSocketItDisplaces(t *testing.T) {
	h := newHub()
	first, firstConn := newTestConn("client-1", protocol.RoleClient)
	second, secondConn := newTestConn("client-1", protocol.RoleClient)

	h.add(first)
	h.add(second)

	if !firstConn.closed {
		t.Error("the displaced socket was left open: its agent believes it is reachable " +
			"while the tower can no longer reach it")
	}
	if secondConn.closed {
		t.Error("the surviving socket was closed")
	}
	if got, _ := h.client("client-1"); got != second {
		t.Error("the hub does not hold the most recent socket for the id")
	}
}

// The same for servers, where it matters more: a server carries other owners' tunnels.
func TestHubAddClosesTheServerSocketItDisplaces(t *testing.T) {
	h := newHub()
	first, firstConn := newTestConn("server-1", protocol.RoleServer)
	second, _ := newTestConn("server-1", protocol.RoleServer)

	h.add(first)
	h.add(second)

	if !firstConn.closed {
		t.Error("the displaced server socket was left open")
	}
	if got, _ := h.server("server-1"); got != second {
		t.Error("the hub does not hold the most recent socket for the server id")
	}
}

// Re-adding the same socket is not a displacement: an agent may send more than one
// hello on one connection.
func TestHubAddIsIdempotentForOneSocket(t *testing.T) {
	h := newHub()
	only, conn := newTestConn("client-1", protocol.RoleClient)

	h.add(only)
	h.add(only)

	if conn.closed {
		t.Error("re-adding one socket closed it; a repeated hello must not disconnect the agent")
	}
	if got, _ := h.client("client-1"); got != only {
		t.Error("the hub lost the socket after a repeated add")
	}
}

func TestHubDisconnectUserClosesOnlyThatUsersSockets(t *testing.T) {
	t.Parallel()
	h := newHub()
	mine, mineSock := newTestConn("cli-1", protocol.RoleClient)
	mine.userID = "alice"
	myServer, myServerSock := newTestConn("srv-1", protocol.RoleServer)
	myServer.userID = "alice"
	theirs, theirSock := newTestConn("cli-2", protocol.RoleClient)
	theirs.userID = "bob"
	for _, c := range []*rpcConn{mine, myServer, theirs} {
		h.add(c)
	}

	if n := h.disconnectUser("alice"); n != 2 {
		t.Fatalf("disconnectUser closed %d sockets, want 2", n)
	}
	if !mineSock.closed || !myServerSock.closed {
		t.Error("a socket opened by the removed user stayed open")
	}
	if theirSock.closed {
		t.Error("another user's socket was closed")
	}
	if n := h.disconnectUser(""); n != 0 {
		t.Errorf("disconnectUser(\"\") closed %d sockets, want 0", n)
	}
}

func TestHubAddKeepsDistinctIDsIndependent(t *testing.T) {
	h := newHub()
	daemon, daemonConn := newTestConn("daemon", protocol.RoleClient)
	consumer, _ := newTestConn("ephemeral-consumer", protocol.RoleClient)

	h.add(daemon)
	h.add(consumer)

	if daemonConn.closed {
		t.Error("a consumer with its own id displaced the daemon")
	}
	if got, ok := h.client("daemon"); !ok || got != daemon {
		t.Error("the daemon is no longer reachable in the hub")
	}
}

func TestDrainRemovesServerFromDiscoveryAndEvictsAttachedClients(t *testing.T) {
	server, serverWire := newTestConn("server-1", protocol.RoleServer)
	server.setEndpoints([]protocol.Endpoint{{Transport: "websocket", Address: "ws://server/data"}})
	attached, attachedWire := newTestConn("client-attached", protocol.RoleClient)
	attached.setAttachedTo(server.id)
	other, otherWire := newTestConn("client-other", protocol.RoleClient)
	other.setAttachedTo("server-2")

	tower := &Server{hub: newHub(), mover: newMover()}
	tower.hub.add(server)
	tower.hub.add(attached)
	tower.hub.add(other)
	tower.handleDrainRequest(server, protocol.Envelope{ID: "drain-1"})

	// Draining takes the server out of selection for anything new, but it keeps
	// carrying the exporters still attached to it until they have moved.
	if len(tower.hub.ingressServers()) != 0 || server.selectable() {
		t.Fatal("draining server remained discoverable")
	}
	if !server.reachable() {
		t.Fatal("draining server stopped carrying the exporters still attached to it")
	}
	attachedMessages := attachedWire.envelopes(t)
	if len(attachedMessages) != 1 || attachedMessages[0].Type != protocol.MsgServerEvict {
		t.Fatalf("attached client messages = %+v", attachedMessages)
	}
	if messages := otherWire.envelopes(t); len(messages) != 0 {
		t.Fatalf("unattached client received messages: %+v", messages)
	}
	responses := serverWire.envelopes(t)
	if len(responses) != 1 || responses[0].Type != protocol.MsgDrainResponse || responses[0].ID != "drain-1" {
		t.Fatalf("server drain responses = %+v", responses)
	}
}

func TestMaintenanceServerIsNotDiscoverableAndEvictsLateAttachers(t *testing.T) {
	server, _ := newTestConn("server-1", protocol.RoleServer)
	server.setEndpoints([]protocol.Endpoint{{Transport: "websocket", Address: "ws://server/data"}})
	server.setMaintenance(true)
	late, lateWire := newTestConn("client-late", protocol.RoleClient)

	tower := &Server{hub: newHub(), mover: newMover()}
	tower.hub.add(server)
	tower.hub.add(late)

	if len(tower.hub.ingressServers()) != 0 {
		t.Fatal("a server in maintenance was offered for discovery")
	}
	tower.recordAttachment(late, server.id)

	messages := lateWire.envelopes(t)
	if len(messages) != 1 || messages[0].Type != protocol.MsgServerEvict {
		t.Fatalf("client attaching to a server in maintenance got %+v, want one server_evict", messages)
	}
	if _, reason, ok := tower.hub.serverForReason(late.id); ok || !strings.Contains(reason, "maintenance") {
		t.Fatalf("serverForReason = %q, %t; want a maintenance denial", reason, ok)
	}
}
