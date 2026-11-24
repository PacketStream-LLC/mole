// Package traffic stores and queries relayed-traffic statistics for the tower.
//
// Servers measure the bytes they bridge and report per-session deltas to the tower
// over RPC. The tower attributes each delta -- which tunnel, exporter, consumer and
// owner it belongs to -- and hands the resulting Events to a Sink. Two sinks exist,
// for the two ways a tower is run:
//
//   - GORM, the default, accumulates per-minute rows in the tower's own database. It
//     needs nothing beyond what a standalone tower already has.
//   - Kafka, for a deployment at scale, streams every event to a topic that ClickHouse
//     ingests (see ClickHouseDDL). The tower then queries ClickHouse, and its own
//     database carries no traffic at all.
//
// Either way the tower reads back through a Querier, so the API in front of it does
// not care which one is configured.
package traffic

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/PacketStream-LLC/mole/internal/protocol"
)

// Event is one attributed traffic delta: the bytes one server relayed for one session
// and leg over one report window.
type Event struct {
	ServerID  string
	SessionID string
	TunnelID  string
	Leg       protocol.TrafficLeg

	ExporterClientID string
	OwnerID          string
	ConsumerID       string
	ConsumerRole     string
	ConsumerOwnerID  string
	// Attributed is false when the tower no longer knew the session and filled what
	// it could from the tunnel alone; the consumer fields are empty then.
	Attributed bool

	BytesUp       uint64
	BytesDown     uint64
	StreamsOpened uint32
	StreamsClosed uint32

	// Where the consumer connected from and the server address it reached, on the
	// consumer's segment only; see protocol.TrafficRecord.
	SrcIP    string
	SrcPort  uint16
	DstIP    string
	DstPort  uint16
	Protocol string
	// StreamsDenied counts refused consumer streams, and DenyReason says why.
	StreamsDenied uint32
	DenyReason    string

	WindowStart time.Time
	WindowEnd   time.Time
}

// Sink receives attributed events. Write is called from one goroutine at a time and
// must either keep every event or return an error, in which case the same batch is
// offered again.
type Sink interface {
	Write(ctx context.Context, events []Event) error
	Close() error
}

// Querier answers traffic queries.
type Querier interface {
	Query(ctx context.Context, q Query) ([]Row, error)
}

// ErrNoQuerier is returned when traffic is collected somewhere this tower cannot read
// back, e.g. Kafka without a ClickHouse DSN.
var ErrNoQuerier = errors.New("traffic statistics are not queryable on this tower")

// Dim is a dimension a query can group by.
type Dim string

const (
	DimTunnel   Dim = "tunnel"
	DimConsumer Dim = "consumer"
	DimServer   Dim = "server"
	DimOwner    Dim = "owner"
	DimSession  Dim = "session"
	DimLeg      Dim = "leg"
	// DimSrcIP, DimDstIP and DimProtocol group by where consumers connected from, the
	// server address they reached and how; DimDenyReason by why streams were refused.
	DimSrcIP      Dim = "src_ip"
	DimDstIP      Dim = "dst_ip"
	DimProtocol   Dim = "protocol"
	DimDenyReason Dim = "deny_reason"
)

// sessionDims are the dimensions only a per-session store keeps.
var sessionDims = []Dim{DimSession, DimSrcIP, DimDstIP, DimProtocol, DimDenyReason}

// ParseDims parses a group-by list, rejecting unknown names and repeats.
func ParseDims(names []string) ([]Dim, error) {
	seen := map[Dim]bool{}
	var out []Dim
	for _, raw := range names {
		for name := range strings.SplitSeq(raw, ",") {
			d := Dim(strings.TrimSpace(name))
			if d == "" {
				continue
			}
			switch d {
			case DimTunnel, DimConsumer, DimServer, DimOwner, DimSession, DimLeg,
				DimSrcIP, DimDstIP, DimProtocol, DimDenyReason:
			default:
				return nil, fmt.Errorf("unknown group_by %q: use tunnel, consumer, server, owner, session, leg, "+
					"src_ip, dst_ip, protocol or deny_reason", d)
			}
			if !seen[d] {
				seen[d] = true
				out = append(out, d)
			}
		}
	}
	return out, nil
}

// Query selects and groups traffic.
type Query struct {
	// From is inclusive and To exclusive.
	From, To time.Time
	// Step buckets the result in time; zero totals the whole range into one bucket.
	// It is rounded to whole minutes, the finest resolution either store keeps.
	Step    time.Duration
	GroupBy []Dim

	TunnelID   string
	ConsumerID string
	ServerID   string
	SessionID  string
	OwnerID    string
	SrcIP      string
	DstIP      string
	// Legs restricts the legs counted; empty counts both.
	Legs []protocol.TrafficLeg

	// Scope restricts the rows to ones whose exporter OR consumer belongs to one of
	// these owners. Nil means unrestricted, for an admin; an empty, non-nil slice
	// matches nothing.
	Scope []string
}

// Row is one group of a query result. Only the fields named by the query's GroupBy are
// set; Bucket is zero when the query had no Step.
type Row struct {
	Bucket        time.Time
	TunnelID      string
	ConsumerID    string
	ServerID      string
	OwnerID       string
	SessionID     string
	Leg           string
	SrcIP         string
	DstIP         string
	Protocol      string
	DenyReason    string
	BytesUp       uint64
	BytesDown     uint64
	StreamsOpened uint64
	StreamsDenied uint64
}

// perSession reports whether the query needs what only a per-session store keeps.
func (q Query) perSession() bool {
	return slices.ContainsFunc(q.GroupBy, func(d Dim) bool { return slices.Contains(sessionDims, d) }) ||
		q.SessionID != "" || q.SrcIP != "" || q.DstIP != ""
}

// has reports whether the query groups by d.
func (q Query) has(d Dim) bool { return slices.Contains(q.GroupBy, d) }

// stepSeconds is the query step in whole minutes, as seconds; zero means no bucketing.
func (q Query) stepSeconds() int64 {
	if q.Step <= 0 {
		return 0
	}
	return max(int64(q.Step/time.Minute), 1) * 60
}

// dimColumns maps each dimension to the column both stores name it by.
var dimColumns = map[Dim]string{
	DimTunnel:   "tunnel_id",
	DimConsumer: "consumer_id",
	DimServer:   "server_id",
	DimOwner:    "owner_id",
	DimSession:  "session_id",
	DimLeg:      "leg",

	DimSrcIP:      "src_ip",
	DimDstIP:      "dst_ip",
	DimProtocol:   "protocol",
	DimDenyReason: "deny_reason",
}

// setDim writes a grouped column's value into the row field it belongs to.
func (r *Row) setDim(d Dim, v string) {
	switch d {
	case DimTunnel:
		r.TunnelID = v
	case DimConsumer:
		r.ConsumerID = v
	case DimServer:
		r.ServerID = v
	case DimOwner:
		r.OwnerID = v
	case DimSession:
		r.SessionID = v
	case DimLeg:
		r.Leg = v
	case DimSrcIP:
		r.SrcIP = v
	case DimDstIP:
		r.DstIP = v
	case DimProtocol:
		r.Protocol = v
	case DimDenyReason:
		r.DenyReason = v
	}
}
