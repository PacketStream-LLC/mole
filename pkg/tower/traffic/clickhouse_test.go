package traffic

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/ClickHouse/clickhouse-go/v2"
)

func testGenerator() *ClickHouseDDLGenerator {
	g := NewClickHouseDDLGenerator()
	g.Brokers = "kafka:9092"
	return g
}

// The schema puts everything ON CLUSTER, replicated _local
// storage, Distributed tables under the names the tower queries.
func TestClickHouseProvisionDDL(t *testing.T) {
	ddl := testGenerator().GenerateProvisionAll()
	for _, want := range []string{
		"CREATE DATABASE IF NOT EXISTS mole ON CLUSTER cluster_1S_2R;",
		"CREATE TABLE IF NOT EXISTS mole.relay_traffic_local ON CLUSTER cluster_1S_2R",
		"ENGINE = ReplicatedMergeTree()",
		"ENGINE = ReplicatedSummingMergeTree(",
		"ENGINE = Distributed('cluster_1S_2R', 'mole', 'relay_traffic_local', rand());",
		"ENGINE = Distributed('cluster_1S_2R', 'mole', 'relay_traffic_1m_local', rand());",
		"CREATE TABLE IF NOT EXISTS mole.relay_traffic_queue_local ON CLUSTER cluster_1S_2R",
		"kafka_group_name = 'clickhouse-mole-relay-traffic-v1'",
		"CREATE MATERIALIZED VIEW IF NOT EXISTS mole.relay_traffic_mv_local ON CLUSTER cluster_1S_2R\n    TO mole.relay_traffic_local",
		"FROM mole.relay_traffic_queue_local;",
		"CREATE MATERIALIZED VIEW IF NOT EXISTS mole.relay_traffic_1m_mv_local ON CLUSTER cluster_1S_2R\n    TO mole.relay_traffic_1m_local",
	} {
		if !strings.Contains(ddl, want) {
			t.Errorf("provisioning DDL lacks %q", want)
		}
	}
	// Both storage tables and their Distributed tables say which path a row took, old
	// rows and events from a tower that sends no path read as relayed, and the per-minute
	// view keeps the paths apart.
	if got := strings.Count(ddl, "path LowCardinality(String) DEFAULT 'relayed'"); got != 4 {
		t.Errorf("%d tables have the path column, want 4", got)
	}
	if got := strings.Count(ddl, "rating LowCardinality(String)"); got != 4 {
		t.Errorf("%d tables have the rating column, want 4", got)
	}
	for _, want := range []string{
		"window_end_ms Int64,\n    path String,\n    rating String\n",
		"if(path = '', 'relayed', path) AS path",
		"GROUP BY bucket, owner_id, tunnel_id, consumer_id, consumer_owner_id, server_id, leg, path, rating;",
		"ORDER BY (owner_id, tunnel_id, consumer_id, consumer_owner_id, server_id, leg, bucket, rating)",
		"AS path,\n        rating\n    FROM mole.relay_traffic_queue_local;",
	} {
		if !strings.Contains(ddl, want) {
			t.Errorf("provisioning DDL lacks %q", want)
		}
	}
	// Consuming starts when the view on the queue is attached, so it comes last.
	if strings.Index(ddl, "relay_traffic_1m_mv_local") > strings.Index(ddl, "relay_traffic_mv_local") {
		t.Error("the view on the queue is created before the per-minute view")
	}
	if strings.Contains(ddl, "DROP") {
		t.Error("DROP emitted without --drop")
	}

	stmts := SplitStatements(ddl)
	if len(stmts) != 8 {
		t.Fatalf("got %d statements, want 8", len(stmts))
	}
	for _, stmt := range stmts {
		if !strings.Contains(stmt, " ON CLUSTER cluster_1S_2R") {
			t.Errorf("a statement does not run on the cluster:\n%s", stmt)
		}
		if strings.HasPrefix(stmt, "--") {
			t.Errorf("a comment survived splitting:\n%s", stmt)
		}
		// A Distributed table stores nothing, so it carries no codec.
		if strings.Contains(stmt, "Distributed(") && strings.Contains(stmt, "CODEC") {
			t.Errorf("a Distributed table carries a codec:\n%s", stmt)
		}
	}

	g := testGenerator()
	g.DropTables = true
	if got := len(SplitStatements(g.GenerateProvisionAll())); got != 15 {
		t.Errorf("--drop gave %d statements, want a DROP before each of the 7 CREATEs after the database", got)
	}
}

// Teardown stops ingestion and keeps the data; --purge drops the data too.
func TestClickHouseTeardownDDL(t *testing.T) {
	g := testGenerator()
	keep := SplitStatements(g.GenerateTeardown(false))
	if len(keep) != 3 {
		t.Fatalf("teardown dropped %d objects, want the queue and two views", len(keep))
	}
	for _, stmt := range keep {
		if strings.Contains(stmt, "relay_traffic_local") || strings.Contains(stmt, "relay_traffic_1m_local ") ||
			strings.HasSuffix(stmt, "mole.relay_traffic ON CLUSTER cluster_1S_2R SYNC") {
			t.Errorf("teardown without --purge drops data: %s", stmt)
		}
	}
	if purge := SplitStatements(g.GenerateTeardown(true)); len(purge) != 7 {
		t.Fatalf("purge dropped %d objects, want 7", len(purge))
	}
}

func TestUnprovisionedIsOnlyAMissingOrUnreadableSchema(t *testing.T) {
	for code, want := range map[int32]bool{60: true, 81: true, 497: true, 62: false, 516: false} {
		err := fmt.Errorf("query: %w", &clickhouse.Exception{Code: code})
		if got := unprovisioned(err); got != want {
			t.Errorf("code %d: got %t, want %t", code, got, want)
		}
	}
	if unprovisioned(errors.New("connection refused")) {
		t.Error("a connection failure is not an unprovisioned schema")
	}
}
