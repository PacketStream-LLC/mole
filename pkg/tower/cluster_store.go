package tower

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/PacketStream-LLC/mole/internal/protocol"
)

// What one tower records and another has to read back lives in valkey in a cluster:
// an RPC ticket is issued by whichever tower answered the registration, and the agent's
// websocket may land on any of them; a relayed session is recorded by the tower that
// brokered it, and the entry server reports its traffic to the tower it is connected to.

// ticketStore issues and redeems the one-time tickets an agent opens its RPC socket with.
type ticketStore interface {
	issue(role, agentID string, identity rpcIdentity) (string, error)
	consume(secret, role, agentID string) (rpcIdentity, bool)
}

// clusterTickets keeps tickets in valkey with the ticket lifetime as their TTL.
type clusterTickets struct {
	c   *cluster
	ttl time.Duration
}

type wireTicket struct {
	Role    string `json:"role"`
	AgentID string `json:"agent_id"`
	UserID  string `json:"user_id,omitempty"`
	Admin   bool   `json:"admin,omitempty"`
}

func (t *clusterTickets) issue(role, agentID string, identity rpcIdentity) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate RPC ticket: %w", err)
	}
	secret := base64.RawURLEncoding.EncodeToString(b)
	data, _ := json.Marshal(wireTicket{Role: role, AgentID: agentID, UserID: identity.userID, Admin: identity.admin})
	ctx, cancel := opContext()
	defer cancel()
	cl := t.c.client
	if err := cl.Do(ctx, cl.B().Set().Key(t.c.key("ticket", secret)).Value(string(data)).
		PxMilliseconds(t.ttl.Milliseconds()).Build()).Error(); err != nil {
		return "", fmt.Errorf("store RPC ticket: %w", err)
	}
	return secret, nil
}

// consume takes the ticket out in the same command that reads it, so a ticket is good
// for one socket on one tower, exactly as on a single tower.
func (t *clusterTickets) consume(secret, role, agentID string) (rpcIdentity, bool) {
	ctx, cancel := opContext()
	defer cancel()
	cl := t.c.client
	raw, err := cl.Do(ctx, cl.B().Getdel().Key(t.c.key("ticket", secret)).Build()).ToString()
	if err != nil {
		return rpcIdentity{}, false
	}
	var w wireTicket
	if json.Unmarshal([]byte(raw), &w) != nil || w.Role != role || w.AgentID != agentID {
		return rpcIdentity{}, false
	}
	return rpcIdentity{userID: w.UserID, admin: w.Admin}, true
}

// relayLedger remembers relayed sessions until their traffic is attributed.
type relayLedger interface {
	put(id string, rs *relayedSession)
	get(id string) (relayedSession, bool)
	setOwners(id, ownerID, consumerOwnerID string)
}

// clusterLedger keeps relayed sessions in valkey, each expiring after the same idle
// time the in-process ledger uses and renewed whenever it is read.
type clusterLedger struct{ c *cluster }

type wireSession struct {
	TunnelID         string        `json:"tunnel_id"`
	ExporterClientID string        `json:"exporter_client_id"`
	ConsumerID       string        `json:"consumer_id"`
	ConsumerRole     protocol.Role `json:"consumer_role"`
	EntryServerID    string        `json:"entry_server_id"`
	PeerServerID     string        `json:"peer_server_id,omitempty"`
	Resolved         bool          `json:"resolved,omitempty"`
	OwnerID          string        `json:"owner_id,omitempty"`
	ConsumerOwnerID  string        `json:"consumer_owner_id,omitempty"`
}

func toWire(rs relayedSession) wireSession {
	return wireSession{
		TunnelID: rs.tunnelID, ExporterClientID: rs.exporterClientID,
		ConsumerID: rs.consumerID, ConsumerRole: rs.consumerRole,
		EntryServerID: rs.entryServerID, PeerServerID: rs.peerServerID,
		Resolved: rs.resolved, OwnerID: rs.ownerID, ConsumerOwnerID: rs.consumerOwnerID,
	}
}

func (w wireSession) session() relayedSession {
	return relayedSession{
		tunnelID: w.TunnelID, exporterClientID: w.ExporterClientID,
		consumerID: w.ConsumerID, consumerRole: w.ConsumerRole,
		entryServerID: w.EntryServerID, peerServerID: w.PeerServerID,
		resolved: w.Resolved, ownerID: w.OwnerID, consumerOwnerID: w.ConsumerOwnerID,
		touched: time.Now(),
	}
}

func (l *clusterLedger) write(id string, rs relayedSession) {
	data, err := json.Marshal(toWire(rs))
	if err != nil {
		return
	}
	ctx, cancel := opContext()
	defer cancel()
	cl := l.c.client
	_ = cl.Do(ctx, cl.B().Set().Key(l.c.key("session", id)).Value(string(data)).
		PxMilliseconds(relayedSessionIdle.Milliseconds()).Build()).Error()
}

func (l *clusterLedger) put(id string, rs *relayedSession) { l.write(id, *rs) }

func (l *clusterLedger) get(id string) (relayedSession, bool) {
	ctx, cancel := opContext()
	defer cancel()
	cl := l.c.client
	raw, err := cl.Do(ctx, cl.B().Getex().Key(l.c.key("session", id)).
		PxMilliseconds(relayedSessionIdle.Milliseconds()).Build()).ToString()
	if err != nil {
		return relayedSession{}, false
	}
	var w wireSession
	if json.Unmarshal([]byte(raw), &w) != nil {
		return relayedSession{}, false
	}
	return w.session(), true
}

func (l *clusterLedger) setOwners(id, ownerID, consumerOwnerID string) {
	rs, ok := l.get(id)
	if !ok {
		return
	}
	rs.resolved, rs.ownerID, rs.consumerOwnerID = true, ownerID, consumerOwnerID
	l.write(id, rs)
}

// clusterSeqs keeps the newest traffic report sequence taken from each server. A
// server reports to one tower at a time, so reading and then writing is not racing
// another tower for the same key.
type clusterSeqs struct{ c *cluster }

// clusterSeqTTL outlasts any resend: a server resends unacknowledged reports on its
// next flush, seconds later.
const clusterSeqTTL = time.Hour

func (q *clusterSeqs) last(serverID string) uint64 {
	ctx, cancel := opContext()
	defer cancel()
	cl := q.c.client
	raw, err := cl.Do(ctx, cl.B().Get().Key(q.c.key("seq", serverID)).Build()).ToString()
	if err != nil {
		return 0
	}
	n, _ := strconv.ParseUint(raw, 10, 64)
	return n
}

func (q *clusterSeqs) took(serverID string, seq uint64) {
	if seq <= q.last(serverID) {
		return
	}
	ctx, cancel := opContext()
	defer cancel()
	cl := q.c.client
	_ = cl.Do(ctx, cl.B().Set().Key(q.c.key("seq", serverID)).Value(strconv.FormatUint(seq, 10)).
		PxMilliseconds(clusterSeqTTL.Milliseconds()).Build()).Error()
}
