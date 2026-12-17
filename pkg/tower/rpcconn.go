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

// rpcConn is the tower-side view of one agent's RPC websocket.
type rpcConn struct {
	id   string
	role protocol.Role
	// admin comes from the credential that opened the socket and grants reach across owners.
	admin  bool
	userID string
	// endpoints is how this agent can be reached, one per open transport. Only a server
	// has any. Guarded by epMu: an agent may re-announce at any time.
	epMu      sync.RWMutex
	endpoints []protocol.Endpoint
	// peerURL is where other servers reach this server directly; see
	// protocol.AnnouncePayload.PeerURL.
	peerURL string
	// attachedTo is the server an exporting client holds its outbound session to, or
	// empty. Guarded by epMu.
	attachedTo  string
	maintenance bool
	// draining marks a server that is shutting down. Unlike maintenance it keeps serving
	// the exporters attached to it until they re-attach elsewhere.
	draining bool
	// denyIngress is set when a server announced AllowIngress false. The zero value
	// allows ingress.
	denyIngress bool
	// transports are the transports this agent can dial, best first.
	transports []string
	// peerToPeer means the agent answers WebRTC offers, so a direct session may be
	// brokered to it.
	peerToPeer bool
	// datagrams means the agent can serve and consume "udp" tunnels.
	datagrams bool

	// connID tells an agent's current socket from one it had before reconnecting.
	connID string
	// remote is set when another tower holds the socket (see cluster.go). Sends, offers
	// and disconnects then go through that tower.
	remote *remoteRef
	// changed, when set, is called after the advertised state changes so the other
	// towers learn of it.
	changed func(*rpcConn)

	nc *transport.RPCConn
	// deadline unblocks a blocked read from another goroutine; see disconnect.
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

// A read deadline in the past is the portable way to make another goroutine's blocked
// read return.
type readDeadliner interface {
	SetReadDeadline(t time.Time) error
}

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

// disconnect drops the agent's socket. These are hijacked fasthttp connections whose
// Close does nothing until the handler returns, so the read deadline is expired to
// make serveRPC return. The lock is held throughout and exited takes it, so the
// socket is not touched after fasthttp reclaims it.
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
		// In the past, so a read already blocked returns immediately.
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

func (c *rpcConn) await(id string) chan protocol.Envelope {
	ch := make(chan protocol.Envelope, 1)
	c.mu.Lock()
	c.waiters[id] = ch
	c.mu.Unlock()
	return ch
}

// offerTimeout bounds the wait for an offer ack. The agent only has to record a
// ticket, so exceeding it means the agent is wedged.
const offerTimeout = 10 * time.Second

// sendOfferAndWait pushes an offer and blocks until the agent acknowledges that it
// recorded the credential. The offer and the requester's response travel on separate
// sockets, so without the wait the requester could connect before the credential is
// stored.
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

// pickEndpoint returns the first endpoint of this server the consumer can dial, in
// the consumer's preference order.
func (c *rpcConn) pickEndpoint(consumer *rpcConn) (protocol.Endpoint, bool) {
	eps := c.dialableEndpoints(consumer)
	if len(eps) == 0 {
		return protocol.Endpoint{}, false
	}
	return eps[0], true
}

// dialableEndpoints lists the endpoints of this server the consumer can dial, best
// first by the consumer's preference. Those after the first are fallbacks.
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

func (c *rpcConn) setAttachedTo(serverID string) {
	c.epMu.Lock()
	c.attachedTo = serverID
	c.epMu.Unlock()
	c.notify()
}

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

// reachable reports whether a server advertises an endpoint and is not in maintenance.
func (c *rpcConn) reachable() bool {
	c.epMu.RLock()
	defer c.epMu.RUnlock()
	return len(c.endpoints) > 0 && !c.maintenance
}

// selectable reports whether this server may be chosen for something new. A draining
// server is reachable but never chosen again.
func (c *rpcConn) selectable() bool {
	c.epMu.RLock()
	defer c.epMu.RUnlock()
	return len(c.endpoints) > 0 && !c.maintenance && !c.draining
}

// takesIngress reports whether a client may be given this server now: it allows
// ingress and is neither in maintenance nor draining.
func (c *rpcConn) takesIngress() bool {
	c.epMu.RLock()
	defer c.epMu.RUnlock()
	return !c.maintenance && !c.draining && c.allowsIngressLocked()
}

// allowsIngress reports whether this server takes clients at all, whatever its
// state. One that does not is a mesh hop only callers with global reach see.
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

func (c *rpcConn) canDial(name string) bool {
	for _, t := range c.transports {
		if t == name {
			return true
		}
	}
	return false
}

// The exporting client answers offers on its tower signaling channel, so its agent id
// is the whole address.
func (c *rpcConn) p2pEndpoint() protocol.Endpoint {
	return protocol.Endpoint{Transport: transport.NameWebRTC, Address: c.id}
}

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
