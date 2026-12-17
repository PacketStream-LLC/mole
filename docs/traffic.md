# Traffic

Servers count the bytes they relay and report them to the tower, which attributes
them to tunnels, consumers and owners. That is **relayed** traffic.

A peer-to-peer session never crosses a server, so no server can count it. The client
exporting the tunnel counts it instead and tells the tower: that is **p2p** traffic.
It is the client's own word, nothing checks it, and a client can be set not to report
it (see "Client setting"). Use it to see what is used, never to bill.

## What is recorded

Per session, per window. A p2p record has the tunnel, the consumer and what was
carried; it has no server, addresses or denials.

| Field | Meaning |
|---|---|
| `tunnel_id`, `owner_id`, `exporter_client_id` | the tunnel and who exports it |
| `consumer_id`, `consumer_owner_id` | who consumed it, from the tower's own record |
| `src_ip`, `src_port` | where the consumer connected from |
| `dst_ip`, `dst_port` | the server address the consumer reached |
| `protocol` | what the session was carried over: `tcp`, or `udp` for WebRTC. Not the tunnel's own protocol |
| `bytes_up`, `bytes_down`, `streams_opened`, `streams_closed` | what was carried |
| `streams_denied`, `deny_reason` | streams the server refused, and why |
| `rating` | `zero` for relayed traffic an admin exempted from billing (see "Zero-rating"), else `standard` |

The addresses are what the server the consumer dialed saw on the connection, never
the consumer's own claim. The one exception is a front proxy signed in with an admin
credential and dialing tunnels in-process, which names the user it accepted
(`molesdk.Client.DialFrom`). They are recorded on the consumer's segment
only (see below), so a meshed session never exposes the hop between servers. The same
addresses go on to the exporter, which sends them to the tunnel's target in a PROXY
protocol header when the tunnel asks for one (`proxy_protocol`: `v1` or `v2`).

### Segments

A session is measured where it meets a client. The hop between two servers of a meshed
session is not counted on its own.

| `leg` | Reported by |
|---|---|
| `both` | the one server carrying the session end to end |
| `consumer` | in a meshed session, the server the consumer dialed |
| `exporter` | in a meshed session, the server holding the exporter's session |

Every session has exactly one consumer-side record per window (`consumer` or `both`).
Queries count that side by default, so a session is counted once whether or not it
was meshed. `leg=all` shows what each server actually carried.

`bytes_up` is consumer → exporter; `bytes_down` is exporter → consumer.

## The tower's own database (default)

Nothing to configure. Per-minute rows go to the tower's own database (SQLite,
PostgreSQL or MySQL) in `traffic_minutes`, and rows older than the retention are
pruned hourly.

| Setting | Env | Default |
|---|---|---|
| `traffic.backend` | `MOLE_TOWER_TRAFFIC_BACKEND` | `gorm` |
| `traffic.retention` | `MOLE_TOWER_TRAFFIC_RETENTION` | `720h` |

A busy relay writes a row per active session per minute, so a deployment at scale
should move to Kafka.

## Kafka and ClickHouse

The tower produces to Kafka, ClickHouse consumes the topic through its Kafka table
engine, and the schema is applied with `tower clickhouse-provision`.

### Topic

The tower's first write creates `mole-relay-traffic` (or `traffic.kafka.topic`). This
needs `auto.create.topics.enable` on the brokers.

- Messages are flat JSON, one event each, keyed by `session_id`.
- With ACLs, the tower needs Write and Create on the topic. ClickHouse needs Read on
  the topic and on its consumer group `clickhouse-<topic>-v1`.

### ClickHouse users

As an admin, create the owner of the schema (`mole`) and the read-only user the
tower queries as (`mole_tower`):

```sql
CREATE USER IF NOT EXISTS mole ON CLUSTER cluster_1S_2R
  IDENTIFIED WITH sha256_password BY '<mole-password>';
GRANT ON CLUSTER cluster_1S_2R
  CREATE DATABASE, CREATE TABLE, CREATE VIEW, DROP TABLE, DROP VIEW, ALTER, SELECT, INSERT
  ON mole.* TO mole;
GRANT ON CLUSTER cluster_1S_2R READ, WRITE ON KAFKA TO mole;  -- older: KAFKA ON *.*

CREATE USER IF NOT EXISTS mole_tower ON CLUSTER cluster_1S_2R
  IDENTIFIED WITH sha256_password BY '<tower-password>';
GRANT ON CLUSTER cluster_1S_2R SELECT ON mole.* TO mole_tower;
```

- Keep `mole`. The materialized views insert as the user that created them, so
  dropping it, or taking away its SELECT/INSERT on `mole.*`, stops ingestion.
- `mole_tower` gets SELECT on the whole database because a query through a
  Distributed table also reads the `_local` tables behind it.
- The user running these needs GRANT OPTION on what it grants. Run them as an admin.

### Provision

```bash
mole-server tower clickhouse-provision --dry-run   # print the DDL
mole-server tower clickhouse-provision             # apply it
```

It reads `traffic.kafka` and `traffic.clickhouse` (see "Configure the tower" below), applies over HTTP to
the first of `traffic.clickhouse.hosts` as `traffic.clickhouse.user`, and prints each
statement as it goes. Run it with the `mole` user's credentials. Every statement is
`IF NOT EXISTS`, so it is safe to rerun. It does not alter tables that already exist: a
schema made before p2p traffic was counted, or before zero-rating, has to be migrated by
hand, before the tower is upgraded, with the statements in [ai/traffic.md](ai/traffic.md).

| Flag | Meaning |
|---|---|
| `--dry-run` | print the DDL instead of applying it |
| `--cluster` | cluster name (overrides config; default `cluster_1S_2R`) |
| `--database` | database name (overrides config; default `mole`) |
| `--local-suffix` | suffix for local tables (default `_local`) |
| `--drop` | DROP before each CREATE (recreate) |
| `--teardown` | drop the queue table and views (stops ingestion, keeps data) |
| `--purge` | with `--teardown`, also drop the storage and Distributed tables (DESTROYS DATA) |
| `--clickhouse-host` | HTTP host to apply to (default: the first configured host) |

What it creates, all `ON CLUSTER`:

| Object | Role |
|---|---|
| `relay_traffic_queue_local` | Kafka engine table reading the topic |
| `relay_traffic_mv_local` | moves events into `relay_traffic_local` |
| `relay_traffic_local` | ReplicatedMergeTree, every event; 30-day TTL |
| `relay_traffic_1m_mv_local` | sums events per minute |
| `relay_traffic_1m_local` | ReplicatedSummingMergeTree without the session; 400-day TTL |
| `relay_traffic`, `relay_traffic_1m` | Distributed tables the tower queries |

ClickHouse connects to the brokers itself, so `traffic.kafka.brokers` must be
reachable from ClickHouse. Each node consumes its share of the topic into its own
`_local` tables, and the views fire on those local inserts only, so nothing is
counted twice.

### Configure the tower

```json
{
  "traffic": {
    "backend": "kafka",
    "kafka": {
      "brokers": ["kafka1:9092", "kafka2:9092", "kafka3:9092"],
      "topic": "mole-relay-traffic"
    },
    "clickhouse": {
      "hosts": ["ch1:8123", "ch2:8123"],
      "database": "mole",
      "cluster": "cluster_1S_2R",
      "user": "mole_tower",
      "password": "<tower-password>"
    }
  }
}
```

| Setting | Env |
|---|---|
| `traffic.backend` | `MOLE_TOWER_TRAFFIC_BACKEND` (also `--traffic-backend`) |
| `traffic.kafka.brokers` | `MOLE_TOWER_TRAFFIC_KAFKA_BROKERS` (comma-separated) |
| `traffic.kafka.topic` | `MOLE_TOWER_TRAFFIC_KAFKA_TOPIC` |
| `traffic.kafka.tls`, `sasl_mechanism`, `username`, `password` | `MOLE_TOWER_TRAFFIC_KAFKA_TLS`, `_SASL_MECHANISM`, `_USERNAME`, `_PASSWORD` |
| `traffic.clickhouse.hosts` | `MOLE_TOWER_TRAFFIC_CLICKHOUSE_HOSTS` (comma-separated, HTTP) |
| `traffic.clickhouse.database` | `MOLE_TOWER_TRAFFIC_CLICKHOUSE_DATABASE` |
| `traffic.clickhouse.cluster` | `MOLE_TOWER_TRAFFIC_CLICKHOUSE_CLUSTER` |
| `traffic.clickhouse.user` / `password` | `MOLE_TOWER_TRAFFIC_CLICKHOUSE_USER` / `_PASSWORD` |

- Without `clickhouse.hosts`, traffic is still streamed but `/v1/traffic` answers 501.
- If the schema is missing or the tower's user may not read it, `/v1/traffic` answers
  with no traffic and the tower logs `clickhouse is not provisioned` on each query.
- The tower starts even if ClickHouse is down. It only connects when a query arrives.

### Verify

```bash
kafka-console-consumer.sh --topic mole-relay-traffic --bootstrap-server kafka:9092
```

```sql
SELECT count(), sum(bytes_up) FROM mole.relay_traffic;
```

```bash
mole traffic --by tunnel
```

If nothing lands in ClickHouse, check its server log and `system.kafka_consumers`.
Up to 100 unparseable messages are skipped (`kafka_skip_broken_messages`).

## Client setting

A client reports what it served peer to peer every 15 seconds. To turn that off:

| Setting | Env | Flag |
|---|---|---|
| `disable_traffic_report` | `MOLE_CLIENT_DISABLE_TRAFFIC_REPORT` | `mole daemon --disable-traffic-report` |

Its peer-to-peer sessions then show no traffic on the tower. Relayed traffic is
counted by servers and is not affected. A tower older than this feature takes no such
report, and the client stops offering it.

## Server setting

| Setting | Env | Default |
|---|---|---|
| `traffic_report` | `MOLE_SERVER_TRAFFIC_REPORT` | `15s` |

Counting is always on. To stop keeping traffic, set the tower's backend to `off`.

### Behind a load balancer

`src_ip` is only the client if the server can see it. In front of the data listeners:

| In front | Server setting |
|---|---|
| L4 balancer sending PROXY protocol (v1/v2) | `tcp_proxy_protocol`, `ws_proxy_protocol` (`MOLE_SERVER_*_PROXY_PROTOCOL`): the header is then required on that listener |
| L7 gateway adding `X-Forwarded-For` (websocket) | `trusted_proxies` (`MOLE_SERVER_TRUSTED_PROXIES`): IPs/CIDRs whose header is believed, read from the right |
| Cloudflare in front of the gateway | also `proxy_header: CF-Connecting-IP` (`MOLE_SERVER_PROXY_HEADER`), with Cloudflare's ranges in `trusted_proxies` |

Servers sharing one public URL forward to each other's `peer_url` and keep the client
either way: they append it to `X-Forwarded-For`, and write a PROXY header when
`ws_proxy_protocol` is on. So `trusted_proxies` should include the servers' own
network as well as the gateway's.

The tower takes the same settings (`proxy_protocol`, `trusted_proxies`,
`proxy_header`), for its request log.

## Relay quota

A tower can cap the relayed traffic each owner uses per calendar month (UTC). Once an
owner has used it up it has no relayed path until the next month: new relayed sessions
to its tunnels are refused with a message that says so, and the ones open are cut.
Peer-to-peer sessions are not affected, so a `direct` tunnel works wherever peer to
peer does, and a `relayed` one not at all.

| Setting | Env | Default |
|---|---|---|
| `traffic.relay_quota_gib` | `MOLE_TOWER_TRAFFIC_RELAY_QUOTA_GIB` | `0` (no quota) |

- It counts what `mole traffic --type relayed` shows for the owner: the leg the
  consumer reached, up and down. Zero-rated traffic is not counted.
- It is read back from the traffic backend, so it needs one the tower can query: the
  tower's own database, or Kafka with ClickHouse hosts. The tower refuses to start
  otherwise. With the tower's own database, keep `traffic.retention` at `744h` (31
  days) or more, or the start of a long month is pruned before the month ends.
- The cut follows the traffic reports, so an owner overruns the quota by what it
  relays in about one report interval (15 seconds by default). In a cluster a tower
  learns what another tower counted within 30 seconds.
- Cutting needs servers that know how: an older server keeps its open sessions, and
  only new ones are refused.
- When the backend cannot be read, relayed sessions are allowed and the tower logs a
  warning.
- Towers up to v0.3.1 ignore the environment variable without a word: set it in the
  config file there. Upgrading one that has it set turns the quota on.

## Zero-rating

Relayed traffic counts against the owner of the tunnel, whoever consumes it. When a
service of your own connects to your users' tunnels, they would pay for its traffic. An
admin can exempt it:

| Kind | Covers the relayed sessions |
|---|---|
| `client` | this client consumes or exports |
| `server` | this server carries (either end of a meshed session) or consumes |
| `user` | any agent signed in with this account consumes or exports |

```bash
mole-server zero-rating add user <user-id> --note "our front proxies"
mole-server zero-rating list
mole-server zero-rating remove user <user-id>
```

These take `--tower` and `--token`, or the server role's config, and need an admin
credential. The web console has the same under "Zero-rating", and a button on each client
and server. The API is `GET`, `PUT` and `DELETE /v1/zero-ratings`.

- A zero-rated session does not use up the owner's relay quota, is not refused when the
  quota is used up, and is left open when the owner's other sessions are cut.
- It is still recorded, as `rating` `zero`: `mole traffic --type relayed --by rating`.
- A change applies to new sessions. One already open keeps its rating until it closes,
  and a consumer can open more streams on a path it already has for a minute or so.
- A `client` or `server` rule goes away with the client or server. For agents that
  register afresh on every start, exempt the `user` they sign in as, and give them an
  account nothing else uses.
- **Do not exempt a server that takes clients from outside** (`allow_ingress`, the
  default). Clients choose the server they attach to, so any of them could avoid billing
  by choosing that one.
- Upgrade every tower before adding a rule: an older one refuses and bills as before.
  Upgrade the servers too: an older one cuts zero-rated sessions along with the others,
  and their consumers have to connect again.

## When the backend falls behind

- **Tower buffer**: the tower buffers up to 200,000 events for its backend. A batch
  the backend refuses is retried before anything newer.
- **Buffer full**: the tower refuses reports and the servers keep them.
- **Server backlog**: a server keeps up to 240 unacknowledged reports, about an hour
  at the default interval. Past that it drops the oldest and logs a warning.
- **Tower shutdown**: the tower makes one last attempt to write its buffer.

## Querying

`GET /v1/traffic`

| Param | Meaning |
|---|---|
| `from`, `to` | RFC 3339; default the last 24h |
| `step` | bucket width in whole minutes (`1m`, `1h`, `24h`); empty totals the range |
| `group_by` | comma-separated: `tunnel`, `consumer`, `server`, `owner`, `session`, `leg`, `type`, `rating`, `src_ip`, `dst_ip`, `protocol`, `deny_reason` |
| `type` | `combined` (default), `relayed` or `p2p`. Ask for `relayed` for anything you bill |
| `rating` | `standard` or `zero`; empty counts both. Ask for `standard` for anything you bill |
| `tunnel_id`, `consumer_id`, `server_id`, `session_id`, `owner_id`, `src_ip`, `dst_ip` | filters |
| `leg` | `consumer` (default), `exporter` or `all` |

Grouping or filtering by session or address reads the per-session table
(`relay_traffic`, 30 days on ClickHouse); everything else reads the per-minute one.

A caller sees traffic of tunnels its owner exports, and of sessions its owner
consumed. An admin sees everything.

CLI:

```bash
mole traffic --by tunnel
mole traffic --tunnel web --since 168h --step 24h
mole traffic --by session --since 1h
mole traffic --by server --leg all
mole traffic --by type,tunnel
mole traffic --type relayed --by rating --since 720h
mole traffic --by src_ip,tunnel --since 1h
mole traffic --by deny_reason,src_ip
```
