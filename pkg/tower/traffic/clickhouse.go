package traffic

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/PacketStream-LLC/mole/internal/logs"
)

// ClickHouse layout for traffic consumed from Kafka: every statement ON CLUSTER,
// storage in replicated _local tables on each node, Distributed tables to read.
//
//	relay_traffic_queue_local     ENGINE = Kafka, reading the topic
//	  -> relay_traffic_mv_local
//	relay_traffic_local           every event, per session (raw deltas)
//	  -> relay_traffic_1m_mv_local
//	relay_traffic_1m_local        per-minute sums without the session
//	relay_traffic, relay_traffic_1m   Distributed over the two _local tables
//
// The raw table answers single-session queries and has a short retention;
// everything else reads the smaller per-minute table. SummingMergeTree collapses
// rows in the background, so queries still sum(). The views fire on local inserts
// only, so a part a replica fetches is not counted twice.
const (
	chRawTable = "relay_traffic"
	chAggTable = "relay_traffic_1m"

	chRawRetentionDays = 30
	chAggRetentionDays = 400
)

// ClickHouseDDLGenerator renders the traffic schema.
type ClickHouseDDLGenerator struct {
	Cluster     string
	Database    string
	LocalSuffix string
	// Brokers and Topic are what the Kafka engine table consumes.
	Brokers string
	Topic   string
	// ConsumerGroupPrefix and ConsumerGroupVersion name the Kafka consumer group:
	// <prefix><topic>-<version>.
	ConsumerGroupPrefix  string
	ConsumerGroupVersion string
	SkipBrokenMessages   int
	// DropTables emits a DROP before each CREATE, to recreate everything.
	DropTables bool
}

// NewClickHouseDDLGenerator returns a generator with the default schema names.
func NewClickHouseDDLGenerator() *ClickHouseDDLGenerator {
	return &ClickHouseDDLGenerator{
		Cluster:              "cluster_1S_2R",
		Database:             "mole",
		LocalSuffix:          "_local",
		Topic:                DefaultKafkaTopic,
		ConsumerGroupPrefix:  "clickhouse-",
		ConsumerGroupVersion: "v1",
		SkipBrokenMessages:   100,
	}
}

func (g *ClickHouseDDLGenerator) qualified(name string) string { return g.Database + "." + name }

func (g *ClickHouseDDLGenerator) consumerGroup() string {
	name := g.ConsumerGroupPrefix + g.Topic
	if g.ConsumerGroupVersion != "" {
		name += "-" + g.ConsumerGroupVersion
	}
	return name
}

// chColumn is one column of a storage table. Codec is left off the Distributed table,
// which stores nothing.
type chColumn struct{ name, typ, codec string }

var chRawColumns = []chColumn{
	{"window_start", "DateTime64(3, 'UTC')", "CODEC(Delta, ZSTD)"},
	{"window_end", "DateTime64(3, 'UTC')", "CODEC(Delta, ZSTD)"},
	{"server_id", "LowCardinality(String)", ""},
	{"session_id", "String", ""},
	{"tunnel_id", "String", ""},
	{"leg", "LowCardinality(String)", ""},
	{"exporter_client_id", "String", ""},
	{"owner_id", "String", ""},
	{"consumer_id", "String", ""},
	{"consumer_role", "LowCardinality(String)", ""},
	{"consumer_owner_id", "String", ""},
	{"attributed", "UInt8", ""},
	{"bytes_up", "UInt64", "CODEC(T64, ZSTD)"},
	{"bytes_down", "UInt64", "CODEC(T64, ZSTD)"},
	{"streams_opened", "UInt32", ""},
	{"streams_closed", "UInt32", ""},
	{"src_ip", "String", ""},
	{"src_port", "UInt16", ""},
	{"dst_ip", "String", ""},
	{"dst_port", "UInt16", ""},
	{"protocol", "LowCardinality(String)", ""},
	{"streams_denied", "UInt32", ""},
	{"deny_reason", "LowCardinality(String)", ""},
	chPathColumn,
	chRatingColumn,
}

// chPathColumn is last in both tables and defaulted, so ALTER ... ADD COLUMN on a
// deployment from before peer-to-peer was counted gives the same schema as a fresh one,
// with every existing row relayed. It is not in the per-minute sorting key: a p2p row has
// an empty server_id, so it never shares a key with a relayed row.
var chPathColumn = chColumn{"path", "LowCardinality(String) DEFAULT 'relayed'", ""}

// chRatingColumn comes after path for the same reason: it is what ALTER gives a
// deployment from before zero-rating, with every existing row standard (empty). It ends
// the per-minute sorting key, since one tunnel and consumer can have traffic of both
// ratings in a minute. A column added to a sorting key may not have a default.
var chRatingColumn = chColumn{"rating", "LowCardinality(String)", ""}

var chAggColumns = []chColumn{
	{"bucket", "DateTime('UTC')", ""},
	{"owner_id", "String", ""},
	{"tunnel_id", "String", ""},
	{"consumer_id", "String", ""},
	{"consumer_owner_id", "String", ""},
	{"server_id", "LowCardinality(String)", ""},
	{"leg", "LowCardinality(String)", ""},
	{"bytes_up", "UInt64", ""},
	{"bytes_down", "UInt64", ""},
	{"streams_opened", "UInt64", ""},
	{"streams_closed", "UInt64", ""},
	{"streams_denied", "UInt64", ""},
	chPathColumn,
	chRatingColumn,
}

func chColumns(cols []chColumn, withCodec bool) string {
	lines := make([]string, len(cols))
	for i, c := range cols {
		lines[i] = "    " + c.name + " " + c.typ
		if withCodec && c.codec != "" {
			lines[i] += " " + c.codec
		}
	}
	return strings.Join(lines, ",\n")
}

func (g *ClickHouseDDLGenerator) drop(sb *strings.Builder, kind, name string) {
	fmt.Fprintf(sb, "DROP %s IF EXISTS %s ON CLUSTER %s SYNC;\n", kind, g.qualified(name), g.Cluster)
}

// GenerateProvisionAll emits the full DDL: the storage _local and Distributed tables,
// the Kafka queue, and the views between them.
func (g *ClickHouseDDLGenerator) GenerateProvisionAll() string {
	var sb strings.Builder
	sb.WriteString("-- ClickHouse provisioning for mole relayed traffic (Kafka engine ingest)\n")
	fmt.Fprintf(&sb, "-- Cluster:  %s\n", g.Cluster)
	fmt.Fprintf(&sb, "-- Database: %s\n", g.Database)
	fmt.Fprintf(&sb, "-- Brokers:  %s\n\n", g.Brokers)
	fmt.Fprintf(&sb, "CREATE DATABASE IF NOT EXISTS %s ON CLUSTER %s;\n\n", g.Database, g.Cluster)

	rawLocal, aggLocal := chRawTable+g.LocalSuffix, chAggTable+g.LocalSuffix
	queue := chRawTable + "_queue" + g.LocalSuffix
	rawMV, aggMV := chRawTable+"_mv"+g.LocalSuffix, chAggTable+"_mv"+g.LocalSuffix

	fmt.Fprintf(&sb, "-- ===== %s =====\n\n", g.Topic)

	// Storage and the Distributed tables over it.
	if g.DropTables {
		g.drop(&sb, "TABLE", rawLocal)
	}
	fmt.Fprintf(&sb, `CREATE TABLE IF NOT EXISTS %s ON CLUSTER %s
(
%s
)
    ENGINE = ReplicatedMergeTree()
        PARTITION BY toYYYYMM(window_end)
        ORDER BY (owner_id, tunnel_id, window_end, session_id)
        TTL toDateTime(window_end) + INTERVAL %d DAY;

`, g.qualified(rawLocal), g.Cluster, chColumns(chRawColumns, true), chRawRetentionDays)
	if g.DropTables {
		g.drop(&sb, "TABLE", aggLocal)
	}
	fmt.Fprintf(&sb, `CREATE TABLE IF NOT EXISTS %s ON CLUSTER %s
(
%s
)
    ENGINE = ReplicatedSummingMergeTree((bytes_up, bytes_down, streams_opened, streams_closed, streams_denied))
        PARTITION BY toYYYYMM(bucket)
        ORDER BY (owner_id, tunnel_id, consumer_id, consumer_owner_id, server_id, leg, bucket, rating)
        TTL bucket + INTERVAL %d DAY;

`, g.qualified(aggLocal), g.Cluster, chColumns(chAggColumns, true), chAggRetentionDays)
	for _, t := range []struct {
		name  string
		local string
		cols  []chColumn
	}{{chRawTable, rawLocal, chRawColumns}, {chAggTable, aggLocal, chAggColumns}} {
		if g.DropTables {
			g.drop(&sb, "TABLE", t.name)
		}
		fmt.Fprintf(&sb, `CREATE TABLE IF NOT EXISTS %s ON CLUSTER %s
(
%s
)
    ENGINE = Distributed('%s', '%s', '%s', rand());

`, g.qualified(t.name), g.Cluster, chColumns(t.cols, false), g.Cluster, g.Database, t.local)
	}

	// The Kafka consumer.
	if g.DropTables {
		g.drop(&sb, "TABLE", queue)
	}
	fmt.Fprintf(&sb, `CREATE TABLE IF NOT EXISTS %s ON CLUSTER %s
(
    server_id String,
    session_id String,
    tunnel_id String,
    leg String,
    exporter_client_id String,
    owner_id String,
    consumer_id String,
    consumer_role String,
    consumer_owner_id String,
    attributed UInt8,
    bytes_up UInt64,
    bytes_down UInt64,
    streams_opened UInt32,
    streams_closed UInt32,
    src_ip String,
    src_port UInt16,
    dst_ip String,
    dst_port UInt16,
    protocol String,
    streams_denied UInt32,
    deny_reason String,
    window_start_ms Int64,
    window_end_ms Int64,
    path String,
    rating String
)
    ENGINE = Kafka
    SETTINGS
        kafka_broker_list = '%s',
        kafka_topic_list = '%s',
        kafka_group_name = '%s',
        kafka_format = 'JSONEachRow',
        kafka_skip_broken_messages = %d;

`, g.qualified(queue), g.Cluster, g.Brokers, g.Topic, g.consumerGroup(), g.SkipBrokenMessages)

	// The views, last, and the one reading the queue last of all: consuming starts when it
	// is attached, and a row stored before the per-minute view exists never reaches it.
	if g.DropTables {
		g.drop(&sb, "VIEW", aggMV)
	}
	fmt.Fprintf(&sb, `CREATE MATERIALIZED VIEW IF NOT EXISTS %s ON CLUSTER %s
    TO %s
    AS SELECT
        toStartOfMinute(window_end) AS bucket,
        owner_id, tunnel_id, consumer_id, consumer_owner_id, server_id, leg, path, rating,
        sum(bytes_up) AS bytes_up,
        sum(bytes_down) AS bytes_down,
        sum(toUInt64(streams_opened)) AS streams_opened,
        sum(toUInt64(streams_closed)) AS streams_closed,
        sum(toUInt64(streams_denied)) AS streams_denied
    FROM %s
    GROUP BY bucket, owner_id, tunnel_id, consumer_id, consumer_owner_id, server_id, leg, path, rating;

`, g.qualified(aggMV), g.Cluster, g.qualified(aggLocal), g.qualified(rawLocal))
	if g.DropTables {
		g.drop(&sb, "VIEW", rawMV)
	}
	fmt.Fprintf(&sb, `CREATE MATERIALIZED VIEW IF NOT EXISTS %s ON CLUSTER %s
    TO %s
    AS SELECT
        fromUnixTimestamp64Milli(window_start_ms, 'UTC') AS window_start,
        fromUnixTimestamp64Milli(window_end_ms, 'UTC') AS window_end,
        server_id, session_id, tunnel_id, leg,
        exporter_client_id, owner_id, consumer_id, consumer_role, consumer_owner_id,
        attributed, bytes_up, bytes_down, streams_opened, streams_closed,
        src_ip, src_port, dst_ip, dst_port, protocol, streams_denied, deny_reason,
        if(path = '', 'relayed', path) AS path,
        rating
    FROM %s;

`, g.qualified(rawMV), g.Cluster, g.qualified(rawLocal), g.qualified(queue))

	return sb.String()
}

// GenerateTeardown drops the queue table and views, which stops ingestion and keeps
// the data. With includeStorage it drops the _local and Distributed tables too.
func (g *ClickHouseDDLGenerator) GenerateTeardown(includeStorage bool) string {
	var sb strings.Builder
	sb.WriteString("-- ClickHouse teardown for mole relayed traffic (Kafka engine ingest)\n")
	if includeStorage {
		sb.WriteString("-- WARNING: --purge drops the storage + Distributed tables too (DATA LOSS).\n")
	} else {
		sb.WriteString("-- Drops the queue table and materialized views only.\n")
		sb.WriteString("-- The _local storage and Distributed tables (your data) are kept.\n")
	}
	sb.WriteString("\n")
	fmt.Fprintf(&sb, "-- ===== %s =====\n", g.Topic)
	g.drop(&sb, "VIEW", chRawTable+"_mv"+g.LocalSuffix)
	g.drop(&sb, "VIEW", chAggTable+"_mv"+g.LocalSuffix)
	g.drop(&sb, "TABLE", chRawTable+"_queue"+g.LocalSuffix)
	if includeStorage {
		for _, t := range []string{chRawTable, chAggTable} {
			g.drop(&sb, "TABLE", t)
			g.drop(&sb, "TABLE", t+g.LocalSuffix)
		}
	}
	sb.WriteString("\n")
	return sb.String()
}

// SplitStatements splits a generated DDL script into statements, dropping comments
// and blank lines. The HTTP interface runs one statement at a time.
func SplitStatements(ddl string) []string {
	var stmts []string
	for _, raw := range strings.Split(ddl, ";") {
		var lines []string
		for _, line := range strings.Split(raw, "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, "--") {
				continue
			}
			lines = append(lines, line)
		}
		if stmt := strings.TrimSpace(strings.Join(lines, "\n")); stmt != "" {
			stmts = append(stmts, stmt)
		}
	}
	return stmts
}

// ClickHouse queries traffic that a Kafka-backed tower streamed into ClickHouse.
type ClickHouse struct {
	conn driver.Conn
}

// ClickHouseConn is where to reach ClickHouse: HTTP hosts ("10.0.0.1:8123", with or
// without a scheme), the database and the user.
type ClickHouseConn struct {
	Hosts    []string
	Database string
	User     string
	Password string
}

// OpenClickHouse prepares a connection over ClickHouse's HTTP interface. It does not
// dial: the tower must start, and keep brokering tunnels, while ClickHouse is down, so
// a query is what finds out.
func OpenClickHouse(c ClickHouseConn) (*ClickHouse, error) {
	if len(c.Hosts) == 0 {
		return nil, fmt.Errorf("traffic: no ClickHouse hosts")
	}
	opts := &clickhouse.Options{
		Protocol: clickhouse.HTTP,
		Auth:     clickhouse.Auth{Database: c.Database, Username: c.User, Password: c.Password},
	}
	for _, h := range c.Hosts {
		h = strings.TrimSpace(h)
		h = strings.TrimPrefix(h, "jdbc:clickhouse://")
		if rest, ok := strings.CutPrefix(h, "https://"); ok {
			h = rest
			opts.TLS = &tls.Config{MinVersion: tls.VersionTLS12}
		}
		h = strings.TrimPrefix(h, "http://")
		opts.Addr = append(opts.Addr, strings.TrimRight(h, "/"))
	}
	conn, err := clickhouse.Open(opts)
	if err != nil {
		return nil, fmt.Errorf("traffic: clickhouse: %w", err)
	}
	return &ClickHouse{conn: conn}, nil
}

// Query answers from the per-minute table, or from the raw table when the query is
// about sessions, which the per-minute table does not keep.
func (c *ClickHouse) Query(ctx context.Context, q Query) ([]Row, error) {
	table, timeCol := chAggTable, "bucket"
	if q.perSession() {
		table, timeCol = chRawTable, "window_end"
	}

	var selects, groups []string
	step := q.stepSeconds()
	if step > 0 {
		selects = append(selects,
			fmt.Sprintf("toInt64(toUnixTimestamp(toStartOfInterval(%s, INTERVAL %d SECOND))) AS b", timeCol, step))
		groups = append(groups, "b")
	}
	for _, d := range q.GroupBy {
		selects = append(selects, dimColumns[d])
		groups = append(groups, dimColumns[d])
	}
	selects = append(selects, "sum(bytes_up)", "sum(bytes_down)", "sum(toUInt64(streams_opened))",
		"sum(toUInt64(streams_denied))")

	where := []string{timeCol + " >= ?", timeCol + " < ?"}
	args := []any{q.From.UTC(), q.To.UTC()}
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
			where = append(where, col+" = ?")
			args = append(args, v)
		}
	}
	if len(q.Legs) > 0 {
		legs := make([]string, len(q.Legs))
		for i, l := range q.Legs {
			legs[i] = string(l)
		}
		where = append(where, "has(?, leg)")
		args = append(args, legs)
	}
	if q.Path != "" {
		where = append(where, "path = ?")
		args = append(args, q.Path)
	}
	if q.Rating != "" {
		where = append(where, "rating = ?")
		args = append(args, storedRating(q.Rating))
	}
	if q.Scope != nil {
		if len(q.Scope) == 0 {
			return nil, nil
		}
		where = append(where, "(has(?, owner_id) OR has(?, consumer_owner_id))")
		args = append(args, q.Scope, q.Scope)
	}

	sql := fmt.Sprintf("SELECT %s FROM %s WHERE %s", strings.Join(selects, ", "), table, strings.Join(where, " AND "))
	if len(groups) > 0 {
		sql += " GROUP BY " + strings.Join(groups, ", ")
	}
	if step > 0 {
		sql += " ORDER BY b"
	}

	// Lists are bound as ClickHouse arrays, so membership is has(array, column)
	// rather than IN.
	rows, err := c.conn.Query(ctx, sql, args...)
	if err != nil {
		if unprovisioned(err) {
			// shortcut: a missing or unreadable schema answers as no traffic, so a tower
			// deployed before `clickhouse-provision` and its grants does not fail every
			// query; remove once deployments are known to be provisioned.
			logs.Warnf("traffic: clickhouse is not provisioned for this tower, answering no traffic: %v", err)
			return nil, nil
		}
		return nil, err
	}
	defer rows.Close()

	var out []Row
	for rows.Next() {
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
		dest = append(dest, &row.BytesUp, &row.BytesDown, &row.StreamsOpened, &row.StreamsDenied)
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		if step > 0 {
			row.Bucket = time.Unix(bucket, 0).UTC()
		}
		for i, d := range q.GroupBy {
			row.setDim(d, dims[i])
		}
		if row.BytesUp == 0 && row.BytesDown == 0 && row.StreamsOpened == 0 && row.StreamsDenied == 0 && len(groups) == 0 {
			continue
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// Close disconnects.
func (c *ClickHouse) Close() error { return c.conn.Close() }

// unprovisioned reports whether err is ClickHouse saying the database or table is not
// there (81, 60) or that this user may not read it (497).
func unprovisioned(err error) bool {
	var ex *clickhouse.Exception
	return errors.As(err, &ex) && (ex.Code == 60 || ex.Code == 81 || ex.Code == 497)
}
