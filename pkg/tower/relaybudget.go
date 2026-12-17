package tower

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/PacketStream-LLC/mole/internal/logs"
	"github.com/PacketStream-LLC/mole/internal/model"
	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/pkg/tower/traffic"
)

// RelayBudget meters the relayed path by tunnel owner. Relayed bytes cost the operator
// bandwidth and peer-to-peer ones do not, so only relayed sessions are asked about and
// charged. A vendor implements it to draw on its own credit system.
//
// An owner whose budget is used up has no relayed path it would be billed for: new
// relayed sessions are refused, the ones open are cut, and its tunnels work only peer to
// peer. A zero-rated session (see zerorating.go) is neither asked about nor charged, and
// is left open.
type RelayBudget interface {
	// Allow reports whether an owner may use the billed relayed path; an error means it may
	// not, and its message reaches the consumer. It is asked before every billed relayed
	// session is brokered, and again for each owner charged: an owner refused there has
	// its open relayed sessions cut. So it is called often and must answer from memory.
	Allow(ctx context.Context, ownerID string) error
	// Charge is given the relayed bytes, up and down, per owner, once a batch of traffic
	// reports is stored. Each byte is given once, on the leg the consumer reached (the
	// one `traffic` counts by default). It runs on the goroutine that writes traffic, so
	// a slow Charge delays traffic writes; one that can fail must keep and retry the
	// usage itself. Zero-rated bytes are not in it.
	Charge(ctx context.Context, usage map[string]uint64)
}

// WithRelayBudget adds a budget the relayed path must pass, after the tower's own
// relay quota, if one is configured. Every budget is asked and charged.
func WithRelayBudget(b RelayBudget) Option {
	return func(s *Server) { s.budgets = append(s.budgets, b) }
}

// allowRelay asks every budget whether the owner of an exporting client may relay.
func (s *Server) allowRelay(ctx context.Context, exporterID string) error {
	if len(s.budgets) == 0 {
		return nil
	}
	ownerID := s.clientOwner(ctx, exporterID)
	for _, b := range s.budgets {
		if err := b.Allow(ctx, ownerID); err != nil {
			return err
		}
	}
	return nil
}

// relayUsage sums the billed bytes of a stored batch by owner: relayed, on the
// consumer's leg or a server's whole one, so a meshed session is not counted twice, and
// not zero-rated.
func relayUsage(events []traffic.Event) map[string]uint64 {
	usage := map[string]uint64{}
	for _, e := range events {
		if e.Path != traffic.PathRelayed || e.Rating == traffic.RatingZero || e.Leg == protocol.TrafficLegExporter || e.OwnerID == "" {
			continue
		}
		usage[e.OwnerID] += e.BytesUp + e.BytesDown
	}
	return usage
}

// chargeRelay charges every budget for a stored batch, then cuts the relayed sessions
// of the owners that ran out. An owner still relaying after a cut, through a server
// that missed it, is cut again on its next batch.
func (s *Server) chargeRelay(ctx context.Context, events []traffic.Event) {
	if len(s.budgets) == 0 {
		return
	}
	usage := relayUsage(events)
	if len(usage) == 0 {
		return
	}
	for _, b := range s.budgets {
		b.Charge(ctx, usage)
	}
	var spent []string
	for owner := range usage {
		for _, b := range s.budgets {
			if b.Allow(ctx, owner) != nil {
				spent = append(spent, owner)
				break
			}
		}
	}
	s.CutRelay(ctx, spent...)
}

// CutRelay closes every billed relayed session open to the owners' tunnels, on every server,
// and makes their consumers ask the tower again: a "direct" tunnel then goes peer to
// peer, and whether it may be relayed is up to the budgets. A vendor calls it when a
// balance runs out between charges; the tower calls it itself for an owner a budget
// refuses once charged. A server from before relay_cut ignores it,
// and one from before zero-rating closes zero-rated sessions too.
func (s *Server) CutRelay(ctx context.Context, ownerIDs ...string) {
	if len(ownerIDs) == 0 {
		return
	}
	var clientIDs []string
	if err := s.db.WithContext(ctx).Model(&model.Client{}).
		Where("owner_id IN ?", ownerIDs).Pluck("id", &clientIDs).Error; err != nil {
		logs.Warnf("relay cut: listing the clients of %d owner(s) failed: %v", len(ownerIDs), err)
		return
	}
	if len(clientIDs) == 0 {
		return
	}
	payload, _ := json.Marshal(protocol.RelayCutPayload{ClientIDs: clientIDs})
	servers := s.hub.allServers()
	// Off the caller, which is the traffic writer: a stalled server's socket, or a slow
	// valkey on the way to another tower's server, must not hold traffic writes up.
	go func() {
		for _, srv := range servers {
			_ = srv.send(protocol.Envelope{Type: protocol.MsgRelayCut, Payload: payload})
		}
	}()
}

// chargingSink hands what its sink stored to charge.
type chargingSink struct {
	traffic.Sink
	charge func(context.Context, []traffic.Event)
}

func (c chargingSink) Write(ctx context.Context, events []traffic.Event) error {
	if err := c.Sink.Write(ctx, events); err != nil {
		return err
	}
	c.charge(ctx, events)
	return nil
}

// quotaBudget is the tower's own relay quota: a ceiling on the relayed bytes each
// owner may use per calendar month (UTC), read back from the traffic store.
type quotaBudget struct {
	limit uint64
	query traffic.Querier
	now   func() time.Time

	mu    sync.Mutex
	cache map[string]quotaUse
}

type quotaUse struct {
	bytes uint64
	at    time.Time
}

// quotaRefresh is how long one owner's usage is trusted before the store is asked
// again. Charge keeps it current in between on the tower that stored the bytes;
// another tower of a cluster learns of them at its next read.
const quotaRefresh = 30 * time.Second

// quotaReadTimeout bounds one read of the store: Allow runs where sessions are
// brokered and where traffic is written, and neither may wait on a stuck store.
const quotaReadTimeout = 3 * time.Second

// sameMonth reports whether two UTC times fall in one quota period.
func sameMonth(a, b time.Time) bool { return a.Year() == b.Year() && a.Month() == b.Month() }

func newQuotaBudget(gib uint64, query traffic.Querier) (*quotaBudget, error) {
	if query == nil {
		return nil, fmt.Errorf("tower: traffic.relay_quota_gib needs traffic this tower can query " +
			"back (the gorm backend, or kafka with clickhouse hosts)")
	}
	return &quotaBudget{limit: gib << 30, query: query, now: time.Now, cache: map[string]quotaUse{}}, nil
}

func (q *quotaBudget) Allow(ctx context.Context, ownerID string) error {
	used, err := q.used(ctx, ownerID)
	if err != nil {
		// The quota cannot be read: going by what is already known is better than an
		// outage of every tunnel.
		logs.Warnf("relay quota: reading usage for owner %s failed, going by what is known: %v", ownerID, err)
	}
	if used >= q.limit {
		return fmt.Errorf("this month's relayed traffic quota (%d GiB) is used up, "+
			"so this tunnel works only peer to peer", q.limit>>30)
	}
	return nil
}

// Charge adds to the usage already read, so the quota is noticed as it is crossed. The
// store the quota reads is already written.
func (q *quotaBudget) Charge(_ context.Context, usage map[string]uint64) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for owner, n := range usage {
		if c, ok := q.cache[owner]; ok {
			c.bytes += n
			q.cache[owner] = c
		}
	}
}

func (q *quotaBudget) used(ctx context.Context, ownerID string) (uint64, error) {
	now := q.now().UTC()
	q.mu.Lock()
	c, ok := q.cache[ownerID]
	q.mu.Unlock()
	// Last month's usage says nothing about this month's.
	if ok && !sameMonth(c.at, now) {
		c, ok = quotaUse{}, false
	}
	if ok && now.Sub(c.at) < quotaRefresh {
		return c.bytes, nil
	}
	ctx, cancel := context.WithTimeout(ctx, quotaReadTimeout)
	defer cancel()
	rows, err := q.query.Query(ctx, traffic.Query{
		From:    time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC),
		To:      now.Add(time.Minute),
		OwnerID: ownerID,
		Path:    traffic.PathRelayed,
		Rating:  traffic.RatingStandard,
		Legs:    []protocol.TrafficLeg{protocol.TrafficLegConsumer, protocol.TrafficLegBoth},
	})
	var used uint64
	for _, r := range rows {
		used += r.BytesUp + r.BytesDown
	}

	q.mu.Lock()
	defer q.mu.Unlock()
	// Usage only grows within a month, so a read never lowers what is known: the store
	// can trail what Charge was told (kafka into clickhouse), and a failed read knows
	// nothing. A failure is remembered like an answer, so a store that is down is asked
	// once per refresh, not once per session.
	// shortcut: a read that lands between a batch being stored and charged counts that
	// batch twice for the rest of the month; hold the entry across both if a quota must
	// be exact to the batch.
	if c, ok := q.cache[ownerID]; ok && sameMonth(c.at, now) && c.bytes > used {
		used = c.bytes
	}
	q.cache[ownerID] = quotaUse{bytes: used, at: now}
	return used, err
}
