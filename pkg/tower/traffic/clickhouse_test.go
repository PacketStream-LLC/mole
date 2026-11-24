package traffic

import (
	"strings"
	"testing"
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
