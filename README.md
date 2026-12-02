# mole

Self-hosted tunneling. A client exports a local service as a tunnel, and an authorized
consumer elsewhere reaches it as if it were local — through a relay server you run, or
peer to peer over WebRTC.

- **Tower** — the control plane: accounts, the tunnel/client/server registry, session
  brokering and signalling. REST + an RPC websocket every agent holds open.
- **Server** — the data plane: carries `relayed` tunnels, exports them as Unix sockets,
  and meshes with other servers.
- **Client** — the edge agent: exports local ports as tunnels and consumes tunnels it
  may reach.
- **Web UI** — the management console, served by the tower.

See [PRODUCT.md](PRODUCT.md) for the model, [AUTHENTICATION.md](AUTHENTICATION.md) for
how callers authenticate, [TRAFFIC.md](TRAFFIC.md) for relay traffic accounting and
[CLUSTER.md](CLUSTER.md) for running several towers.

## Run it

The quickest way is the compose file, which starts a tower and a server from the
published image:

```sh
export MOLE_SEED_TOKEN=$(openssl rand -hex 32)
docker compose -f docker-compose.public.yaml up -d
```

Read the header of [docker-compose.public.yaml](docker-compose.public.yaml) for the
settings it takes. [deploy/dev](deploy/dev/README.md) runs a local environment with
both bundled auth providers side by side.

## Install

- **Client:** download `mole-<os>-<arch>` from the
  [releases](https://github.com/PacketStream-LLC/mole/releases) and check it against
  `SHA256SUMS`, or `go install github.com/PacketStream-LLC/mole/cmd/mole@latest`.
- **Tower and server:** `ghcr.io/packetstream-llc/mole-server`, tagged with the release
  version (`0.1.0`, `0.1`), `latest`, `main` and the commit sha.

## Releasing

Push a `v*` tag. `release.yml` attaches the client binaries to a GitHub Release, and
`publish.yml` pushes the matching image:

```sh
git tag -a v0.1.0 -m v0.1.0 && git push origin v0.1.0
```

## Build

```sh
go build ./cmd/mole ./cmd/mole-server          # client, and tower + server
scripts/build-ui && go build -tags embedui ./cmd/mole-server   # with the web UI
scripts/test                                    # every check CI runs
```

SQLite needs CGO. The tower also runs on PostgreSQL and MySQL/MariaDB.

## Extending mole

Authentication is pluggable. The core ships `local` (the tower's own accounts and
tokens) and `oauth2` (any OIDC issuer). A vendor adds its own by building a
*distribution*: a separate Go module that imports this one, registers what it adds from
`init` functions, and runs the core CLI from its own `main`:

```go
package main

import (
	"github.com/PacketStream-LLC/mole/pkg/cli"

	_ "example.com/mole-acme/provider" // calls auth.Register("acme", ...)
)

func main() { cli.ExecuteServer() }
```

The extension points are `auth.Register` (an auth provider and its ownership store),
`cli.SetDefaultTowerURL` / `cli.SetLoginCallbackPage` / `cli.AddLoginInput` (the
client's defaults) and `webui.Override` (the admin UI the tower serves).
