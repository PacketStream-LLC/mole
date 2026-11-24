package tower

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/valkey-io/valkey-go"

	"github.com/PacketStream-LLC/mole/internal/logs"
	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/pkg/config"
)

// Several towers serve one deployment by sharing a valkey. An agent's RPC socket is
// held by exactly one tower, so what the others need is (a) to know the agent is
// connected and what it advertised, and (b) a way to send it something. Both go
// through valkey:
//
//   - presence: every tower writes a record per agent it holds into one hash, and
//     announces each change on an events channel. Every tower keeps the others' records
//     in its hub as remote agents, so brokering, discovery and listings see the whole
//     deployment, not the part connected to the tower that answered.
//   - routing: every tower subscribes to a channel of its own. Sending to a remote agent
//     publishes there, and the tower holding the socket writes it. An offer that has to
//     be acknowledged travels the same way and the acknowledgement comes back on the
//     asking tower's channel.
//
// A tower's records are only believed while it keeps its heartbeat in the nodes hash,
// so a tower that dies without cleaning up takes its agents with it once the heartbeat
// lapses. Every key shares one hash tag, so on a valkey cluster they live in one slot
// and the scripts below may touch several.

const (
	// clusterHeartbeat is how often a tower renews its liveness, and clusterNodeTTL how
	// long that renewal holds. A tower that misses a few in a row is taken for dead.
	clusterHeartbeat = 2 * time.Second
	clusterNodeTTL   = 10 * time.Second
	// clusterResync is how often a tower rebuilds its view of the others from the
	// presence hash. The events keep the view current between resyncs; the resync is
	// what repairs anything an event missed, since pub/sub delivers at most once.
	clusterResync = 5 * time.Second
	// clusterOpTimeout bounds a single valkey round trip.
	clusterOpTimeout = 3 * time.Second
)

// presenceRecord is an agent as the tower holding its socket describes it.
type presenceRecord struct {
	Node string `json:"node"`
	// Conn identifies the socket, so a tower removing a record it held does not remove
	// the one written for the same agent's newer socket on another tower.
	Conn        string              `json:"conn"`
	ID          string              `json:"id"`
	Role        protocol.Role       `json:"role"`
	Admin       bool                `json:"admin,omitempty"`
	UserID      string              `json:"user_id,omitempty"`
	Endpoints   []protocol.Endpoint `json:"endpoints,omitempty"`
	PeerURL     string              `json:"peer_url,omitempty"`
	AttachedTo  string              `json:"attached_to,omitempty"`
	Maintenance bool                `json:"maintenance,omitempty"`
	Draining    bool                `json:"draining,omitempty"`
	Transports  []string            `json:"transports,omitempty"`
	PeerToPeer  bool                `json:"p2p,omitempty"`
	DenyIngress bool                `json:"deny_ingress,omitempty"`
}

func presenceKey(role protocol.Role, id string) string { return string(role) + ":" + id }

// clusterMessage is everything towers say to one another.
type clusterMessage struct {
	Type string `json:"type"`
	// From is the tower that sent it.
	From string `json:"from"`

	// presence / gone
	Record *presenceRecord `json:"record,omitempty"`
	Key    string          `json:"key,omitempty"`
	Conn   string          `json:"conn,omitempty"`

	// deliver / offer
	Envelope *protocol.Envelope `json:"envelope,omitempty"`
	// offer / reply
	Request string `json:"request,omitempty"`
	Error   string `json:"error,omitempty"`

	// maintenance
	On bool `json:"on,omitempty"`
}

const (
	msgPresence    = "presence"
	msgGone        = "gone"
	msgDeliver     = "deliver"
	msgOffer       = "offer"
	msgReply       = "reply"
	msgDisconnect  = "disconnect"
	msgMaintenance = "maintenance"
)

// cluster is one tower's membership in a multi-tower deployment.
type cluster struct {
	client valkey.Client
	// sub carries only the subscription. A connection in subscribe mode takes no other
	// command under RESP2, so keeping it apart works on every valkey and Redis.
	sub    valkey.Client
	node   string
	prefix string
	hub    *hub

	mu      sync.Mutex
	pending map[string]chan string // offer request id -> error ("" = acknowledged)

	cancel context.CancelFunc
	done   chan struct{}
}

func newCluster(cfg config.ValkeyConfig, h *hub) (*cluster, error) {
	if len(cfg.InitAddress) == 0 {
		return nil, nil
	}
	opt := valkey.ClientOption{
		InitAddress: cfg.InitAddress,
		Username:    cfg.Username,
		Password:    cfg.Password,
		// Every read here wants the current value; client-side caching would only
		// add a way to read a stale one.
		DisableCache: true,
	}
	client, err := valkey.NewClient(opt)
	if err != nil {
		return nil, fmt.Errorf("tower: connect to valkey: %w", err)
	}
	sub, err := valkey.NewClient(opt)
	if err != nil {
		client.Close()
		return nil, fmt.Errorf("tower: connect to valkey: %w", err)
	}
	prefix := cfg.KeyPrefix
	if prefix == "" {
		prefix = config.DefaultValkeyKeyPrefix
	}
	return &cluster{
		client:  client,
		sub:     sub,
		node:    newNodeID(),
		prefix:  prefix,
		hub:     h,
		pending: make(map[string]chan string),
	}, nil
}

// newNodeID names this tower process. The hostname makes it readable; the random part
// keeps a restarted pod with the same name from being taken for its predecessor.
func newNodeID() string {
	host, _ := os.Hostname()
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	if host == "" {
		return hex.EncodeToString(b)
	}
	return host + "-" + hex.EncodeToString(b)
}

// newConnID names one RPC socket.
func newConnID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// The hash tag keeps every key in one slot of a valkey cluster.
func (c *cluster) key(parts ...string) string {
	k := "{" + c.prefix + "}"
	for _, p := range parts {
		k += ":" + p
	}
	return k
}

func (c *cluster) presenceHash() string        { return c.key("presence") }
func (c *cluster) nodesHash() string           { return c.key("nodes") }
func (c *cluster) eventsChannel() string       { return c.key("events") }
func (c *cluster) nodeChannel(n string) string { return c.key("node", n) }

func opContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), clusterOpTimeout)
}

// start joins the cluster: heartbeat, the two subscriptions and the periodic resync.
// It returns once the heartbeat is written and the view of the others filled, so a
// tower never serves agents before the others would believe its records. Anything
// published before the subscription is up is repaired by the next resync.
func (c *cluster) start() error {
	if err := c.heartbeat(); err != nil {
		return fmt.Errorf("tower: join cluster: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.cancel = cancel
	c.done = make(chan struct{})
	go func() {
		defer close(c.done)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			c.subscribe(ctx)
		}()
		go func() {
			defer wg.Done()
			c.maintain(ctx)
		}()
		wg.Wait()
	}()
	// The view of the other towers is filled once before serving, so the first broker
	// does not miss an agent only because the first resync has not run.
	c.resync()
	logs.Debugf("cluster: joined as %s (prefix %q)", c.node, c.prefix)
	return nil
}

// stop leaves the cluster: the tower's own records and heartbeat go, so the others
// drop its agents at once instead of waiting out the heartbeat.
func (c *cluster) stop() {
	if c.cancel != nil {
		c.cancel()
		<-c.done
	}
	ctx, cancel := opContext()
	defer cancel()
	for _, conn := range c.hub.local() {
		c.removeRecord(ctx, conn)
	}
	_ = c.client.Do(ctx, c.client.B().Hdel().Key(c.nodesHash()).Field(c.node).Build()).Error()
	c.close()
}

// close releases the valkey connections.
func (c *cluster) close() {
	c.sub.Close()
	c.client.Close()
}

func (c *cluster) heartbeat() error {
	ctx, cancel := opContext()
	defer cancel()
	expires := strconv.FormatInt(time.Now().Add(clusterNodeTTL).UnixMilli(), 10)
	return c.client.Do(ctx, c.client.B().Hset().Key(c.nodesHash()).FieldValue().
		FieldValue(c.node, expires).Build()).Error()
}

func (c *cluster) maintain(ctx context.Context) {
	beat := time.NewTicker(clusterHeartbeat)
	defer beat.Stop()
	sync := time.NewTicker(clusterResync)
	defer sync.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-beat.C:
			if err := c.heartbeat(); err != nil {
				logs.Warnf("cluster: heartbeat: %v", err)
			}
		case <-sync.C:
			c.resync()
		}
	}
}

// subscribe listens on the events channel and this tower's own channel until ctx ends,
// reconnecting after an error. Every reconnect is followed by a resync, since whatever
// was published while it was down is gone.
func (c *cluster) subscribe(ctx context.Context) {
	for ctx.Err() == nil {
		cmd := c.sub.B().Subscribe().Channel(c.eventsChannel(), c.nodeChannel(c.node)).Build()
		err := c.sub.Receive(ctx, cmd, func(m valkey.PubSubMessage) {
			var msg clusterMessage
			if json.Unmarshal([]byte(m.Message), &msg) != nil || msg.From == c.node {
				return
			}
			c.handle(msg)
		})
		if ctx.Err() != nil {
			return
		}
		logs.Warnf("cluster: subscription ended: %v; resubscribing", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
		c.resync()
	}
}

func (c *cluster) publish(channel string, msg clusterMessage) error {
	msg.From = c.node
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	ctx, cancel := opContext()
	defer cancel()
	return c.client.Do(ctx, c.client.B().Publish().Channel(channel).Message(string(data)).Build()).Error()
}

// handle acts on a message from another tower.
func (c *cluster) handle(msg clusterMessage) {
	switch msg.Type {
	case msgPresence:
		if msg.Record != nil && msg.Record.Node != c.node {
			c.hub.setRemote(c.remoteConn(*msg.Record))
		}
	case msgGone:
		c.hub.removeRemote(msg.Key, msg.Conn)
	case msgDeliver:
		if conn, ok := c.hub.localByKey(msg.Key); ok && msg.Envelope != nil {
			_ = conn.send(*msg.Envelope)
		}
	case msgOffer:
		go c.serveOffer(msg)
	case msgReply:
		c.mu.Lock()
		ch, ok := c.pending[msg.Request]
		delete(c.pending, msg.Request)
		c.mu.Unlock()
		if ok {
			ch <- msg.Error
		}
	case msgDisconnect:
		if conn, ok := c.hub.localByKey(msg.Key); ok && (msg.Conn == "" || conn.connID == msg.Conn) {
			conn.disconnect()
		}
	case msgMaintenance:
		if conn, ok := c.hub.localByKey(msg.Key); ok {
			conn.setMaintenance(msg.On)
		}
	}
}

// serveOffer hands another tower's offer to the agent this tower holds and sends the
// outcome back.
func (c *cluster) serveOffer(msg clusterMessage) {
	reply := clusterMessage{Type: msgReply, Request: msg.Request}
	conn, ok := c.hub.localByKey(msg.Key)
	switch {
	case !ok:
		reply.Error = "the agent is not connected to this tower"
	case msg.Envelope == nil:
		reply.Error = "offer carries no envelope"
	default:
		ctx, cancel := context.WithTimeout(context.Background(), offerTimeout)
		err := conn.sendOfferAndWait(ctx, msg.Envelope.ID, msg.Envelope.Payload, msg.Envelope.Type)
		cancel()
		if err != nil {
			reply.Error = err.Error()
		}
	}
	_ = c.publish(c.nodeChannel(msg.From), reply)
}

// record describes a socket this tower holds.
func (c *cluster) record(conn *rpcConn) presenceRecord {
	conn.epMu.RLock()
	defer conn.epMu.RUnlock()
	return presenceRecord{
		Node:        c.node,
		Conn:        conn.connID,
		ID:          conn.id,
		Role:        conn.role,
		Admin:       conn.admin,
		UserID:      conn.userID,
		Endpoints:   append([]protocol.Endpoint(nil), conn.endpoints...),
		PeerURL:     conn.peerURL,
		AttachedTo:  conn.attachedTo,
		Maintenance: conn.maintenance,
		Draining:    conn.draining,
		Transports:  conn.transports,
		PeerToPeer:  conn.peerToPeer,
		DenyIngress: conn.denyIngress,
	}
}

// announce writes a held socket's record and tells the other towers.
func (c *cluster) announce(conn *rpcConn) {
	rec := c.record(conn)
	data, err := json.Marshal(rec)
	if err != nil {
		return
	}
	ctx, cancel := opContext()
	defer cancel()
	if err := c.client.Do(ctx, c.client.B().Hset().Key(c.presenceHash()).FieldValue().
		FieldValue(presenceKey(rec.Role, rec.ID), string(data)).Build()).Error(); err != nil {
		logs.Warnf("cluster: write presence of %s %s: %v", rec.Role, rec.ID, err)
	}
	if err := c.publish(c.eventsChannel(), clusterMessage{Type: msgPresence, Record: &rec}); err != nil {
		logs.Warnf("cluster: announce %s %s: %v", rec.Role, rec.ID, err)
	}
}

// removeIfOwn deletes a presence field only while it still names the given socket.
var removeIfOwn = valkey.NewLuaScript(`
local v = redis.call('HGET', KEYS[1], ARGV[1])
if v and cjson.decode(v)['conn'] == ARGV[2] then
  return redis.call('HDEL', KEYS[1], ARGV[1])
end
return 0`)

func (c *cluster) removeRecord(ctx context.Context, conn *rpcConn) {
	key := presenceKey(conn.role, conn.id)
	_ = removeIfOwn.Exec(ctx, c.client, []string{c.presenceHash()}, []string{key, conn.connID}).Error()
}

// withdraw removes a socket this tower no longer holds and tells the other towers.
func (c *cluster) withdraw(conn *rpcConn) {
	ctx, cancel := opContext()
	defer cancel()
	c.removeRecord(ctx, conn)
	_ = c.publish(c.eventsChannel(), clusterMessage{
		Type: msgGone, Key: presenceKey(conn.role, conn.id), Conn: conn.connID,
	})
}

// displace tells the tower holding an agent's older socket to drop it, when the agent
// has connected again here. It is the cluster half of hub.add's one-socket rule.
func (c *cluster) displace(old *rpcConn) {
	if old.remote == nil {
		return
	}
	_ = c.publish(c.nodeChannel(old.remote.node), clusterMessage{
		Type: msgDisconnect, Key: presenceKey(old.role, old.id), Conn: old.connID,
	})
}

// resync rebuilds the view of the other towers from the presence hash, drops what dead
// towers left behind, and rewrites this tower's own records in case a valkey failover
// or another tower's cleanup lost them.
func (c *cluster) resync() {
	ctx, cancel := opContext()
	defer cancel()
	nodes, err := c.client.Do(ctx, c.client.B().Hgetall().Key(c.nodesHash()).Build()).AsStrMap()
	if err != nil {
		logs.Warnf("cluster: read nodes: %v", err)
		return
	}
	now := time.Now().UnixMilli()
	alive := map[string]bool{c.node: true}
	for node, exp := range nodes {
		ms, err := strconv.ParseInt(exp, 10, 64)
		if err == nil && ms > now {
			alive[node] = true
			continue
		}
		_ = c.client.Do(ctx, c.client.B().Hdel().Key(c.nodesHash()).Field(node).Build()).Error()
	}
	records, err := c.client.Do(ctx, c.client.B().Hgetall().Key(c.presenceHash()).Build()).AsStrMap()
	if err != nil {
		logs.Warnf("cluster: read presence: %v", err)
		return
	}
	var remote []*rpcConn
	for key, raw := range records {
		var rec presenceRecord
		if json.Unmarshal([]byte(raw), &rec) != nil {
			continue
		}
		if rec.Node == c.node {
			// Ours, but only if the socket is still held.
			if conn, ok := c.hub.localByKey(key); !ok || conn.connID != rec.Conn {
				_ = removeIfOwn.Exec(ctx, c.client, []string{c.presenceHash()}, []string{key, rec.Conn}).Error()
			}
			continue
		}
		if !alive[rec.Node] {
			_ = removeIfOwn.Exec(ctx, c.client, []string{c.presenceHash()}, []string{key, rec.Conn}).Error()
			continue
		}
		remote = append(remote, c.remoteConn(rec))
	}
	c.hub.replaceRemote(remote)
	for _, conn := range c.hub.local() {
		rec := c.record(conn)
		if data, err := json.Marshal(rec); err == nil {
			_ = c.client.Do(ctx, c.client.B().Hset().Key(c.presenceHash()).FieldValue().
				FieldValue(presenceKey(rec.Role, rec.ID), string(data)).Build()).Error()
		}
	}
}

// remoteRef marks an rpcConn that stands for a socket another tower holds.
type remoteRef struct {
	cluster *cluster
	node    string
}

// remoteConn builds the stand-in for another tower's agent.
func (c *cluster) remoteConn(rec presenceRecord) *rpcConn {
	return &rpcConn{
		id:          rec.ID,
		role:        rec.Role,
		admin:       rec.Admin,
		userID:      rec.UserID,
		connID:      rec.Conn,
		endpoints:   rec.Endpoints,
		peerURL:     rec.PeerURL,
		attachedTo:  rec.AttachedTo,
		maintenance: rec.Maintenance,
		draining:    rec.Draining,
		transports:  rec.Transports,
		peerToPeer:  rec.PeerToPeer,
		denyIngress: rec.DenyIngress,
		remote:      &remoteRef{cluster: c, node: rec.Node},
		waiters:     map[string]chan protocol.Envelope{},
	}
}

// deliver sends an envelope to an agent another tower holds.
func (r *remoteRef) deliver(conn *rpcConn, env protocol.Envelope) error {
	return r.cluster.publish(r.cluster.nodeChannel(r.node), clusterMessage{
		Type: msgDeliver, Key: presenceKey(conn.role, conn.id), Envelope: &env,
	})
}

var errRemoteOfferTimeout = errors.New("the tower holding the agent did not answer")

// offer sends an offer to an agent another tower holds and waits for that tower to
// report the agent's acknowledgement.
func (r *remoteRef) offer(ctx context.Context, conn *rpcConn, env protocol.Envelope) error {
	c := r.cluster
	req := newConnID()
	ch := make(chan string, 1)
	c.mu.Lock()
	c.pending[req] = ch
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, req)
		c.mu.Unlock()
	}()
	if err := c.publish(c.nodeChannel(r.node), clusterMessage{
		Type: msgOffer, Key: presenceKey(conn.role, conn.id), Request: req, Envelope: &env,
	}); err != nil {
		return err
	}
	// The far tower waits up to offerTimeout for the agent; allow for the two hops.
	select {
	case msg := <-ch:
		if msg != "" {
			return errors.New(msg)
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(offerTimeout + clusterOpTimeout):
		return errRemoteOfferTimeout
	}
}

func (r *remoteRef) disconnect(conn *rpcConn) {
	_ = r.cluster.publish(r.cluster.nodeChannel(r.node), clusterMessage{
		Type: msgDisconnect, Key: presenceKey(conn.role, conn.id), Conn: conn.connID,
	})
}

func (r *remoteRef) setMaintenance(conn *rpcConn, on bool) {
	_ = r.cluster.publish(r.cluster.nodeChannel(r.node), clusterMessage{
		Type: msgMaintenance, Key: presenceKey(conn.role, conn.id), On: on,
	})
}

// lead reports whether this tower holds the named lease, taking or renewing it. One
// tower at a time runs work that must not run twice, such as the rebalancer.
var renewLease = valkey.NewLuaScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then
  return redis.call('PEXPIRE', KEYS[1], ARGV[2])
end
return 0`)

func (c *cluster) lead(name string, ttl time.Duration) bool {
	ctx, cancel := opContext()
	defer cancel()
	key := c.key("lease", name)
	ms := strconv.FormatInt(ttl.Milliseconds(), 10)
	if n, err := renewLease.Exec(ctx, c.client, []string{key}, []string{c.node, ms}).AsInt64(); err == nil && n == 1 {
		return true
	}
	err := c.client.Do(ctx, c.client.B().Set().Key(key).Value(c.node).Nx().PxMilliseconds(ttl.Milliseconds()).Build()).Error()
	return err == nil
}
