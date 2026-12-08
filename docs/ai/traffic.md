# Relay traffic accounting

How the numbers in [docs/traffic.md](../traffic.md) are produced. **It may be out of date:
the code is the truth** (`internal/server/traffic.go`, `pkg/tower/relaytraffic.go`,
`pkg/tower/traffic`).

- **Server:** counts each direction as it is written and reports per-session deltas on
  an interval. A report the tower has not acknowledged is kept and resent in order. A
  draining server sends one last report before it exits.
- **Tower:** attributes a report from its own record of the session, not from what the
  server says, and drops one from a server it did not route the session through. A
  resent report is counted once. A session the tower no longer knows, such as after a
  restart, is still counted for its tunnel, with no consumer.
- **Backends:** the tower's own database, or Kafka and ClickHouse. The API is the same
  for both.
