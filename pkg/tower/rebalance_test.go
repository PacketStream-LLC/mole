package tower

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/PacketStream-LLC/mole/internal/protocol"
)

type testFleet struct {
	tower   *Server
	servers map[string]*rpcConn
	wires   map[string]*fakeConn // client id -> wire
}

func newTestFleet(t *testing.T, servers ...string) *testFleet {
	t.Helper()
	f := &testFleet{
		tower:   &Server{hub: newHub(), mover: newMover()},
		servers: map[string]*rpcConn{},
		wires:   map[string]*fakeConn{},
	}
	for _, id := range servers {
		f.addServer(id)
	}
	return f
}

func (f *testFleet) addServer(id string) *rpcConn {
	srv, _ := newTestConn(id, protocol.RoleServer)
	srv.setEndpoints([]protocol.Endpoint{{Transport: "websocket", Address: "ws://" + id + "/data"}})
	f.tower.hub.add(srv)
	f.servers[id] = srv
	return srv
}

// attach connects n clients attached to serverID.
func (f *testFleet) attach(serverID string, n int) {
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("client-%s-%d", serverID, i)
		c, wire := newTestConn(id, protocol.RoleClient)
		c.setAttachedTo(serverID)
		f.tower.hub.add(c)
		f.wires[id] = wire
	}
}

// moves returns every server_evict sent, as client id -> payload, and clears the wires.
func (f *testFleet) moves(t *testing.T) map[string]protocol.ServerEvictPayload {
	t.Helper()
	out := map[string]protocol.ServerEvictPayload{}
	for id, wire := range f.wires {
		for _, env := range wire.envelopes(t) {
			if env.Type != protocol.MsgServerEvict {
				continue
			}
			var p protocol.ServerEvictPayload
			if err := json.Unmarshal(env.Payload, &p); err != nil {
				t.Fatal(err)
			}
			out[id] = p
		}
		wire.mu.Lock()
		wire.messages = nil
		wire.mu.Unlock()
	}
	return out
}

// land completes every move in flight, as the clients would by re-attaching.
func (f *testFleet) land(moves map[string]protocol.ServerEvictPayload) {
	for id, move := range moves {
		if c, ok := f.tower.hub.client(id); ok && move.Target != "" {
			c.setAttachedTo(move.Target)
		}
	}
}

func (f *testFleet) loads() map[string]int {
	var servers []*rpcConn
	for _, s := range f.servers {
		servers = append(servers, s)
	}
	return f.tower.serverLoads(servers)
}

// A drain spreads the clients it evicts over the remaining servers, least loaded first,
// and names the target in each eviction so they do not all pile onto one server.
func TestDrainSpreadsEvictedClientsOverTheLeastLoadedServers(t *testing.T) {
	f := newTestFleet(t, "server-a", "server-b", "server-c")
	f.attach("server-a", 6)
	f.attach("server-b", 2)

	f.tower.handleDrainRequest(f.servers["server-a"], protocol.Envelope{ID: "drain"})
	moves := f.moves(t)
	if len(moves) != 6 {
		t.Fatalf("evicted %d clients, want all 6", len(moves))
	}
	targets := map[string]int{}
	for _, m := range moves {
		if m.ServerID != "server-a" {
			t.Fatalf("eviction names server %q, want server-a", m.ServerID)
		}
		targets[m.Target]++
	}
	// b starts at 2 and c at 0: c takes the first two, then they alternate: 4 and 4.
	if targets["server-b"] != 2 || targets["server-c"] != 4 {
		t.Fatalf("targets = %v, want server-b 2 and server-c 4", targets)
	}

	// Moves in flight count on their targets, so discovery already lists the fleet
	// as even rather than steering the next client to c.
	loads := f.loads()
	if loads["server-b"] != 4 || loads["server-c"] != 4 {
		t.Fatalf("loads while the moves are in flight = %v", loads)
	}
}

// A server that comes back is given clients only once it has stayed up for a full
// interval, and then the fleet is evened out.
func TestRebalanceFillsAReturningServerAfterItWarmsUp(t *testing.T) {
	f := newTestFleet(t, "server-a")
	f.attach("server-a", 8)
	start := time.Now()
	warmup := 30 * time.Second
	f.tower.rebalance(start, warmup) // a alone is now known

	f.addServer("server-b")
	if n := f.tower.rebalance(start.Add(warmup), warmup); n != 0 {
		t.Fatalf("moved %d clients onto a server that just appeared", n)
	}
	if n := f.tower.rebalance(start.Add(warmup+warmup/2), warmup); n != 0 {
		t.Fatalf("moved %d clients onto a server still warming up", n)
	}

	n := f.tower.rebalance(start.Add(2*warmup), warmup)
	moves := f.moves(t)
	if n != 4 || len(moves) != 4 {
		t.Fatalf("moved %d clients (%d evictions), want 4 to even 8 over two servers", n, len(moves))
	}
	for id, m := range moves {
		if m.ServerID != "server-a" || m.Target != "server-b" {
			t.Fatalf("%s told to move %q -> %q, want server-a -> server-b", id, m.ServerID, m.Target)
		}
	}

	// Until they land the moves count on b, so the next tick moves nobody else.
	if n := f.tower.rebalance(start.Add(3*warmup), warmup); n != 0 {
		t.Fatalf("moved %d more clients while the first moves were in flight", n)
	}
	f.land(moves)
	if n := f.tower.rebalance(start.Add(4*warmup), warmup); n != 0 {
		t.Fatalf("moved %d clients in an even fleet", n)
	}
	if loads := f.loads(); loads["server-a"] != 4 || loads["server-b"] != 4 {
		t.Fatalf("loads after rebalancing = %v, want 4 and 4", loads)
	}
}

// A large imbalance is worked off a tenth of the clients per tick, never all at once.
func TestRebalanceMovesAFractionPerTick(t *testing.T) {
	f := newTestFleet(t, "server-a", "server-b")
	f.attach("server-a", 100)
	now := time.Now()
	warmup := time.Second
	f.tower.rebalance(now, warmup)

	if n := f.tower.rebalance(now.Add(warmup), warmup); n != 10 {
		t.Fatalf("first tick moved %d of 100 clients, want 10", n)
	}
}

// Draining and maintenance servers are left to their own eviction: the rebalancer
// neither fills them nor takes clients from them.
func TestRebalanceIgnoresServersThatAreNotSelectable(t *testing.T) {
	f := newTestFleet(t, "server-a", "server-b")
	f.attach("server-a", 6)
	f.servers["server-b"].setDraining()
	now := time.Now()
	f.tower.rebalance(now, time.Second)
	if n := f.tower.rebalance(now.Add(time.Second), time.Second); n != 0 {
		t.Fatalf("moved %d clients onto a draining server", n)
	}
}

// Discovery lists servers least loaded first, which is what an exporting client that
// was not told where to go takes.
func TestDiscoveryListsTheLeastLoadedServerFirst(t *testing.T) {
	f := newTestFleet(t, "server-a", "server-b", "server-c")
	f.attach("server-a", 3)
	f.attach("server-b", 1)
	f.attach("server-c", 2)

	out, err := f.tower.handleDiscoverServers(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, s := range out.Body.Servers {
		order = append(order, s.ID)
	}
	if fmt.Sprint(order) != "[server-b server-c server-a]" {
		t.Fatalf("discovery order = %v, want least loaded first", order)
	}
}

// A client that has just moved is moved again if nothing else can even the fleet out,
// as after a rolling restart where every client has moved at least once.
func TestRebalanceMovesRecentlyMovedClientsLast(t *testing.T) {
	f := newTestFleet(t, "server-a", "server-b")
	f.attach("server-a", 4)
	now := time.Now()
	f.tower.mover.moved["client-server-a-0"] = now
	f.tower.mover.moved["client-server-a-1"] = now.Add(-time.Minute)
	f.tower.rebalance(now, time.Second)

	f.tower.rebalance(now.Add(time.Second), time.Second)
	moves := f.moves(t)
	if len(moves) != 2 {
		t.Fatalf("moved %d clients, want 2", len(moves))
	}
	for _, id := range []string{"client-server-a-2", "client-server-a-3"} {
		if _, ok := moves[id]; !ok {
			t.Fatalf("moves = %v, want the clients that never moved first", moves)
		}
	}

	f.land(moves)
	// Now everyone has moved recently; an imbalance still gets fixed.
	for id := range f.wires {
		f.tower.mover.moved[id] = now
	}
	extra, _ := newTestConn("client-late", protocol.RoleClient)
	extra.setAttachedTo("server-b")
	f.tower.hub.add(extra)
	extra2, _ := newTestConn("client-late-2", protocol.RoleClient)
	extra2.setAttachedTo("server-b")
	f.tower.hub.add(extra2)
	f.tower.mover.moved["client-late"] = now
	f.tower.mover.moved["client-late-2"] = now
	if n := f.tower.rebalance(now.Add(2*time.Second), time.Second); n != 1 {
		t.Fatalf("moved %d clients, want 1 even though every client moved recently", n)
	}
}

// addMeshServer adds a server whose only endpoint is for other servers: an internal
// mesh hop that is never given to a client.
func (f *testFleet) addMeshServer(id string) *rpcConn {
	srv, _ := newTestConn(id, protocol.RoleServer)
	srv.setEndpoints([]protocol.Endpoint{{
		Transport: "webrtc", Address: id, Audience: protocol.RoleServer,
	}})
	f.tower.hub.add(srv)
	f.servers[id] = srv
	return srv
}

// A server that does not allow ingress -- because it announced allow_ingress false,
// or because no endpoint it advertises is for clients -- is never given to a client:
// discovery leaves it out, a client cannot attach to it, and neither eviction nor the
// rebalancer sends a client there. It stays selectable for the mesh.
func TestOnlyServersAllowingIngressAreGivenToClients(t *testing.T) {
	f := newTestFleet(t, "server-a", "server-b")
	denied := f.addServer("server-denied")
	denied.setIngress(false)
	f.addMeshServer("server-mesh")
	hidden := map[string]bool{"server-denied": true, "server-mesh": true}
	for id := range hidden {
		if srv := f.servers[id]; srv.allowsIngress() || srv.takesIngress() || !srv.selectable() {
			t.Fatalf("%s must be selectable for the mesh but take no ingress", id)
		}
	}
	if !f.servers["server-a"].takesIngress() {
		t.Fatal("a server with a client endpoint that allows ingress does not take it")
	}

	out, err := f.tower.handleDiscoverServers(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, srv := range out.Body.Servers {
		if hidden[srv.ID] {
			t.Fatalf("discovery listed %s, which takes no ingress", srv.ID)
		}
	}

	for id := range hidden {
		client, wire := newTestConn("client-"+id, protocol.RoleClient)
		f.tower.hub.add(client)
		payload, _ := json.Marshal(protocol.AttachRequestPayload{ServerID: id})
		f.tower.handleAttachRequest(t.Context(), client, protocol.Envelope{ID: "attach-1", Payload: payload})
		replies := wire.envelopes(t)
		if len(replies) != 1 || replies[0].Type != protocol.MsgError {
			t.Fatalf("attaching to %s got %+v, want an error", id, replies)
		}
	}

	f.attach("server-a", 6)
	for id, move := range f.drainMoves(t, "server-a") {
		if hidden[move.Target] {
			t.Fatalf("eviction sent %s to %s, which takes no ingress", id, move.Target)
		}
	}

	now := time.Now()
	f.tower.rebalance(now, time.Second)
	f.tower.rebalance(now.Add(time.Second), time.Second)
	for id, move := range f.moves(t) {
		if hidden[move.Target] {
			t.Fatalf("rebalance sent %s to %s, which takes no ingress", id, move.Target)
		}
	}
}

// A client consumer enters the mesh only through a server allowing ingress; a server
// consuming a tunnel may enter anywhere.
func TestClientsEnterOnlyThroughServersAllowingIngress(t *testing.T) {
	f := newTestFleet(t)
	exporterServer := f.addServer("server-denied")
	exporterServer.setIngress(false)
	exporter, _ := newTestConn("exporter", protocol.RoleClient)
	exporter.setAttachedTo(exporterServer.id)
	f.tower.hub.add(exporter)

	consumer, _ := newTestConn("consumer", protocol.RoleClient)
	consumer.transports = []string{"websocket"}
	if _, _, _, ok := f.tower.hub.entryServerFor(consumer, exporter.id); ok {
		t.Fatal("a client entered the mesh through a server that does not allow ingress")
	}

	// server-a forwards to the exporter's server over websocket.
	f.addServer("server-a").transports = []string{"websocket"}
	entry, _, _, ok := f.tower.hub.entryServerFor(consumer, exporter.id)
	if !ok || entry.id != "server-a" {
		t.Fatalf("entry = %v, %v; want server-a", entry, ok)
	}

	meshConsumer, _ := newTestConn("server-consumer", protocol.RoleServer)
	meshConsumer.transports = []string{"websocket"}
	if entry, _, _, ok := f.tower.hub.entryServerFor(meshConsumer, exporter.id); !ok || entry.id != exporterServer.id {
		t.Fatalf("a server consumer entry = %v, %v; want the exporter's own server", entry, ok)
	}
}

// drainMoves evicts every client off serverID and returns the moves sent.
func (f *testFleet) drainMoves(t *testing.T, serverID string) map[string]protocol.ServerEvictPayload {
	t.Helper()
	f.tower.evictClientsAttachedTo(serverID)
	return f.moves(t)
}
