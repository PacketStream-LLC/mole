package tower

import (
	"strings"
	"sync"

	"github.com/PacketStream-LLC/mole/internal/protocol"
)

// hub tracks connected agent RPC sockets. In a cluster it also holds the other
// towers' agents as remote stand-ins (see cluster.go); this tower's own socket wins
// when an agent appears in both.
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

// add registers an agent's RPC socket. One socket per id is the invariant, so an
// earlier socket for the same id, here or on another tower, is disconnected and its
// agent sees the drop. The new socket wins because a held socket may be half-open
// and would otherwise lock the real agent out of reconnecting.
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

func (h *hub) client(id string) (*rpcConn, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.lookup(h.clients, h.remoteClients, id)
}

func (h *hub) server(id string) (*rpcConn, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.lookup(h.servers, h.remoteServers, id)
}

// agent looks up either role: signaling is routed by id alone.
func (h *hub) agent(id string) (*rpcConn, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if c, ok := h.lookup(h.clients, h.remoteClients, id); ok {
		return c, true
	}
	return h.lookup(h.servers, h.remoteServers, id)
}

// allServers returns every connected server, on this tower or another.
func (h *hub) allServers() []*rpcConn {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return all(h.servers, h.remoteServers)
}

// ingressServers returns the connected servers a client may be given now.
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

// serverIDs lists the servers connected to this tower. Each tower vouches only for
// the sockets it holds.
func (h *hub) serverIDs() []string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	ids := make([]string, 0, len(h.servers))
	for id := range h.servers {
		ids = append(ids, id)
	}
	return ids
}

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

// serverForReason returns the server an exporting client is attached to, or why
// there is none. The server must still be connected to open a stream down the held
// session.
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

// A client coming in is ingress, which only a server allowing it takes. A server
// consuming a tunnel is already inside the mesh and may enter anywhere.
func entryAllowed(srv, consumer *rpcConn) bool {
	return consumer.role != protocol.RoleClient || srv.allowsIngress()
}

func (h *hub) entryServerFor(consumer *rpcConn, clientID string) (entry, exporterServer *rpcConn, reason string, ok bool) {
	exporterServer, reason, ok = h.serverForReason(clientID)
	if !ok {
		return nil, nil, reason, false
	}
	// The consumer can dial the server holding the exporter's session, so no hop.
	if _, dialable := exporterServer.pickEndpoint(consumer); dialable && entryAllowed(exporterServer, consumer) {
		return exporterServer, exporterServer, "", true
	}
	// Both legs are checked here so the second does not fail at connect time.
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
	// The exporter's server is reachable, but not by this consumer: a transport
	// mismatch, not an outage.
	return nil, nil, "the exporting client's server (" + exporterServer.id +
		") advertises no transport this consumer can dial (" +
		strings.Join(consumer.transports, ", ") + "), and no other server can bridge to it", false
}
