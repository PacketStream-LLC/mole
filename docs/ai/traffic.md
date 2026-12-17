# Traffic accounting

How the numbers in [docs/traffic.md](../traffic.md) are produced. **It may be out of date:
the code is the truth** (`internal/server/traffic.go`, `internal/client/traffic.go`,
`internal/agent/trafficreport.go`, `pkg/tower/relaytraffic.go`, `pkg/tower/traffic`).

There are two paths, and every stored row says which one it took (`path`; the API calls
it `type`):

- **relayed**: counted by the servers that carried it. **The only billed traffic**, and of
  it only what is not zero-rated (`rating`, below).
- **p2p**: a peer-to-peer (WebRTC) session crosses no server, so the number is what the
  exporting client says it served. Nothing checks it. Never bill from it, and never sum
  it into anything that is billed: ask for `type=relayed`.

The query default is `combined` and every rating, so a caller that means billing must say
`type=relayed&rating=standard`.

## Relayed

- **Server:** counts each direction as it is written and reports per-session deltas on
  an interval. A report the tower has not acknowledged is kept and resent in order. A
  draining server sends one last report before it exits.
- **Tower:** attributes a report from its own record of the session, not from what the
  server says, and drops one from a server it did not route the session through. A
  resent report is counted once. A session the tower no longer knows, such as after a
  restart, is still counted for its tunnel, with no consumer.

- **UDP tunnels:** a server counts the stream it relays, so the 2-byte length in front of
  each datagram (`internal/transport/datagram.go`) is counted too. Peer-to-peer counts
  only the datagrams, and one dropped for a full send queue counts as sent.

## Peer-to-peer

- **Client:** the exporting end counts each peer-to-peer stream per session, keyed by
  the session of the ticket the tower pushed, not by the consumer's hello. It reports
  deltas every 15 seconds with the same reporter a server uses (`agent.TrafficReporter`:
  seq, ack, pending buffer) and the same message, `traffic_report`, over the RPC socket
  it already holds. It sends one last report as it stops. `disable_traffic_report`
  turns the per-session meter off entirely; `mole daemon --stats-json` still shows the
  local totals, which come from separate counters the same writer feeds.
- **Tower:** the path comes from the sender's role, never from the report: a client can
  only ever write p2p rows, a server only relayed ones. A client's record is kept only
  for a tunnel that client exports. The tower records every peer-to-peer session it
  brokers in the same ledger as relayed ones, with no entry server, and takes the
  consumer from there; a session it knows as relayed, or for another tunnel or
  exporter, is dropped. A session it no longer knows is counted for the tunnel with no
  consumer, as for relayed. The byte counts are not checked. A record is refused only
  when storing it could fail (more than 1 TiB in one direction in one report, or a
  session id no database column would take), because a write that fails is retried
  forever and the servers' billed events wait behind it.
- **Stored as:** `path = p2p`, `leg = both` (so every `leg` filter counts it once), an
  empty `server_id`, no addresses. The empty `server_id` is what keeps a p2p row's key
  apart from every relayed row's, in `traffic_minutes` and in ClickHouse's per-minute
  sorting key; `path` is in neither key. The tunnel is in both keys: the session id of
  a session the tower has forgotten is only the reporter's word, and a client can
  report only its own tunnels, so it cannot add to, or take over, another owner's row.

## Relay budgets

`pkg/tower/relaybudget.go`. A `RelayBudget` is asked (`Allow`) before a relayed session
is brokered, with the owner of the exporting client, and is told (`Charge`) the billed
bytes per owner after each batch is stored: relayed rows only, not the exporter leg of a
meshed session, so each byte is charged once. The tower's own monthly quota
(`traffic.relay_quota_gib`) is one; a vendor adds its own with `tower.WithRelayBudget`,
such as a credit balance. `Charge` runs on the traffic writer's goroutine and is called
once per batch with no retry, so an implementation that can fail keeps the usage and
retries it itself. A batch the sink refuses is not charged until it is written.

Running out cuts the relayed path. After each `Charge` the tower asks `Allow` again for
the owners charged; for one refused it calls `CutRelay`, which pushes `relay_cut` with
the owner's client ids to every server, through the hub, so other towers' servers get
it too. A server drops those exporters' tickets and forward tokens and closes their
bridged streams (`dataPlane.cutRelay`); exporters stay attached. The consumer's cached
ticket then fails, it asks the tower again, and gets peer to peer or the budget's
refusal. Nothing is acknowledged or remembered: a server that missed the push keeps
relaying, its next report is charged, and the cut is sent again. `CutRelay` is exported
for a vendor whose balance changes outside traffic. `Allow` is therefore called per
owner per batch and must be cheap.

## Zero-rating

`pkg/tower/zerorating.go`. A rule (`zero_ratings`: kind, subject id) exempts the relayed
sessions of a client, server or user from the owner's budgets. Budgets stay keyed by the
tunnel's owner; a rule only decides whether a session reaches them.

- **Decided once, at brokering.** `brokerRelayed` asks `zeroRated` after it has picked the
  servers, because a rule can name one, and skips `allowRelay` when it applies. It is one
  query per relayed session brokered; nothing caches the rules, so every tower of a cluster
  sees a change at once. If the query fails the session is rated as usual.
- **Carried with the session.** The answer goes into the ledger (`relayedSession`, also in
  valkey) and to the servers in the broker and forward offers (`zero_rated`). A server
  keeps it on the ticket, the forward token and each live stream, so `cutRelay` skips
  them, and repeats it in its traffic records.
- **Stored as** `rating`: `zero`, or empty, which queries call `standard`. The tower
  takes `zero` from the ledger or the record. The record matters once the tower has
  forgotten the session, or an older tower of the cluster has rewritten its ledger entry.
  Servers are admin-registered and already trusted for the byte counts. A consumer is not:
  a server counts a stream under the session of its ticket, never the one its hello names,
  or a consumer could have its bytes counted as a zero-rated session's.
- **Charged:** `relayUsage` leaves zero-rated events out, so `RelayBudget.Charge` never
  sees them, and the quota reads `rating=standard`.

## Compatibility

- **Zero-rating, older server:** it ignores the flag: it cuts those sessions with the
  rest, and repeats nothing, so the ledger alone rates them.
- **Zero-rating, older tower:** it knows no rules, so what it brokers is billed, and it
  stores every report it takes as standard. Upgrade all towers before adding a rule.

- **New client, older tower:** an older tower answers a client's `traffic_report` with
  the error `only a server may report traffic` (`protocol.TrafficReportServerOnly`). The
  client drops that report and sends no other until it reconnects to the tower, which
  is when the tower may have been upgraded. Tunnels are unaffected.
- **Older client, new tower:** reports nothing; its peer-to-peer sessions show no
  traffic.
- **New CLI, older tower:** the tower ignores `type` and its answer has no `type`.
  `mole traffic --type p2p` refuses to show that answer as peer-to-peer.
- **Older tower after a newer one:** a tower from before `path` sums p2p rows as if
  they were relayed. Do not roll a tower back onto a database or ClickHouse schema that
  already holds p2p rows and then bill from it.

## Backends

The tower's own database, or Kafka and ClickHouse. The API is the same for both.

- **gorm:** `traffic_minutes.path` is added by AutoMigrate with the default `relayed`,
  so existing rows are relayed, and `rating` with an empty one, so they are standard. The unique key gained `tunnel_id` under a new index name
  (`idx_traffic_minute_row`); the tower drops the old `idx_traffic_minute_key` as it
  opens the database. Towers sharing one SQLite or PostgreSQL database must be upgraded
  together: an older tower's upsert names the old key and fails once it is gone.
  Counters stop at the largest signed 64-bit value instead of overflowing.
- **Kafka:** each event carries `path` and `rating`. An event from an older tower has none, and the
  ClickHouse view reads that as `relayed`. One without `rating` is standard.

### Migrating an existing ClickHouse schema

Do this **before** upgrading any tower. An un-migrated Kafka table skips the `path` it
does not know, so a new tower's p2p events would land as rows nothing can tell from
relayed ones, and zero-rated traffic as billed.

`rating` ends the per-minute sorting key: without it the summing engine would merge the two
ratings of one tunnel and consumer into one row. ClickHouse takes a new column into the key
of an existing table only in the ALTER that adds it, and only without a default.

The Kafka engine table cannot be altered, so it and the two views are dropped and made
again. The consumer group keeps its offsets, so events produced meanwhile are consumed
afterwards and nothing is lost. Names below are the defaults (`mole`, `cluster_1S_2R`,
`_local`, topic `mole-relay-traffic`); `tower clickhouse-provision --dry-run` prints
the same CREATE statements for a deployment's own names and brokers.

```sql
-- 1. Stop ingestion. Same as: mole-server tower clickhouse-provision --teardown
DROP VIEW IF EXISTS mole.relay_traffic_mv_local ON CLUSTER cluster_1S_2R SYNC;
DROP VIEW IF EXISTS mole.relay_traffic_1m_mv_local ON CLUSTER cluster_1S_2R SYNC;
DROP TABLE IF EXISTS mole.relay_traffic_queue_local ON CLUSTER cluster_1S_2R SYNC;

-- 2. Add the columns. The default makes every existing row relayed without rewriting it,
--    and an empty rating is standard. The statements for path do nothing on a schema that
--    already has it.
ALTER TABLE mole.relay_traffic_local ON CLUSTER cluster_1S_2R
    ADD COLUMN IF NOT EXISTS path LowCardinality(String) DEFAULT 'relayed';
ALTER TABLE mole.relay_traffic_1m_local ON CLUSTER cluster_1S_2R
    ADD COLUMN IF NOT EXISTS path LowCardinality(String) DEFAULT 'relayed';
ALTER TABLE mole.relay_traffic ON CLUSTER cluster_1S_2R
    ADD COLUMN IF NOT EXISTS path LowCardinality(String) DEFAULT 'relayed';
ALTER TABLE mole.relay_traffic_1m ON CLUSTER cluster_1S_2R
    ADD COLUMN IF NOT EXISTS path LowCardinality(String) DEFAULT 'relayed';
ALTER TABLE mole.relay_traffic_local ON CLUSTER cluster_1S_2R
    ADD COLUMN IF NOT EXISTS rating LowCardinality(String);
ALTER TABLE mole.relay_traffic_1m_local ON CLUSTER cluster_1S_2R
    ADD COLUMN rating LowCardinality(String),
    MODIFY ORDER BY (owner_id, tunnel_id, consumer_id, consumer_owner_id, server_id, leg, bucket, rating);
ALTER TABLE mole.relay_traffic ON CLUSTER cluster_1S_2R
    ADD COLUMN IF NOT EXISTS rating LowCardinality(String);
ALTER TABLE mole.relay_traffic_1m ON CLUSTER cluster_1S_2R
    ADD COLUMN IF NOT EXISTS rating LowCardinality(String);

-- 3. Make the Kafka table and the views again, with path and rating.
--    Same as: mole-server tower clickhouse-provision (the storage tables already exist)
CREATE TABLE IF NOT EXISTS mole.relay_traffic_queue_local ON CLUSTER cluster_1S_2R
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
        kafka_broker_list = '<brokers>',
        kafka_topic_list = 'mole-relay-traffic',
        kafka_group_name = 'clickhouse-mole-relay-traffic-v1',
        kafka_format = 'JSONEachRow',
        kafka_skip_broken_messages = 100;

CREATE MATERIALIZED VIEW IF NOT EXISTS mole.relay_traffic_1m_mv_local ON CLUSTER cluster_1S_2R
    TO mole.relay_traffic_1m_local
    AS SELECT
        toStartOfMinute(window_end) AS bucket,
        owner_id, tunnel_id, consumer_id, consumer_owner_id, server_id, leg, path, rating,
        sum(bytes_up) AS bytes_up,
        sum(bytes_down) AS bytes_down,
        sum(toUInt64(streams_opened)) AS streams_opened,
        sum(toUInt64(streams_closed)) AS streams_closed,
        sum(toUInt64(streams_denied)) AS streams_denied
    FROM mole.relay_traffic_local
    GROUP BY bucket, owner_id, tunnel_id, consumer_id, consumer_owner_id, server_id, leg, path, rating;

-- Last, because consuming starts here: a row stored before the per-minute view exists
-- never reaches relay_traffic_1m.
CREATE MATERIALIZED VIEW IF NOT EXISTS mole.relay_traffic_mv_local ON CLUSTER cluster_1S_2R
    TO mole.relay_traffic_local
    AS SELECT
        fromUnixTimestamp64Milli(window_start_ms, 'UTC') AS window_start,
        fromUnixTimestamp64Milli(window_end_ms, 'UTC') AS window_end,
        server_id, session_id, tunnel_id, leg,
        exporter_client_id, owner_id, consumer_id, consumer_role, consumer_owner_id,
        attributed, bytes_up, bytes_down, streams_opened, streams_closed,
        src_ip, src_port, dst_ip, dst_port, protocol, streams_denied, deny_reason,
        if(path = '', 'relayed', path) AS path,
        rating
    FROM mole.relay_traffic_queue_local;
```

These statements have been checked against the generator's output, not run against a
ClickHouse server. Anything that reads the ClickHouse tables or the topic directly,
instead of through `/v1/traffic`, must add `path = 'relayed' AND rating = ''` where it
means billing.
