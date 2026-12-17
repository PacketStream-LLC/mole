package traffic

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/PacketStream-LLC/mole/internal/logs"
	"github.com/PacketStream-LLC/mole/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// pruneInterval is how often the GORM store deletes rows past retention.
const pruneInterval = time.Hour

// GORM keeps traffic in the tower's own database as per-minute rows (see
// model.TrafficMinute). It is both the Sink and the Querier of a standalone tower.
type GORM struct {
	db        *gorm.DB
	retention time.Duration

	cancel context.CancelFunc
	done   chan struct{}
}

// NewGORM returns a store over db. A positive retention starts a pruner that deletes
// rows older than it; zero keeps everything.
func NewGORM(db *gorm.DB, retention time.Duration) *GORM {
	g := &GORM{db: db, retention: retention, done: make(chan struct{})}
	if retention <= 0 {
		close(g.done)
		return g
	}
	ctx, cancel := context.WithCancel(context.Background())
	g.cancel = cancel
	go g.prune(ctx)
	return g
}

// minuteKey identifies a TrafficMinute row.
type minuteKey struct {
	bucket    int64
	sessionID string
	serverID  string
	leg       string
	tunnelID  string
}

// Write folds the batch into per-minute rows and adds them to what is stored, in one
// transaction. Folding first matters: a batch commonly holds several reports for the
// same session and minute, and each would otherwise be its own round trip.
func (g *GORM) Write(ctx context.Context, events []Event) error {
	rows := make(map[minuteKey]*model.TrafficMinute)
	order := make([]minuteKey, 0, len(events))
	for _, e := range events {
		key := minuteKey{
			bucket:    e.WindowEnd.UTC().Truncate(time.Minute).Unix(),
			sessionID: e.SessionID,
			serverID:  e.ServerID,
			leg:       string(e.Leg),
			tunnelID:  e.TunnelID,
		}
		row, ok := rows[key]
		if !ok {
			row = &model.TrafficMinute{
				Bucket:           key.bucket,
				SessionID:        key.sessionID,
				ServerID:         key.serverID,
				Leg:              key.leg,
				Path:             e.Path,
				TunnelID:         e.TunnelID,
				ExporterClientID: e.ExporterClientID,
				OwnerID:          e.OwnerID,
				ConsumerID:       e.ConsumerID,
				ConsumerRole:     e.ConsumerRole,
				ConsumerOwnerID:  e.ConsumerOwnerID,
				SrcIP:            e.SrcIP,
				SrcPort:          e.SrcPort,
				DstIP:            e.DstIP,
				DstPort:          e.DstPort,
				Protocol:         e.Protocol,
			}
			rows[key] = row
			order = append(order, key)
		}
		row.BytesUp += e.BytesUp
		row.BytesDown += e.BytesDown
		row.StreamsOpened += uint64(e.StreamsOpened)
		row.StreamsClosed += uint64(e.StreamsClosed)
		row.StreamsDenied += uint64(e.StreamsDenied)
		if e.DenyReason != "" {
			row.DenyReason = e.DenyReason
		}
		// A denial may not know its session's rating, and must not hide it.
		if e.Rating != "" {
			row.Rating = e.Rating
		}
	}
	batch := make([]model.TrafficMinute, 0, len(order))
	for _, key := range order {
		batch = append(batch, *rows[key])
	}

	return g.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "bucket"}, {Name: "session_id"}, {Name: "server_id"}, {Name: "leg"}, {Name: "tunnel_id"}},
		DoUpdates: clause.Assignments(map[string]any{
			"bytes_up":       g.accumulate("bytes_up"),
			"bytes_down":     g.accumulate("bytes_down"),
			"streams_opened": g.accumulate("streams_opened"),
			"streams_closed": g.accumulate("streams_closed"),
			"streams_denied": g.accumulate("streams_denied"),
			"deny_reason":    g.latestNonEmpty("deny_reason"),
			"rating":         g.latestNonEmpty("rating"),
		}),
	}).CreateInBatches(batch, 500).Error
}

// accumulate is the upsert expression adding the incoming value of col to the stored
// one. MySQL names the incoming row with VALUES(); SQLite and PostgreSQL with excluded.
//
// The sum stops at the largest signed 64-bit value instead of overflowing: an overflow
// fails the whole batch on every retry, and a client's peer-to-peer claims share
// batches with the servers' billed events.
func (g *GORM) accumulate(col string) clause.Expr {
	stored, incoming := "traffic_minutes."+col, "excluded."+col
	if g.db.Dialector.Name() == "mysql" {
		stored, incoming = col, "VALUES("+col+")"
	}
	return gorm.Expr(fmt.Sprintf("CASE WHEN %[1]s > %[3]d - %[2]s THEN %[3]d ELSE %[1]s + %[2]s END",
		stored, incoming, int64(math.MaxInt64)))
}

// latestNonEmpty is the upsert expression keeping the incoming value of col unless it
// is empty.
func (g *GORM) latestNonEmpty(col string) clause.Expr {
	if g.db.Dialector.Name() == "mysql" {
		return gorm.Expr(fmt.Sprintf("IF(VALUES(%s) <> '', VALUES(%s), %s)", col, col, col))
	}
	return gorm.Expr(fmt.Sprintf("CASE WHEN excluded.%s <> '' THEN excluded.%s ELSE traffic_minutes.%s END", col, col, col))
}

// Query groups the stored minutes. Buckets are computed as bucket - bucket % step,
// which is plain integer arithmetic on every engine the tower supports.
func (g *GORM) Query(ctx context.Context, q Query) ([]Row, error) {
	var selects, groups []string
	step := q.stepSeconds()
	if step > 0 {
		expr := fmt.Sprintf("bucket - (bucket %% %d)", step)
		selects = append(selects, expr+" AS b")
		groups = append(groups, expr)
	}
	for _, d := range q.GroupBy {
		selects = append(selects, dimColumns[d])
		groups = append(groups, dimColumns[d])
	}
	selects = append(selects,
		"SUM(bytes_up) AS bytes_up", "SUM(bytes_down) AS bytes_down", "SUM(streams_opened) AS streams_opened",
		"SUM(streams_denied) AS streams_denied")

	tx := g.db.WithContext(ctx).Model(&model.TrafficMinute{}).
		Select(strings.Join(selects, ", ")).
		Where("bucket >= ? AND bucket < ?", q.From.UTC().Unix(), q.To.UTC().Unix())
	tx = applyFilters(tx, q)
	if len(groups) > 0 {
		tx = tx.Group(strings.Join(groups, ", "))
	}
	if step > 0 {
		tx = tx.Order("b")
	}

	sqlRows, err := tx.Rows()
	if err != nil {
		return nil, err
	}
	defer sqlRows.Close()

	var out []Row
	for sqlRows.Next() {
		var (
			bucket int64
			dims   = make([]string, len(q.GroupBy))
			row    Row
		)
		dest := make([]any, 0, len(q.GroupBy)+4)
		if step > 0 {
			dest = append(dest, &bucket)
		}
		for i := range dims {
			dest = append(dest, &dims[i])
		}
		// SUM over an empty set is NULL, and the sums may arrive as any integer or
		// numeric type depending on the engine, so they are scanned leniently.
		var up, down, opened, denied nullableUint
		dest = append(dest, &up, &down, &opened, &denied)
		if err := sqlRows.Scan(dest...); err != nil {
			return nil, err
		}
		if step > 0 {
			row.Bucket = time.Unix(bucket, 0).UTC()
		}
		for i, d := range q.GroupBy {
			row.setDim(d, dims[i])
		}
		row.BytesUp, row.BytesDown, row.StreamsOpened = uint64(up), uint64(down), uint64(opened)
		row.StreamsDenied = uint64(denied)
		if row.BytesUp == 0 && row.BytesDown == 0 && row.StreamsOpened == 0 && row.StreamsDenied == 0 &&
			len(q.GroupBy) == 0 && step == 0 {
			// The ungrouped total over a range with no traffic is a single all-NULL row.
			continue
		}
		out = append(out, row)
	}
	return out, sqlRows.Err()
}

// applyFilters adds the query's equality filters and owner scope.
func applyFilters(tx *gorm.DB, q Query) *gorm.DB {
	for col, v := range map[string]string{
		"tunnel_id":   q.TunnelID,
		"consumer_id": q.ConsumerID,
		"server_id":   q.ServerID,
		"session_id":  q.SessionID,
		"owner_id":    q.OwnerID,
		"src_ip":      q.SrcIP,
		"dst_ip":      q.DstIP,
	} {
		if v != "" {
			tx = tx.Where(col+" = ?", v)
		}
	}
	if len(q.Legs) > 0 {
		tx = tx.Where("leg IN ?", q.Legs)
	}
	if q.Path != "" {
		tx = tx.Where("path = ?", q.Path)
	}
	if q.Rating != "" {
		tx = tx.Where("rating = ?", storedRating(q.Rating))
	}
	if q.Scope != nil {
		if len(q.Scope) == 0 {
			return tx.Where("1 = 0")
		}
		tx = tx.Where("(owner_id IN ? OR consumer_owner_id IN ?)", q.Scope, q.Scope)
	}
	return tx
}

// prune deletes rows past retention until ctx ends.
func (g *GORM) prune(ctx context.Context) {
	defer close(g.done)
	ticker := time.NewTicker(pruneInterval)
	defer ticker.Stop()
	for {
		cutoff := time.Now().Add(-g.retention).Unix()
		if err := g.db.WithContext(ctx).Where("bucket < ?", cutoff).Delete(&model.TrafficMinute{}).Error; err != nil && ctx.Err() == nil {
			logs.Warnf("traffic: pruning rows past retention failed: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Close stops the pruner. The database belongs to the tower and stays open.
func (g *GORM) Close() error {
	if g.cancel != nil {
		g.cancel()
	}
	<-g.done
	return nil
}

// nullableUint scans a SUM: NULL is zero, and the value may arrive as an integer, a
// float or decimal text depending on the engine.
type nullableUint uint64

func (n *nullableUint) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		*n = 0
	case int64:
		*n = nullableUint(max(v, 0))
	case uint64:
		*n = nullableUint(v)
	case float64:
		*n = nullableUint(max(v, 0))
	case []byte:
		return n.parse(string(v))
	case string:
		return n.parse(v)
	default:
		return fmt.Errorf("traffic: cannot scan %T as a sum", src)
	}
	return nil
}

func (n *nullableUint) parse(s string) error {
	// A decimal SUM (PostgreSQL's numeric, MySQL's DECIMAL) has no fractional part
	// here, but may still be written with one.
	if i := strings.IndexByte(s, '.'); i >= 0 {
		s = s[:i]
	}
	v, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return fmt.Errorf("traffic: cannot parse sum %q: %w", s, err)
	}
	*n = nullableUint(v)
	return nil
}
