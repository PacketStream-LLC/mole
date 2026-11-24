package tower

import (
	"strings"
	"sync"

	"github.com/PacketStream-LLC/mole/internal/protocol"
)

// hub tracks connected agent RPC sockets and pending brokered sessions.
//
// In a cluster it also holds the agents connected to the OTHER towers, as remote
// stand-ins (see cluster.go). Lookups and listings see both, preferring this tower's
// own socket when an agent briefly appears in both while it moves.
type hub struct {
	mu      sync.RWMutex
	clients map[string]*rpcConn // client_id -> rpc
	servers map[string]*rpcConn // server_id -> rpc

	remoteClients map[string]*rpcConn
	remoteServers map[string]*rpcConn
}

func newHub() *hub {
	return &hub{
		clients:       make(map[string]*rpcConn),
		servers:       make(map[string]*rpcConn),
		remoteClients: make(map[string]*rpcConn),
		remoteServers: make(map[string]*rpcConn),
	}
}

// lookup finds an agent here first, then on another tower. Callers hold h.mu.
func (h *hub) lookup(local, remote map[string]*rpcConn, id string) (*rpcConn, bool) {
	if c, ok := local[id]; ok {
		return c, true
	}
	c, ok := remote[id]
	return c, ok
}

// all lists every agent of one role across the cluster. Callers hold h.mu.
func all(local, remote map[string]*rpcConn) []*rpcConn {
	out := make([]*rpcConn, 0, len(local)+len(remote))
	for _, c := range local {
		out = append(out, c)
	}
	for id, c := range remote {
		if _, shadowed := local[id]; !shadowed {
			out = append(out, c)
		}
	}
	return out
}

// local returns the sockets this tower holds.
func (h *hub) local() []*rpcConn {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]*rpcConn, 0, len(h.clients)+len(h.servers))
	for _, conns := range []map[string]*rpcConn{h.clients, h.servers} {
		for _, c := range conns {
			out = append(out, c)
		}
	}
	return out
}

// localByKey returns a socket this tower holds by its presence key.
func (h *hub) localByKey(key string) (*rpcConn, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, conns := range []map[string]*rpcConn{h.clients, h.servers} {
		for _, c := range conns {
			if presenceKey(c.role, c.id) == key {
				return c, true
			}
		}
	}
	return nil, false
}

func (h *hub) remoteMap(role protocol.Role) map[string]*rpcConn {
	if role == protocol.RoleServer {
		return h.remoteServers
	}
	return h.remoteClients
}

// setRemote records another tower's agent.
func (h *hub) setRemote(c *rpcConn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.remoteMap(c.role)[c.id] = c
}

// removeRemote forgets another tower's agent, unless what is recorded is a newer
// socket than the one that went away.
func (h *hub) removeRemote(key, connID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, m := range []map[string]*rpcConn{h.remoteClients, h.remoteServers} {
		for id, c := range m {
			if presenceKey(c.role, id) == key && c.connID == connID {
				delete(m, id)
			}
		}
	}
}

// replaceRemote installs a full view of the other towers' agents.
func (h *hub) replaceRemote(conns []*rpcConn) {
	clients := make(map[string]*rpcConn)
	servers := make(map[string]*rpcConn)
	for _, c := range conns {
		if c.role == protocol.RoleServer {
			servers[c.id] = c
		} else {
			clients[c.id] = c
		}
	}
	h.mu.Lock()
	h.remoteClients, h.remoteServers = clients, servers
	h.mu.Unlock()
}

// add registers an agent's RPC socket, replacing any socket already held for that id.
//
// One socket per id is the invariant everything else here depends on: the tower reaches
// an agent by looking its id up in one of these maps, so two live sockets for one id
// would make "which one" a matter of who connected last.
//
// A displaced socket is CLOSED rather than merely dropped from the map, which is the
// difference between a visible failure and a silent one. Dropping it alone left the
// previous agent connected and believing it was reachable while the tower could no
// longer find it -- and since remove() matches on the pointer, the replacement's own
// disconnect then cleared the entry entirely, so every tunnel that agent served stayed
// dark with nothing anywhere reporting a problem. Closing it makes the displaced agent
// observe the drop instead, which is something it can act on rather than something it
// cannot see: client.Run selects on the RPC closing and returns an error, so `mole
// daemon` exits and a service manager restarts it.
//
// Replacing rather than REFUSING the new socket is deliberate, and it is the safe
// direction of the two. A socket the tower still holds is not evidence the agent is
// alive: a client that lost power or had its network dropped leaves a half-open
// connection here that produces no read error until the OS gives up on it, which can be
// many minutes. Refusing would make that stale entry lock the real agent out of
// reconnecting for exactly as long -- turning the common case (an agent coming back)
// into the failure, to protect against a case that means somebody duplicated a state
// file. Consumers no longer collide here at all: see the ephemeral identity in
// pkg/cli/client.go.
//
// In a cluster the rule spans towers: a socket for the same agent held by another tower
// is displaced too, by asking that tower to drop it.
func (h *hub) add(c *rpcConn) {
	h.mu.Lock()
	var displaced []*rpcConn
	switch c.role {
	case "client":
		if prev, ok := h.clients[c.id]; ok && prev != c {
			displaced = append(displaced, prev)
		}
		h.clients[c.id] = c
	case "server":
		if prev, ok := h.servers[c.id]; ok && prev != c {
			displaced = append(displaced, prev)
		}
		h.servers[c.id] = c
	}
	if prev, ok := h.remoteMap(c.role)[c.id]; ok {
		displaced = append(displaced, prev)
		delete(h.remoteMap(c.role), c.id)
	}
	h.mu.Unlock()

	// Outside the lock: the displaced socket's own read loop calls remove() when the
	// close lands, and that wants this mutex.
	for _, d := range displaced {
		d.disconnect()
	}
}

func (h *hub) remove(c *rpcConn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch c.role {
	case "client":
		if h.clients[c.id] == c {
			delete(h.clients, c.id)
		}
	case "server":
		if h.servers[c.id] == c {
			delete(h.servers, c.id)
		}
	}
}

func (h *hub) disconnectUser(userID string) int {
	if userID == "" {
		return 0
	}
	h.mu.RLock()
	var owned []*rpcConn
	for _, conns := range []map[string]*rpcConn{h.clients, h.servers, h.remoteClients, h.remoteServers} {
		for _, c := range conns {
			if c.userID == userID {
				owned = append(owned, c)
			}
		}
	}
	h.mu.RUnlock()

	for _, c := range owned {
		c.disconnect()
	}
	return len(owned)
}

// client returns the live RPC socket for an exporting client, if connected.
func (h *hub) client(id string) (*rpcConn, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.lookup(h.clients, h.remoteClients, id)
}

// server returns the live RPC socket for a server, if connected.
func (h *hub) server(id string) (*rpcConn, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.lookup(h.servers, h.remoteServers, id)
}

// agent returns the live RPC socket for an agent of either role.
//
// Signaling is routed by id alone: a WebRTC peer is identified by who it is, not by
// whether it happens to be a client or a server.
func (h *hub) agent(id string) (*rpcConn, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if c, ok := h.lookup(h.clients, h.remoteClients, id); ok {
		return c, true
	}
	return h.lookup(h.servers, h.remoteServers, id)
}

// ingressServers returns every connected server a client may be given now: one that
// allows ingress, and is not in maintenance or draining.
func (h *hub) ingressServers() []*rpcConn {
	h.mu.RLock()
	defer h.mu.RUnlock()
	var out []*rpcConn
	for _, s := range all(h.servers, h.remoteServers) {
		if s.takesIngress() {
			out = append(out, s)
		}
	}
	return out
}

// ingressServerIDs returns the id of every connected server that allows ingress,
// whatever its state: the servers users are shown.
func (h *hub) ingressServerIDs() []string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	var out []string
	for _, s := range all(h.servers, h.remoteServers) {
		if s.allowsIngress() {
			out = append(out, s.id)
		}
	}
	return out
}

// disconnectAll drops every socket this tower holds.
func (h *hub) disconnectAll() {
	h.mu.RLock()
	var all []*rpcConn
	for _, conns := range []map[string]*rpcConn{h.clients, h.servers} {
		for _, c := range conns {
			all = append(all, c)
		}
	}
	h.mu.RUnlock()
	for _, c := range all {
		c.disconnect()
	}
}

// serverIDs returns the id of every server connected to THIS tower. Each tower vouches
// only for the sockets it holds.
func (h *hub) serverIDs() []string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	ids := make([]string, 0, len(h.servers))
	for id := range h.servers {
		ids = append(ids, id)
	}
	return ids
}

// attachedClients returns every connected client that holds a session to a server.
func (h *hub) attachedClients() []*rpcConn {
	h.mu.RLock()
	defer h.mu.RUnlock()
	var attached []*rpcConn
	for _, client := range all(h.clients, h.remoteClients) {
		if client.serverAttachment() != "" {
			attached = append(attached, client)
		}
	}
	return attached
}

func (h *hub) clientsAttachedTo(serverID string) []*rpcConn {
	h.mu.RLock()
	defer h.mu.RUnlock()
	var attached []*rpcConn
	for _, client := range all(h.clients, h.remoteClients) {
		if client.serverAttachment() == serverID {
			attached = append(attached, client)
		}
	}
	return attached
}

// serverForReason returns the server an exporting client holds its outbound session
// to, if that client is connected and attached and the server is still connected,
// and otherwise reports WHY there is none.
//
// Both halves matter: the client's attachment names a server, and that server must
// still be here to open a stream back down the held session.
//
// The reasons are genuinely different problems with different fixes -- the exporting
// client is offline, or it is online but has attached to nothing, or the server it
// attached to has gone away -- and collapsing them into "no server available" leaves an
// operator to guess which. A consumer is told the same thing either way, since it may not
// learn about other owners' agents; the distinction is for the tower's own diagnostics.
func (h *hub) serverForReason(clientID string) (*rpcConn, string, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	c, ok := h.lookup(h.clients, h.remoteClients, clientID)
	if !ok {
		return nil, "the exporting client is not connected", false
	}
	serverID := c.serverAttachment()
	if serverID == "" {
		return nil, "the exporting client is connected but has not attached to a server, " +
			"so nothing can carry its tunnels", false
	}
	s, ok := h.lookup(h.servers, h.remoteServers, serverID)
	if !ok {
		return nil, "the server the exporting client attached to (" + serverID +
			") is no longer connected", false
	}
	if s.inMaintenance() {
		return nil, "the server the exporting client attached to (" + serverID +
			") is in maintenance, and the client has not re-attached elsewhere yet", false
	}
	if !s.reachable() {
		return nil, "the server the exporting client attached to (" + serverID +
			") advertises no reachable endpoint, so it cannot carry a session", false
	}
	return s, "", true
}

// entryServerFor picks which server a CONSUMER should be pointed at in order to reach
// the given exporting client, preferring one that needs no mesh hop.
//
// It returns the entry server the consumer dials and, when that is not the server
// holding the exporter's session, the peer it has to forward to. Both are needed
// together because the choice is one decision: whether the near server can serve the
// session itself, and if not, which far server it must hand it to.
//
// The exporter's own server is preferred whenever the consumer can dial it, so the
// common case costs nothing. A mesh hop is a fallback for when it cannot -- the two
// servers may share a transport the consumer does not have, which is exactly the
// situation where forwarding is the only path there is.
// It also returns why, when there is no path, so the tower can log something more
// actionable than the message a consumer is given.
// entryAllowed reports whether consumer may enter the mesh through srv. A client
// coming in is ingress, which only a server allowing it takes; a server consuming a
// tunnel is already inside the mesh and may enter anywhere.
func entryAllowed(srv, consumer *rpcConn) bool {
	return consumer.role != protocol.RoleClient || srv.allowsIngress()
}

func (h *hub) entryServerFor(consumer *rpcConn, clientID string) (entry, exporterServer *rpcConn, reason string, ok bool) {
	exporterServer, reason, ok = h.serverForReason(clientID)
	if !ok {
		return nil, nil, reason, false
	}
	// Direct: the consumer can dial the server that holds the exporter's session. No
	// hop, no extra round trip, unchanged from before the mesh existed.
	if _, dialable := exporterServer.pickEndpoint(consumer); dialable && entryAllowed(exporterServer, consumer) {
		return exporterServer, exporterServer, "", true
	}
	// Otherwise look for a server the consumer CAN dial which can in turn dial the
	// exporter's server. Both legs have to work, so both are checked here rather than
	// leaving the second to fail at connect time.
	h.mu.RLock()
	defer h.mu.RUnlock()
	// Compared by id: in a cluster the record standing for a remote server is replaced
	// whenever it changes, so two lookups need not return the same pointer.
	for _, cand := range all(h.servers, h.remoteServers) {
		if cand.id == exporterServer.id || !cand.selectable() || !entryAllowed(cand, consumer) {
			continue
		}
		if _, dialable := cand.pickEndpoint(consumer); !dialable {
			continue
		}
		if _, forwardable := exporterServer.pickEndpoint(cand); !forwardable {
			continue
		}
		return cand, exporterServer, "", true
	}
	// The exporter's server exists and is reachable, but not by this consumer, and no
	// other server can bridge the two. That is a transport mismatch, which is a
	// different problem from anything being offline: a consumer that can only dial
	// websocket cannot reach a TCP-only server.
	return nil, nil, "the exporting client's server (" + exporterServer.id +
		") advertises no transport this consumer can dial (" +
		strings.Join(consumer.transports, ", ") + "), and no other server can bridge to it", false
}
