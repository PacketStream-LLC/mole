package tower

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/PacketStream-LLC/mole/internal/logs"
	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/pkg/tower/traffic"
)

// RelayBudget meters the relayed path by tunnel owner. Relayed bytes cost the operator
// bandwidth and peer-to-peer ones do not, so only relayed sessions are asked about and
// charged. A vendor implements it to draw on its own credit system.
type RelayBudget interface {
	// Allow is asked before a relayed session is brokered, with the owner of the tunnel.
	// An error refuses the session, and its message reaches the consumer. Sessions
	// already open run on.
	Allow(ctx context.Context, ownerID string) error
	// Charge is given the relayed bytes, up and down, per owner, once a batch of traffic
	// reports is stored. Each byte is given once, on the leg the consumer reached (the
	// one `traffic` counts by default). It runs on the goroutine that writes traffic, so
	// a slow Charge delays traffic writes; one that can fail must keep and retry the
	// usage itself.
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
// consumer's leg or a server's whole one, so a meshed session is not counted twice.
func relayUsage(events []traffic.Event) map[string]uint64 {
	usage := map[string]uint64{}
	for _, e := range events {
		if e.Path != traffic.PathRelayed || e.Leg == protocol.TrafficLegExporter || e.OwnerID == "" {
			continue
		}
		usage[e.OwnerID] += e.BytesUp + e.BytesDown
	}
	return usage
}

// chargeRelay charges every budget for a stored batch.
func (s *Server) chargeRelay(ctx context.Context, events []traffic.Event) {
	if len(s.budgets) == 0 {
		return
	}
	if usage := relayUsage(events); len(usage) > 0 {
		for _, b := range s.budgets {
			b.Charge(ctx, usage)
		}
	}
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

// quotaRefresh is how long one owner's usage is trusted before the store is asked again.
// shortcut: a busy owner can overrun the quota by what it relays in this window; count
// charged bytes locally between reads if that matters.
const quotaRefresh = 30 * time.Second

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
		// The quota cannot be read: relaying on is better than an outage of every tunnel.
		logs.Warnf("relay quota: reading usage for owner %s failed, allowing: %v", ownerID, err)
		return nil
	}
	if used >= q.limit {
		return fmt.Errorf("this month's relayed traffic quota (%d GiB) is used up; "+
			"peer-to-peer sessions are not affected", q.limit>>30)
	}
	return nil
}

// Charge does nothing: the store the quota reads is already written.
func (q *quotaBudget) Charge(context.Context, map[string]uint64) {}

func (q *quotaBudget) used(ctx context.Context, ownerID string) (uint64, error) {
	now := q.now().UTC()
	q.mu.Lock()
	c, ok := q.cache[ownerID]
	q.mu.Unlock()
	if ok && now.Sub(c.at) < quotaRefresh {
		return c.bytes, nil
	}
	rows, err := q.query.Query(ctx, traffic.Query{
		From:    time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC),
		To:      now.Add(time.Minute),
		OwnerID: ownerID,
		Path:    traffic.PathRelayed,
		Legs:    []protocol.TrafficLeg{protocol.TrafficLegConsumer, protocol.TrafficLegBoth},
	})
	if err != nil {
		return 0, err
	}
	var used uint64
	for _, r := range rows {
		used += r.BytesUp + r.BytesDown
	}
	q.mu.Lock()
	q.cache[ownerID] = quotaUse{bytes: used, at: now}
	q.mu.Unlock()
	return used, nil
}
