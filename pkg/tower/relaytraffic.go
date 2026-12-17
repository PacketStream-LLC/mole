package tower

// Traffic statistics. Servers report byte counts per relayed session (see
// internal/server/traffic.go) and exporting clients per peer-to-peer session (see
// internal/client/traffic.go). Who a session belongs to comes from the tower's own
// record of what it brokered, checked against the reporter's place in that session's
// path. A client's numbers are its own claim: nothing checks them, so they are stored
// apart from relayed traffic and must never be billed.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/PacketStream-LLC/mole/internal/logs"
	"github.com/PacketStream-LLC/mole/internal/model"
	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/tower/traffic"
	"github.com/danielgtaylor/huma/v2"
	"gorm.io/gorm"
)

// relayedSessionIdle is how long an unreported session is remembered. Servers report
// every few seconds, so it only has to outlast a gap such as a server rejoining.
const relayedSessionIdle = 10 * time.Minute

// maxReportSkew is how far in the future a report window may end before its times are
// taken from the tower's clock instead.
const maxReportSkew = time.Minute

type relayedSession struct {
	tunnelID         string
	exporterClientID string
	consumerID       string
	consumerRole     protocol.Role
	// entryServerID is the server the consumer was sent to, or empty for a peer-to-peer
	// session; peerServerID, when set, is the server the session was forwarded on to.
	entryServerID string
	peerServerID  string
	// zeroRated means the owner is not billed for the session; see zeroRated in
	// zerorating.go. It holds for the session's whole life.
	zeroRated bool

	// Owners are looked up on the first report, not at brokering: most sessions are
	// short and only those that carry bytes are worth the queries.
	resolved        bool
	ownerID         string
	consumerOwnerID string

	touched time.Time
}

// carries reports whether the tower put serverID on that segment of the session.
// Without a peer the entry server carries both ends; with one, the entry server
// faces the consumer and the peer faces the exporter.
func (rs relayedSession) carries(serverID string, leg protocol.TrafficLeg) bool {
	switch leg {
	case protocol.TrafficLegBoth:
		return rs.peerServerID == "" && serverID == rs.entryServerID
	case protocol.TrafficLegConsumer:
		return rs.peerServerID != "" && serverID == rs.entryServerID
	case protocol.TrafficLegExporter:
		return rs.peerServerID != "" && serverID == rs.peerServerID
	}
	return false
}

// sessionLedger is the tower's memory of relayed sessions, for attributing reports.
type sessionLedger struct {
	mu        sync.Mutex
	sessions  map[string]*relayedSession
	lastPrune time.Time
}

func newSessionLedger() *sessionLedger {
	return &sessionLedger{sessions: make(map[string]*relayedSession)}
}

func (l *sessionLedger) put(id string, rs *relayedSession) {
	now := time.Now()
	rs.touched = now
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sessions[id] = rs
	// Pruned at most once a minute, so a burst of brokering does not walk the ledger
	// each time.
	if now.Sub(l.lastPrune) < time.Minute {
		return
	}
	l.lastPrune = now
	for k, v := range l.sessions {
		if now.Sub(v.touched) > relayedSessionIdle {
			delete(l.sessions, k)
		}
	}
}

// get returns a copy of the session and marks it alive.
func (l *sessionLedger) get(id string) (relayedSession, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	rs, ok := l.sessions[id]
	if !ok || time.Since(rs.touched) > relayedSessionIdle {
		return relayedSession{}, false
	}
	rs.touched = time.Now()
	return *rs, true
}

func (l *sessionLedger) setOwners(id, ownerID, consumerOwnerID string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if rs, ok := l.sessions[id]; ok {
		rs.resolved = true
		rs.ownerID = ownerID
		rs.consumerOwnerID = consumerOwnerID
	}
}

// trafficState is the tower's traffic machinery. pipe is nil when traffic is off;
// query is nil when this tower cannot read traffic back.
type trafficState struct {
	pipe   *traffic.Pipeline
	query  traffic.Querier
	ledger relayLedger

	closeQuery func() error
	closeOnce  sync.Once

	// seqs, in a cluster, keeps lastSeq in valkey instead, so a report resent to a
	// different tower after its acknowledgement was lost is still recognised.
	seqs *clusterSeqs

	seqMu sync.Mutex
	// lastSeq is the newest report sequence taken from each server, so a report resent
	// after its acknowledgement was lost is not counted twice.
	lastSeq map[string]uint64
}

// charge is told what each stored batch held, for the relay budgets.
func newTrafficState(cfg config.TrafficConfig, db *gorm.DB, charge func(context.Context, []traffic.Event)) (*trafficState, error) {
	t := &trafficState{ledger: newSessionLedger(), lastSeq: make(map[string]uint64)}
	switch cfg.Backend {
	case "", config.TrafficBackendGORM:
		retention := cfg.Retention.Duration()
		if retention <= 0 {
			retention = config.DefaultTrafficRetention.Duration()
		}
		store := traffic.NewGORM(db, retention)
		t.pipe = traffic.NewPipeline(chargingSink{store, charge})
		t.query = store
	case config.TrafficBackendKafka:
		sink, err := traffic.NewKafka(traffic.KafkaOptions{
			Brokers:       cfg.Kafka.Brokers,
			Topic:         cfg.Kafka.Topic,
			TLS:           cfg.Kafka.TLS,
			SASLMechanism: cfg.Kafka.SASLMechanism,
			Username:      cfg.Kafka.Username,
			Password:      cfg.Kafka.Password,
		})
		if err != nil {
			return nil, err
		}
		if ch := cfg.ClickHouse; len(ch.Hosts) > 0 {
			database := ch.Database
			if database == "" {
				database = config.DefaultTrafficClickHouseDatabase
			}
			ch, err := traffic.OpenClickHouse(traffic.ClickHouseConn{
				Hosts: ch.Hosts, Database: database, User: ch.User, Password: ch.Password,
			})
			if err != nil {
				_ = sink.Close()
				return nil, err
			}
			t.query = ch
			t.closeQuery = ch.Close
		} else {
			logs.Warnf("traffic is streamed to Kafka but no ClickHouse hosts are set, so this tower cannot answer traffic queries")
		}
		t.pipe = traffic.NewPipeline(chargingSink{sink, charge})
	case config.TrafficBackendOff:
	default:
		return nil, fmt.Errorf("tower: unknown traffic backend %q: use %q, %q or %q",
			cfg.Backend, config.TrafficBackendGORM, config.TrafficBackendKafka, config.TrafficBackendOff)
	}
	return t, nil
}

// close writes what is buffered and releases the backend. It is safe to call twice.
func (t *trafficState) close() {
	t.closeOnce.Do(func() {
		if t.pipe != nil {
			_ = t.pipe.Close()
		}
		if t.closeQuery != nil {
			_ = t.closeQuery()
		}
	})
}

func (t *trafficState) seenReport(serverID string, seq uint64) bool {
	if t.seqs != nil {
		return seq <= t.seqs.last(serverID)
	}
	t.seqMu.Lock()
	defer t.seqMu.Unlock()
	return seq <= t.lastSeq[serverID]
}

func (t *trafficState) tookReport(serverID string, seq uint64) {
	if t.seqs != nil {
		t.seqs.took(serverID, seq)
		return
	}
	t.seqMu.Lock()
	t.lastSeq[serverID] = max(t.lastSeq[serverID], seq)
	t.seqMu.Unlock()
}

func (s *Server) recordRelayedSession(sessionID string, consumer *rpcConn, tunnel model.Tunnel, entryID, peerID string, zeroRated bool) {
	if s.traffic == nil || s.traffic.pipe == nil {
		return
	}
	s.traffic.ledger.put(sessionID, &relayedSession{
		tunnelID:         tunnel.ID,
		exporterClientID: tunnel.ClientID,
		consumerID:       consumer.id,
		consumerRole:     consumer.role,
		entryServerID:    entryID,
		peerServerID:     peerID,
		zeroRated:        zeroRated,
	})
}

// The ack means the tower has the records. A refusal leaves them with the server,
// which sends them again.
func (s *Server) handleTrafficReport(ctx context.Context, conn *rpcConn, env protocol.Envelope) {
	var report protocol.TrafficReportPayload
	if err := json.Unmarshal(env.Payload, &report); err != nil {
		s.sendError(conn, env.ID, "invalid traffic report")
		return
	}
	ack := func() {
		payload, _ := json.Marshal(protocol.TrafficReportAckPayload{Seq: report.Seq})
		_ = conn.send(protocol.Envelope{Type: protocol.MsgTrafficReportAck, ID: env.ID, Payload: payload})
	}
	t := s.traffic
	if t == nil || t.pipe == nil {
		ack()
		return
	}

	if t.seenReport(conn.id, report.Seq) {
		ack()
		return
	}

	var events []traffic.Event
	if conn.role == protocol.RoleServer {
		events = s.attributeTraffic(ctx, conn.id, report)
	} else {
		events = s.attributeP2PTraffic(ctx, conn.id, report)
	}
	if !t.pipe.Offer(events) {
		s.sendError(conn, env.ID, "the tower is not keeping up with traffic reports; resend later")
		return
	}
	t.tookReport(conn.id, report.Seq)
	ack()
}

// reportWindow returns a report's window, replaced by the tower's clock when the
// reporter's is skewed, because every query is judged by the tower's clock.
func reportWindow(report protocol.TrafficReportPayload) (start, end time.Time) {
	start, end = report.WindowStart, report.WindowEnd
	if now := time.Now(); end.After(now.Add(maxReportSkew)) || end.Before(start) {
		return now, now
	}
	return start, end
}

// maxP2PReportBytes is the most a client may claim for one session and direction in
// one report. No link carries a tebibyte in a report interval, and a larger count
// could not be stored: the write would fail and hold up everyone's traffic behind it.
const maxP2PReportBytes = 1 << 40

// storableSessionID reports whether a client's word for a session id fits the stored
// column on every database: a tower-issued id always does.
func storableSessionID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, c := range []byte(id) {
		if c != '-' && c != '_' && (c < '0' || c > '9') && (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') {
			return false
		}
	}
	return true
}

// attributeP2PTraffic turns an exporting client's report of what it served peer to peer
// into events. The client is trusted for nothing but its own byte counts: a record is
// kept only for a tunnel that client exports, so it cannot write another owner's rows,
// and the consumer comes from the tower's record of the session. A count is refused
// only when storing it could fail.
func (s *Server) attributeP2PTraffic(ctx context.Context, clientID string, report protocol.TrafficReportPayload) []traffic.Event {
	start, end := reportWindow(report)
	ownerID := s.clientOwner(ctx, clientID)
	exports := map[string]bool{}
	events := make([]traffic.Event, 0, len(report.Records))
	for _, rec := range report.Records {
		if rec.BytesUp > maxP2PReportBytes || rec.BytesDown > maxP2PReportBytes || !storableSessionID(rec.SessionID) {
			logs.Warnf("traffic: client %s reported peer-to-peer traffic that cannot be stored (%d bytes up, %d down); ignoring it",
				clientID, rec.BytesUp, rec.BytesDown)
			continue
		}
		mine, ok := exports[rec.TunnelID]
		if !ok {
			var n int64
			s.db.WithContext(ctx).Model(&model.Tunnel{}).
				Where("id = ? AND client_id = ?", rec.TunnelID, clientID).Count(&n)
			mine = n > 0
			exports[rec.TunnelID] = mine
		}
		if !mine {
			logs.Warnf("traffic: client %s reported peer-to-peer traffic for tunnel %s, which it does not export; ignoring it",
				clientID, rec.TunnelID)
			continue
		}
		ev := traffic.Event{
			SessionID: rec.SessionID,
			TunnelID:  rec.TunnelID,
			// Both ends of the session in one record, like a server carrying it end to end,
			// so every leg filter counts it once.
			Leg:              protocol.TrafficLegBoth,
			Path:             traffic.PathP2P,
			ExporterClientID: clientID,
			OwnerID:          ownerID,
			BytesUp:          rec.BytesUp,
			BytesDown:        rec.BytesDown,
			StreamsOpened:    rec.StreamsOpened,
			StreamsClosed:    rec.StreamsClosed,
			WindowStart:      start,
			WindowEnd:        end,
		}
		if rs, ok := s.traffic.ledger.get(rec.SessionID); ok {
			if rs.entryServerID != "" || rs.tunnelID != rec.TunnelID || rs.exporterClientID != clientID {
				logs.Warnf("traffic: client %s reported session %s as peer-to-peer, which the tower did not broker to it that way; ignoring it",
					clientID, rec.SessionID)
				continue
			}
			if !rs.resolved {
				rs.consumerOwnerID = s.agentOwner(ctx, rs.consumerRole, rs.consumerID)
				s.traffic.ledger.setOwners(rec.SessionID, ownerID, rs.consumerOwnerID)
			}
			ev.ConsumerID = rs.consumerID
			ev.ConsumerRole = string(rs.consumerRole)
			ev.ConsumerOwnerID = rs.consumerOwnerID
			ev.Attributed = true
		}
		events = append(events, ev)
	}
	return events
}

func (s *Server) attributeTraffic(ctx context.Context, serverID string, report protocol.TrafficReportPayload) []traffic.Event {
	start, end := reportWindow(report)

	// Sessions the tower no longer remembers are attributed by tunnel, looked up once
	// per report.
	tunnelOwners := map[string][2]string{}
	events := make([]traffic.Event, 0, len(report.Records))
	for _, rec := range report.Records {
		ev := traffic.Event{
			ServerID:      serverID,
			SessionID:     rec.SessionID,
			TunnelID:      rec.TunnelID,
			Leg:           rec.Leg,
			Path:          traffic.PathRelayed,
			BytesUp:       rec.BytesUp,
			BytesDown:     rec.BytesDown,
			StreamsOpened: rec.StreamsOpened,
			StreamsClosed: rec.StreamsClosed,
			SrcIP:         rec.SrcIP,
			SrcPort:       rec.SrcPort,
			DstIP:         rec.DstIP,
			DstPort:       rec.DstPort,
			Protocol:      rec.Protocol,
			StreamsDenied: rec.StreamsDenied,
			DenyReason:    rec.DenyReason,
			WindowStart:   start,
			WindowEnd:     end,
		}
		// The server repeats what its offer said, which still holds once the tower has
		// forgotten the session.
		zeroRated := rec.ZeroRated
		// A refused stream is reported by whichever server the consumer reached, before any
		// segment existed, so it is checked against the session alone. It carries no bytes.
		denial := rec.StreamsDenied > 0 && rec.BytesUp == 0 && rec.BytesDown == 0 && rec.StreamsOpened == 0
		if rec.Leg != protocol.TrafficLegConsumer && rec.Leg != protocol.TrafficLegExporter && rec.Leg != protocol.TrafficLegBoth {
			logs.Warnf("traffic: server %s reported session %s on unknown segment %q; ignoring it",
				serverID, rec.SessionID, rec.Leg)
			continue
		}

		if rs, ok := s.traffic.ledger.get(rec.SessionID); ok {
			if (!denial && !rs.carries(serverID, rec.Leg)) || rec.TunnelID != rs.tunnelID {
				logs.Warnf("traffic: server %s reported the %s segment of session %s, which the tower did not route through it; ignoring it",
					serverID, rec.Leg, rec.SessionID)
				continue
			}
			if !rs.resolved {
				rs.ownerID = s.clientOwner(ctx, rs.exporterClientID)
				rs.consumerOwnerID = s.agentOwner(ctx, rs.consumerRole, rs.consumerID)
				s.traffic.ledger.setOwners(rec.SessionID, rs.ownerID, rs.consumerOwnerID)
			}
			ev.ExporterClientID = rs.exporterClientID
			ev.OwnerID = rs.ownerID
			ev.ConsumerID = rs.consumerID
			ev.ConsumerRole = string(rs.consumerRole)
			ev.ConsumerOwnerID = rs.consumerOwnerID
			ev.Attributed = true
			// A server from before zero-rating repeats nothing.
			zeroRated = zeroRated || rs.zeroRated
		} else {
			owners, ok := tunnelOwners[rec.TunnelID]
			if !ok {
				var tunnel model.Tunnel
				if err := s.db.WithContext(ctx).Select("id", "client_id").
					Where("id = ?", rec.TunnelID).First(&tunnel).Error; err == nil {
					owners = [2]string{tunnel.ClientID, s.clientOwner(ctx, tunnel.ClientID)}
				}
				tunnelOwners[rec.TunnelID] = owners
			}
			ev.ExporterClientID, ev.OwnerID = owners[0], owners[1]
		}
		if zeroRated {
			ev.Rating = traffic.RatingZero
		}
		events = append(events, ev)
	}
	return events
}

// clientOwner returns a client's owner, or empty when it is gone.
func (s *Server) clientOwner(ctx context.Context, clientID string) string {
	var c model.Client
	if clientID == "" || s.db.WithContext(ctx).Select("id", "owner_id").Where("id = ?", clientID).First(&c).Error != nil {
		return ""
	}
	return c.OwnerID
}

func (s *Server) agentOwner(ctx context.Context, role protocol.Role, id string) string {
	if role != protocol.RoleServer {
		return s.clientOwner(ctx, id)
	}
	var srv model.Server
	if id == "" || s.db.WithContext(ctx).Select("id", "owner_id").Where("id = ?", id).First(&srv).Error != nil {
		return ""
	}
	return srv.OwnerID
}

// --- query API ---

// defaultTrafficRange is how far back a query looks when it names no start.
const defaultTrafficRange = 24 * time.Hour

func (s *Server) registerTrafficRoutes(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "query-traffic",
		Method:      http.MethodGet,
		Path:        "/v1/traffic",
		Summary:     "Query traffic the caller can see",
		Description: "Sums the bytes that crossed tunnels, over a time range, optionally bucketed by step " +
			"and grouped by tunnel, consumer, server, owner, session, leg, type or rating. A caller sees traffic " +
			"of tunnels its owner exports and of sessions its owner consumed; an admin sees all. " +
			"Relayed traffic is counted by the servers that carried it. Peer-to-peer traffic crosses " +
			"no server: it is what the exporting client reported, unverified, and a client may be " +
			"set not to report it. Ask for type=relayed and rating=standard for anything that is billed.",
		Tags: []string{"management"},
	}, s.handleQueryTraffic)
}

type queryTrafficInput struct {
	From       string `query:"from" doc:"Start of the range, RFC 3339 (default: 24h before to)"`
	To         string `query:"to" doc:"End of the range, RFC 3339, exclusive (default: now)"`
	Step       string `query:"step" doc:"Bucket width, e.g. 1m, 1h, 24h; whole minutes. Empty totals the range"`
	GroupBy    string `query:"group_by" doc:"Comma-separated: tunnel, consumer, server, owner, session, leg, type, rating, src_ip, dst_ip, protocol, deny_reason"`
	Type       string `query:"type" enum:"relayed,p2p,combined" default:"combined" doc:"Which traffic to count. \"relayed\" is what servers carried and the only traffic that can be billed; \"p2p\" is what exporting clients say they served peer to peer; \"combined\" is both"`
	Rating     string `query:"rating" enum:"standard,zero" doc:"Only traffic of this rating. \"zero\" is relayed traffic an admin exempted from billing; \"standard\" is all the rest. Empty counts both"`
	TunnelID   string `query:"tunnel_id"`
	ConsumerID string `query:"consumer_id" doc:"The consuming client or server"`
	ServerID   string `query:"server_id"`
	SessionID  string `query:"session_id"`
	OwnerID    string `query:"owner_id" doc:"Only tunnels exported by this owner"`
	SrcIP      string `query:"src_ip" doc:"Only consumers connecting from this address"`
	DstIP      string `query:"dst_ip" doc:"Only consumers reaching this server address"`
	Leg        string `query:"leg" enum:"consumer,exporter,all" default:"consumer" doc:"Which client segment to count. \"consumer\" or \"exporter\" counts every session once, from that side; \"all\" counts what each server carried, so a session meshed across two servers counts twice"`
}

type queryTrafficOutput struct {
	Body protocol.TrafficResponse
}

func (s *Server) handleQueryTraffic(ctx context.Context, in *queryTrafficInput) (*queryTrafficOutput, error) {
	if s.traffic == nil || s.traffic.query == nil {
		return nil, huma.Error501NotImplemented(traffic.ErrNoQuerier.Error())
	}

	q, err := buildTrafficQuery(in, time.Now().UTC())
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	p := principalFromContext(ctx)
	if !s.hasGlobalReach(ctx, p) {
		// Readable owners see their tunnels' traffic and what they consumed of others'.
		q.Scope = append([]string{}, readableOwnerIDs(p)...)
	}

	rows, err := s.traffic.query.Query(ctx, q)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, err
		}
		// A proxy in front may replace a 502's body, so the cause has to be in the log too.
		logs.Warnf("traffic: query failed: %v", err)
		return nil, huma.Error502BadGateway("query traffic", err)
	}

	out := protocol.TrafficResponse{
		From:    q.From.Format(time.RFC3339),
		To:      q.To.Format(time.RFC3339),
		GroupBy: make([]string, 0, len(q.GroupBy)),
		Rows:    make([]protocol.TrafficRow, 0, len(rows)),
	}
	if out.Type = q.Path; out.Type == "" {
		out.Type = "combined"
	}
	if q.Step > 0 {
		out.Step = q.Step.String()
	}
	for _, d := range q.GroupBy {
		out.GroupBy = append(out.GroupBy, string(d))
	}
	for _, r := range rows {
		row := protocol.TrafficRow{
			TunnelID:      r.TunnelID,
			ConsumerID:    r.ConsumerID,
			ServerID:      r.ServerID,
			OwnerID:       r.OwnerID,
			SessionID:     r.SessionID,
			Leg:           r.Leg,
			Type:          r.Type,
			Rating:        r.Rating,
			SrcIP:         r.SrcIP,
			DstIP:         r.DstIP,
			Protocol:      r.Protocol,
			DenyReason:    r.DenyReason,
			BytesUp:       r.BytesUp,
			BytesDown:     r.BytesDown,
			StreamsOpened: r.StreamsOpened,
			StreamsDenied: r.StreamsDenied,
		}
		if !r.Bucket.IsZero() {
			row.Bucket = r.Bucket.Format(time.RFC3339)
		}
		out.Rows = append(out.Rows, row)
	}
	return &queryTrafficOutput{Body: out}, nil
}

func buildTrafficQuery(in *queryTrafficInput, now time.Time) (traffic.Query, error) {
	q := traffic.Query{
		To:         now,
		TunnelID:   in.TunnelID,
		ConsumerID: in.ConsumerID,
		ServerID:   in.ServerID,
		SessionID:  in.SessionID,
		OwnerID:    in.OwnerID,
		SrcIP:      in.SrcIP,
		DstIP:      in.DstIP,
		Rating:     in.Rating,
	}
	if in.To != "" {
		to, err := time.Parse(time.RFC3339, in.To)
		if err != nil {
			return q, fmt.Errorf("to: %w", err)
		}
		q.To = to.UTC()
	}
	q.From = q.To.Add(-defaultTrafficRange)
	if in.From != "" {
		from, err := time.Parse(time.RFC3339, in.From)
		if err != nil {
			return q, fmt.Errorf("from: %w", err)
		}
		q.From = from.UTC()
	}
	if !q.From.Before(q.To) {
		return q, fmt.Errorf("from must be before to")
	}
	if in.Step != "" {
		step, err := time.ParseDuration(in.Step)
		if err != nil {
			return q, fmt.Errorf("step: %w", err)
		}
		if step < time.Minute || step%time.Minute != 0 {
			return q, fmt.Errorf("step must be a whole number of minutes, at least 1m")
		}
		q.Step = step
	}
	dims, err := traffic.ParseDims([]string{in.GroupBy})
	if err != nil {
		return q, err
	}
	q.GroupBy = dims
	// A session has one record per client side in every window, so counting one side
	// counts each session once whether or not it crossed a second server.
	switch in.Leg {
	case "", string(protocol.TrafficLegConsumer):
		q.Legs = []protocol.TrafficLeg{protocol.TrafficLegConsumer, protocol.TrafficLegBoth}
	case string(protocol.TrafficLegExporter):
		q.Legs = []protocol.TrafficLeg{protocol.TrafficLegExporter, protocol.TrafficLegBoth}
	case "all":
	default:
		return q, fmt.Errorf("leg must be consumer, exporter or all")
	}
	switch in.Type {
	case "", "combined":
	case traffic.PathRelayed, traffic.PathP2P:
		q.Path = in.Type
	default:
		return q, fmt.Errorf("type must be relayed, p2p or combined")
	}
	switch in.Rating {
	case "", traffic.RatingStandard, traffic.RatingZero:
	default:
		return q, fmt.Errorf("rating must be standard or zero")
	}
	return q, nil
}
