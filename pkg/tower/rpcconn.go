package tower

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/transport"
)

// rpcConn is the tower-side view of a single agent's RPC websocket. It
// serializes writes and dispatches inbound messages to waiters and handlers.
type rpcConn struct {
	id   string
	role protocol.Role
	// admin records that the credential which opened this socket was administrative,
	// which is what grants reach across owners.
	admin  bool
	userID string
	// endpoints are the ways this agent advertised that it can be REACHED, one per
	// transport it has open. Only a SERVER ever has any: a client does not
	// listen, so it has no address to advertise.
	//
	// Guarded by epMu because an agent may re-announce at any time (a signaling-based
	// transport only learns its address after registration), while broker requests on
	// other goroutines read it.
	epMu      sync.RWMutex
	endpoints []protocol.Endpoint
	// peerURL is where other servers reach this server directly; see
	// protocol.AnnouncePayload.PeerURL.
	peerURL string
	// attachedTo is the server id this agent (an exporting client) holds an
	// open outbound session to, or empty if it has not attached.
	//
	// This is a client's substitute for an address: the client cannot be dialed, but
	// the server on the far end of its held session can, and that server can open a
	// stream back down to it. Guarded by epMu alongside endpoints, since both answer
	// the same question of how to reach this agent.
	attachedTo  string
	maintenance bool
	// draining is set when a server announces it is shutting down. Unlike maintenance
	// it does not cut the server off: exporters already attached keep being served
	// through it until they have re-attached elsewhere, which is what makes a restart
	// lose no sessions. It lives only as long as this connection.
	draining bool
	// denyIngress is set when a server announced AllowIngress false: no client is
	// given it. Zero allows ingress, as for a server that never announced it.
	denyIngress bool
	// transports are the transports this agent can DIAL, best-first. The tower
	// intersects these with the far side's endpoints when brokering.
	transports []string
	// peerToPeer reports that this agent answers peer-to-peer (WebRTC) offers, so a
	// "direct" session may be brokered to it.
	peerToPeer bool

	// connID identifies this socket, so the towers of a cluster can tell an agent's
	// current socket from one it had before reconnecting.
	connID string
	// remote is set when this stands for a socket ANOTHER tower holds (see cluster.go).
	// Sending to it, offering to it and disconnecting it then go through that tower,
	// and its fields are the record that tower published.
	remote *remoteRef
	// changed, when set, is told after the agent's advertised state changes, so the
	// other towers of a cluster learn of it.
	changed func(*rpcConn)

	nc *transport.RPCConn
	// deadline, when the underlying socket supports it, is how a blocked read is
	// unblocked from another goroutine. See disconnect for why a Close is not enough.
	deadline readDeadliner
	writeMu  sync.Mutex
	released bool
	mu       sync.Mutex
	waiters  map[string]chan protocol.Envelope
	closed   bool
}

var errConnReleased = errors.New("tower: rpc connection already released")

func (c *rpcConn) release() {
	c.writeMu.Lock()
	c.released = true
	c.writeMu.Unlock()
}

// readDeadliner is the part of a socket disconnect needs: setting a read deadline in the
// past is the portable way to make another goroutine's blocked read return.
type readDeadliner interface {
	SetReadDeadline(t time.Time) error
}

// send writes an envelope to the agent.
func (c *rpcConn) send(env protocol.Envelope) error {
	if c.remote != nil {
		return c.remote.deliver(c, env)
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.released {
		return errConnReleased
	}
	data, err := json.Marshal(env)
	if err != nil {
		return err
	}
	return c.nc.WriteMessage(data)
}

// disconnect drops the agent's socket, so it cannot keep operating on an identity the
// tower no longer holds for it -- a deleted client, or one displaced by a second socket
// claiming the same id.
//
// Closing the websocket is not sufficient on its own, which is worth stating because it
// looks like it should be. These sockets are HIJACKED fasthttp connections, and
// fasthttp's hijacked net.Conn has a Close that does nothing unless the server was
// configured to keep hijacked connections: the real close happens when the hijack
// handler returns. So a Close here returned nil and left the connection running, and the
// agent on the far end never learned anything had happened.
//
// What actually ends it is making the read loop return, since that returns the handler.
// Expiring the read deadline is how a blocked ReadMessage is unblocked from another
// goroutine -- the read fails, serveRPC returns and deregisters the connection, and
// fasthttp closes the socket for real. The Close call is kept as well: it is what ends
// the connection for any transport whose Close is not a no-op.
//
// The lock is held throughout, and serveRPC takes it to mark the connection exited
// before its handler returns: once the handler returns fasthttp reclaims the hijacked
// socket, and touching it after that would race with the reclaim.
func (c *rpcConn) disconnect() {
	if c.remote != nil {
		c.remote.disconnect(c)
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	c.closed = true
	if c.deadline != nil {
		// In the past, so a read already blocked in the kernel returns immediately
		// rather than at some point in the future.
		_ = c.deadline.SetReadDeadline(time.Now().Add(-time.Second))
	}
	_ = c.nc.Close()
}

// exited marks a connection whose handler is returning, so a later disconnect leaves
// the reclaimed socket alone.
func (c *rpcConn) exited() {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
}

// register a waiter for a correlated reply id.
func (c *rpcConn) await(id string) chan protocol.Envelope {
	ch := make(chan protocol.Envelope, 1)
	c.mu.Lock()
	c.waiters[id] = ch
	c.mu.Unlock()
	return ch
}

// offerTimeout bounds how long the tower waits for an agent to acknowledge a
// broker offer. It is generous because the agent only has to record a ticket, and
// exceeding it means the agent is wedged rather than slow.
const offerTimeout = 10 * time.Second

// sendOfferAndWait pushes an offer of the given type and blocks until the agent
// acknowledges that it has recorded the credential.
//
// Waiting is the point. The offer and the requester's response travel on two
// independent sockets, so answering the requester immediately lets it connect before
// the far side has stored the credential -- which the far side then rejects as invalid.
// Ordering the two is what makes a brokered session reliable rather than usually fine.
//
// It serves both directions: a broker offer to the side that will serve a consumer, and
// an attach offer to a server that is about to receive an exporter.
func (c *rpcConn) sendOfferAndWait(ctx context.Context, sessionID string, payload []byte, msgType protocol.MessageType) error {
	if c.remote != nil {
		return c.remote.offer(ctx, c, protocol.Envelope{Type: msgType, ID: sessionID, Payload: payload})
	}
	ack := c.await(sessionID)
	defer c.forget(sessionID)

	if err := c.send(protocol.Envelope{
		Type:    msgType,
		ID:      sessionID,
		Payload: payload,
	}); err != nil {
		return err
	}

	select {
	case <-ack:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(offerTimeout):
		return fmt.Errorf("agent %s did not acknowledge the broker offer", c.id)
	}
}

// forget drops a waiter that will never be resolved, so a timed-out or failed
// offer does not leak an entry.
func (c *rpcConn) forget(id string) {
	c.mu.Lock()
	delete(c.waiters, id)
	c.mu.Unlock()
}

// pickEndpoint chooses how a consumer should reach this SERVER.
//
// It returns the first endpoint this agent has open that the consumer can also
// dial, honouring the consumer's own preference order (best-first). The tower does
// not parse the address it hands over -- only the transport name is meaningful here,
// which is what keeps the tower from needing to understand any transport.
//
// The consumer's role matters too: an endpoint may be meant only for other servers,
// or only for clients.
//
// Only a server has endpoints, so this is never called on a client.
func (c *rpcConn) pickEndpoint(consumer *rpcConn) (protocol.Endpoint, bool) {
	eps := c.dialableEndpoints(consumer)
	if len(eps) == 0 {
		return protocol.Endpoint{}, false
	}
	return eps[0], true
}

// dialableEndpoints lists every endpoint of this server the consumer can dial, best
// first by the consumer's preference. The first is what pickEndpoint chooses; the
// rest are what the consumer falls back to when it cannot reach that one.
func (c *rpcConn) dialableEndpoints(consumer *rpcConn) []protocol.Endpoint {
	c.epMu.RLock()
	defer c.epMu.RUnlock()
	var out []protocol.Endpoint
	for _, want := range consumer.transports {
		for _, ep := range c.endpoints {
			if ep.Transport == want && ep.UsableBy(consumer.role) {
				out = append(out, ep)
			}
		}
	}
	return out
}

// setEndpoints replaces the advertised set, so a transport that stopped listening
// disappears from discovery.
func (c *rpcConn) setEndpoints(eps []protocol.Endpoint) {
	c.epMu.Lock()
	c.endpoints = eps
	c.epMu.Unlock()
	c.notify()
}

func (c *rpcConn) setPeerURL(u string) {
	c.epMu.Lock()
	c.peerURL = u
	c.epMu.Unlock()
	c.notify()
}

func (c *rpcConn) peer() string {
	c.epMu.RLock()
	defer c.epMu.RUnlock()
	return c.peerURL
}

// setAttachedTo records which server this exporting client holds a session to.
func (c *rpcConn) setAttachedTo(serverID string) {
	c.epMu.Lock()
	c.attachedTo = serverID
	c.epMu.Unlock()
	c.notify()
}

// serverAttachment returns the server id this agent is attached to.
func (c *rpcConn) serverAttachment() string {
	c.epMu.RLock()
	defer c.epMu.RUnlock()
	return c.attachedTo
}

// endpointList returns a copy for reporting, so a reader cannot observe a torn slice.
func (c *rpcConn) endpointList() []protocol.Endpoint {
	c.epMu.RLock()
	defer c.epMu.RUnlock()
	return append([]protocol.Endpoint(nil), c.endpoints...)
}

// endpointsFor returns the endpoints an agent of the given role may use.
func (c *rpcConn) endpointsFor(role protocol.Role) []protocol.Endpoint {
	c.epMu.RLock()
	defer c.epMu.RUnlock()
	var out []protocol.Endpoint
	for _, ep := range c.endpoints {
		if ep.UsableBy(role) {
			out = append(out, ep)
		}
	}
	return out
}

// reachable reports whether this agent advertised any way to be reached at all and
// is not held out of service for maintenance. Only a server ever is.
func (c *rpcConn) reachable() bool {
	c.epMu.RLock()
	defer c.epMu.RUnlock()
	return len(c.endpoints) > 0 && !c.maintenance
}

// selectable reports whether this server may be chosen for something NEW -- a client
// attaching, or a consumer entering the mesh through it. A draining server is reachable
// (it still carries the exporters attached to it until they have moved) but is never
// chosen again.
func (c *rpcConn) selectable() bool {
	c.epMu.RLock()
	defer c.epMu.RUnlock()
	return len(c.endpoints) > 0 && !c.maintenance && !c.draining
}

// takesIngress reports whether a client may be given this server now: it allows
// ingress (see allowsIngress), and is not in maintenance or draining. Only such a
// server is discovered, attached to, or sent evicted and rebalanced clients. One that
// does not allow ingress still forwards between servers, but no client is given it.
func (c *rpcConn) takesIngress() bool {
	c.epMu.RLock()
	defer c.epMu.RUnlock()
	return !c.maintenance && !c.draining && c.allowsIngressLocked()
}

// allowsIngress reports whether this server takes clients at all, whatever its state:
// it did not announce AllowIngress false, and advertises an endpoint for clients. It
// is what users are shown; any other server is an internal mesh hop only callers with
// global reach (an admin or M2M) see.
func (c *rpcConn) allowsIngress() bool {
	c.epMu.RLock()
	defer c.epMu.RUnlock()
	return c.allowsIngressLocked()
}

func (c *rpcConn) setIngress(allow bool) {
	c.epMu.Lock()
	c.denyIngress = !allow
	c.epMu.Unlock()
	c.notify()
}

func (c *rpcConn) allowsIngressLocked() bool {
	if c.denyIngress {
		return false
	}
	for _, ep := range c.endpoints {
		if ep.UsableBy(protocol.RoleClient) {
			return true
		}
	}
	return false
}

// setDraining marks a server that announced it is shutting down.
func (c *rpcConn) setDraining() {
	c.epMu.Lock()
	c.draining = true
	c.epMu.Unlock()
	c.notify()
}

func (c *rpcConn) isDraining() bool {
	c.epMu.RLock()
	defer c.epMu.RUnlock()
	return c.draining
}

func (c *rpcConn) setMaintenance(maintenance bool) {
	if c.remote != nil {
		c.remote.setMaintenance(c, maintenance)
	}
	c.epMu.Lock()
	c.maintenance = maintenance
	c.epMu.Unlock()
	c.notify()
}

// notify tells the cluster this agent's advertised state changed. A remote stand-in
// never notifies: the tower holding the socket publishes its state.
func (c *rpcConn) notify() {
	if c.remote == nil && c.changed != nil {
		c.changed(c)
	}
}

func (c *rpcConn) inMaintenance() bool {
	c.epMu.RLock()
	defer c.epMu.RUnlock()
	return c.maintenance
}

// canDial reports whether this agent listed the named transport among those it can
// dial. It is how the tower decides whether a peer-to-peer path is even possible
// before trying to broker one.
func (c *rpcConn) canDial(name string) bool {
	for _, t := range c.transports {
		if t == name {
			return true
		}
	}
	return false
}

// p2pEndpoint returns the endpoint a consumer should use to reach this exporting
// client peer-to-peer, which is its WebRTC signaling id rather than any address.
//
// The exporting client answers offers on its tower signaling channel, so its agent id
// is the whole address -- exactly what the WebRTC transport advertises for itself.
func (c *rpcConn) p2pEndpoint() protocol.Endpoint {
	return protocol.Endpoint{Transport: transport.NameWebRTC, Address: c.id}
}

// resolve delivers a reply to a waiting caller, returning true if delivered.
func (c *rpcConn) resolve(env protocol.Envelope) bool {
	c.mu.Lock()
	ch, ok := c.waiters[env.ID]
	if ok {
		delete(c.waiters, env.ID)
	}
	c.mu.Unlock()
	if ok {
		ch <- env
	}
	return ok
}
