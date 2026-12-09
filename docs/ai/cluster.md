# Tower cluster state

What towers keep in valkey (see [docs/cluster.md](../cluster.md)). **It may be out of
date: the code is the truth** (`pkg/tower/cluster.go`). `{p}` is the key prefix.

| Key / channel | |
|---|---|
| `{p}:nodes` | Hash of tower → heartbeat expiry. A tower that stops renewing for 10s is dead, and its agents with it. |
| `{p}:presence` | Hash of `role:id` → the agent as the tower holding its socket describes it. |
| `{p}:events` | Channel: presence changes, so every tower's view stays current between resyncs (every 5s). |
| `{p}:node:<tower>` | Channel per tower: envelopes to deliver to an agent it holds, offers to forward and their acknowledgements, disconnects, maintenance. |
| `{p}:ticket:<secret>` | One-time RPC ticket, taken with `GETDEL`; a ticket issued by one tower is redeemed on another. |
| `{p}:session:<id>` | Session recorded at broker time, relayed or peer-to-peer (no entry server), read by the tower its traffic is reported to. |
| `{p}:seq:<agent>` | Newest traffic report taken from a server or client, so a resend to another tower is not counted twice. |
| `{p}:lease:rebalance` | One tower at a time runs the rebalancer. |

An agent still has exactly one RPC socket. A tower reaches an agent another tower holds
by publishing on that tower's channel, which writes to the socket. An offer that must
be acknowledged before the requester is answered (broker, attach, forward) waits for the
holding tower to report the agent's acknowledgement.
