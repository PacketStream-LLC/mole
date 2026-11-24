package tower

import (
	"context"
	"encoding/json"
	"sort"
	"sync"
	"time"

	"github.com/PacketStream-LLC/mole/internal/protocol"
)

// Moving an exporting client between servers is always the same hand-off: the tower
// sends it a server_evict naming where to go, the client attaches there first and only
// then lets the old session go once nothing flows through it. A drain uses it to empty
// a server that is stopping; the rebalancer uses it to fill one that has come back.
const (
	// moveTimeout is how long a move is assumed to be in flight. Until the client
	// confirms the new attachment it is counted on its target, not its source, so
	// the next tick does not move a second client to make up for it.
	moveTimeout = 30 * time.Second
	// moveMemory is how long a move is remembered. Clients moved within it are moved
	// last, so a fleet whose size keeps changing spreads the churn instead of
	// shuffling the same few clients back and forth. It never blocks a move: after a
	// rolling restart every client has just moved, and the fleet must still even out.
	moveMemory = 5 * time.Minute
	// rebalanceShare caps a tick to a tenth of the attached clients, so a server that
	// has just come back is filled over a few ticks rather than all at once.
	rebalanceShare = 10
	// rebalanceFloor is the least a tick may move, so a small fleet evens out in one
	// or two ticks instead of one client per interval.
	rebalanceFloor = 5
)

type pendingMove struct {
	from, to string
	deadline time.Time
}

// mover tracks moves in flight and when each client last moved.
type mover struct {
	mu      sync.Mutex
	pending map[string]pendingMove // client id -> move
	moved   map[string]time.Time   // client id -> last move
	// selectableSince is when each server was first seen selectable on a rebalance
	// tick. A server is only given clients once it has stayed up for a full interval.
	selectableSince map[string]time.Time
}

func newMover() *mover {
	return &mover{
		pending:         map[string]pendingMove{},
		moved:           map[string]time.Time{},
		selectableSince: map[string]time.Time{},
	}
}

// settle drops moves that have landed or timed out. Callers hold m.mu.
func (m *mover) settle(h *hub, now time.Time) {
	for clientID, move := range m.pending {
		c, ok := h.client(clientID)
		if !ok || now.After(move.deadline) || c.serverAttachment() != move.from {
			delete(m.pending, clientID)
		}
	}
	for clientID, at := range m.moved {
		if now.Sub(at) > moveMemory {
			delete(m.moved, clientID)
		}
	}
}

// serverLoads counts the exporting clients each server carries, counting a client
// that is being moved on the server it is moving to.
func (s *Server) serverLoads(servers []*rpcConn) map[string]int {
	loads := make(map[string]int, len(servers))
	for _, srv := range servers {
		loads[srv.id] = 0
	}
	s.mover.mu.Lock()
	defer s.mover.mu.Unlock()
	s.mover.settle(s.hub, time.Now())
	for _, c := range s.hub.attachedClients() {
		serverID := c.serverAttachment()
		if move, ok := s.mover.pending[c.id]; ok {
			serverID = move.to
		}
		if _, ok := loads[serverID]; ok {
			loads[serverID]++
		}
	}
	return loads
}

// byLoad orders servers least loaded first, by id among equals so the order is stable.
func byLoad(servers []*rpcConn, loads map[string]int) {
	sort.Slice(servers, func(i, j int) bool {
		if loads[servers[i].id] != loads[servers[j].id] {
			return loads[servers[i].id] < loads[servers[j].id]
		}
		return servers[i].id < servers[j].id
	})
}

// sendMove tells a client to move from one server to another and records the move.
// Callers hold s.mover.mu.
func (s *Server) sendMove(client *rpcConn, from, to string, now time.Time) bool {
	payload, _ := json.Marshal(protocol.ServerEvictPayload{ServerID: from, Target: to})
	if client.send(protocol.Envelope{Type: protocol.MsgServerEvict, Payload: payload}) != nil {
		return false
	}
	if to != "" {
		s.mover.pending[client.id] = pendingMove{from: from, to: to, deadline: now.Add(moveTimeout)}
	}
	s.mover.moved[client.id] = now
	return true
}

// evictClientsAttachedTo moves every client off a server, spreading them over the
// remaining servers that take ingress, least loaded first. With nowhere to send them the
// clients are still evicted and pick a server themselves once one appears.
func (s *Server) evictClientsAttachedTo(serverID string) int {
	var targets []*rpcConn
	for _, srv := range s.hub.ingressServers() {
		if srv.id != serverID {
			targets = append(targets, srv)
		}
	}
	loads := s.serverLoads(targets)

	now := time.Now()
	s.mover.mu.Lock()
	defer s.mover.mu.Unlock()
	evicted := 0
	for _, client := range s.hub.clientsAttachedTo(serverID) {
		to := ""
		if len(targets) > 0 {
			byLoad(targets, loads)
			to = targets[0].id
		}
		if s.sendMove(client, serverID, to, now) {
			evicted++
			if to != "" {
				loads[to]++
			}
		}
	}
	return evicted
}

// startRebalancer runs rebalance every interval until the tower stops.
func (s *Server) startRebalancer() {
	interval := s.cfg.Rebalance.Duration()
	if interval <= 0 {
		return
	}
	s.lifecycleMu.Lock()
	if s.stopped || s.rebalanceCancel != nil {
		s.lifecycleMu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	s.rebalanceCancel = cancel
	s.rebalanceDone = done
	s.lifecycleMu.Unlock()

	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				s.rebalance(now, interval)
			}
		}
	}()
}

// rebalance moves clients from the most to the least loaded server until no two
// servers differ by more than one, moving a tenth of the clients (at least
// rebalanceFloor) per call.
//
// Only servers that have taken ingress for a full interval take part, so a server
// that just came back is filled once it has proven it is staying, and one that is
// draining or in maintenance is left to its own eviction.
func (s *Server) rebalance(now time.Time, warmup time.Duration) int {
	// One tower rebalances for the whole cluster: every tower sees every agent, so two
	// doing it would move the same clients twice. The lease outlives a missed tick.
	if s.cluster != nil && !s.cluster.lead("rebalance", 3*warmup) {
		return 0
	}
	var servers []*rpcConn
	selectable := map[string]bool{}
	s.mover.mu.Lock()
	for _, srv := range s.hub.ingressServers() {
		selectable[srv.id] = true
		since, seen := s.mover.selectableSince[srv.id]
		if !seen {
			s.mover.selectableSince[srv.id] = now
			since = now
		}
		if now.Sub(since) >= warmup {
			servers = append(servers, srv)
		}
	}
	for id := range s.mover.selectableSince {
		if !selectable[id] {
			delete(s.mover.selectableSince, id)
		}
	}
	s.mover.mu.Unlock()
	if len(servers) < 2 {
		return 0
	}

	loads := s.serverLoads(servers)
	total := 0
	for _, n := range loads {
		total += n
	}
	budget := max(rebalanceFloor, total/rebalanceShare)

	s.mover.mu.Lock()
	defer s.mover.mu.Unlock()
	// Clients that may move, per server: any not already mid-move, the ones that
	// moved longest ago (or never) first.
	movable := map[string][]*rpcConn{}
	for _, c := range s.hub.attachedClients() {
		if _, busy := s.mover.pending[c.id]; busy {
			continue
		}
		movable[c.serverAttachment()] = append(movable[c.serverAttachment()], c)
	}
	for _, list := range movable {
		sort.Slice(list, func(i, j int) bool {
			ti, tj := s.mover.moved[list[i].id], s.mover.moved[list[j].id]
			if !ti.Equal(tj) {
				return ti.Before(tj)
			}
			return list[i].id < list[j].id
		})
	}

	moved := 0
	for moved < budget {
		byLoad(servers, loads)
		least := servers[0]
		// The most loaded server that still has a client free to move.
		var most *rpcConn
		for i := len(servers) - 1; i > 0; i-- {
			if len(movable[servers[i].id]) > 0 {
				most = servers[i]
				break
			}
		}
		if most == nil || loads[most.id]-loads[least.id] <= 1 {
			break
		}
		client := movable[most.id][0]
		movable[most.id] = movable[most.id][1:]
		if !s.sendMove(client, most.id, least.id, now) {
			continue
		}
		loads[most.id]--
		loads[least.id]++
		moved++
	}
	return moved
}
