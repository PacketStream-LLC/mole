// Package traffic stores and queries relayed-traffic statistics for the tower.
// Attributed Events go to a Sink: GORM, the default, keeps per-minute rows in the
// tower's database, and Kafka streams to a topic ClickHouse ingests. Either way the
// tower reads back through a Querier.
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

// Paths a session's bytes can take. Relayed is counted by the servers that carried it.
// P2P crosses no server, so it is only what the exporting client says it served: never
// bill from it.
const (
	PathRelayed = "relayed"
	PathP2P     = "p2p"
)

// Ratings of relayed traffic. Standard is stored as an empty string, which is what rows
// from before zero-rating hold; peer-to-peer rows are standard too, and billed by neither.
const (
	RatingStandard = "standard"
	RatingZero     = "zero"
)

// storedRating is the stored form of a rating a query names.
func storedRating(rating string) string {
	if rating == RatingStandard {
		return ""
	}
	return rating
}

// Event is one attributed traffic delta: the bytes one server relayed for one session
// and leg over one report window, or the bytes an exporting client reported serving
// peer to peer.
type Event struct {
	// ServerID is empty on a peer-to-peer event, which is what keeps its stored row
	// apart from every relayed one.
	ServerID  string
	SessionID string
	TunnelID  string
	Leg       protocol.TrafficLeg
	// Path is PathRelayed or PathP2P.
	Path string
	// Rating is RatingZero for relayed bytes the owner is not billed for, or empty.
	Rating string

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
	SrcIP         string
	SrcPort       uint16
	DstIP         string
	DstPort       uint16
	Protocol      string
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
	DimTunnel     Dim = "tunnel"
	DimConsumer   Dim = "consumer"
	DimServer     Dim = "server"
	DimOwner      Dim = "owner"
	DimSession    Dim = "session"
	DimLeg        Dim = "leg"
	DimType       Dim = "type"
	DimRating     Dim = "rating"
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
			case DimTunnel, DimConsumer, DimServer, DimOwner, DimSession, DimLeg, DimType, DimRating,
				DimSrcIP, DimDstIP, DimProtocol, DimDenyReason:
			default:
				return nil, fmt.Errorf("unknown group_by %q: use tunnel, consumer, server, owner, session, leg, type, rating, "+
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
	// Path restricts the rows to PathRelayed or PathP2P; empty counts both.
	Path string
	// Rating restricts the rows to RatingStandard or RatingZero; empty counts both.
	Rating string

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
	Type          string
	Rating        string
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
	DimType:     "path",
	DimRating:   "rating",

	DimSrcIP:      "src_ip",
	DimDstIP:      "dst_ip",
	DimProtocol:   "protocol",
	DimDenyReason: "deny_reason",
}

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
	case DimType:
		r.Type = v
	case DimRating:
		if r.Rating = v; v == "" {
			r.Rating = RatingStandard
		}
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
