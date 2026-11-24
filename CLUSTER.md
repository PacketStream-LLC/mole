# Running several towers

A tower holds each agent's RPC websocket, and what it knows about a connected agent
(its endpoints, which server an exporter is attached to, whether a server is draining)
lives in that tower's process. Two towers sharing only a database therefore disagree:
a server connected to one is offline to the other, and a session whose agents landed on
different towers cannot be brokered.

Towers that share a **valkey** (or Redis) form one deployment. Without one, run a
single tower.

## Configuration

| Setting | Env | |
|---|---|---|
| `valkey.init_address` | `MOLE_TOWER_VALKEY_INIT_ADDRESS` | Comma-separated nodes; a cluster is discovered from them. Empty = single tower. |
| `valkey.username` | `MOLE_TOWER_VALKEY_USERNAME` | |
| `valkey.password` | `MOLE_TOWER_VALKEY_PASSWORD` | |
| `valkey.key_prefix` | `MOLE_TOWER_VALKEY_KEY_PREFIX` | Default `mole`. Give each deployment sharing a valkey its own, e.g. `mole-dev` and `mole-prod`. |

All towers of a deployment also share the tower database.

## What goes through valkey

Every key is under the hash tag `{<prefix>}`, so on a valkey cluster they share a slot.

| Key / channel | |
|---|---|
| `{p}:nodes` | Hash of tower → heartbeat expiry. A tower that stops renewing for 10s is dead, and its agents with it. |
| `{p}:presence` | Hash of `role:id` → the agent as the tower holding its socket describes it. |
| `{p}:events` | Channel: presence changes, so every tower's view stays current between resyncs (every 5s). |
| `{p}:node:<tower>` | Channel per tower: envelopes to deliver to an agent it holds, offers to forward and their acknowledgements, disconnects, maintenance. |
| `{p}:ticket:<secret>` | One-time RPC ticket, taken with `GETDEL`; a ticket issued by one tower is redeemed on another. |
| `{p}:session:<id>` | Relayed session recorded at broker time, read by the tower the server reports traffic to. |
| `{p}:seq:<server>` | Newest traffic report taken from a server, so a resend to another tower is not counted twice. |
| `{p}:lease:rebalance` | One tower at a time runs the rebalancer. |

An agent still has exactly one RPC socket. A tower reaches an agent another tower holds
by publishing on that tower's channel, which writes to the socket. An offer that must
be acknowledged before the requester is answered (broker, attach, forward) waits for the
holding tower to report the agent's acknowledgement.

## Limits

- Pub/sub delivers at most once. A lost presence event is repaired by the next resync;
  a lost offer fails that broker after the offer timeout and the agent retries.
