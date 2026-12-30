# mole

Tunneling at your service. A client exports a local service as a tunnel, and an authorized
consumer elsewhere reaches it as if it were local, through a relay server you run or
peer to peer over WebRTC.

More: [architecture](docs/architecture.md), [authentication](docs/authentication.md),
[relay traffic](docs/traffic.md), [running several towers](docs/cluster.md).

## Quick start

The quickest way to try mole is PacketStream's hosted service: the tower and the relay
servers are run for you, so you only install the client. Create yours at
[portal.packet.stream](https://portal.packet.stream).

## Run your own

The compose file starts a tower and a server from the published image:

```sh
export MOLE_SEED_TOKEN=$(openssl rand -hex 32)
docker compose -f docker-compose.public.yaml up -d
```

The header of [docker-compose.public.yaml](docker-compose.public.yaml) lists the
settings it takes.

## Install

- **Client:** every tower serves an installer that downloads the client, checks it
  against the release's `SHA256SUMS`, signs it in to that tower and, on macOS and Linux,
  keeps it running in the background (`mole daemon install`):

  ```sh
  curl -fsSL https://tower.example.com/install.sh | sh     # macOS and Linux
  irm https://tower.example.com/install.ps1 | iex          # Windows
  ```

  Or download `mole-<os>-<arch>` from the
  [releases](https://github.com/PacketStream-LLC/mole/releases) yourself, or
  `go install github.com/PacketStream-LLC/mole/cmd/mole@latest`.
  On Windows, `mole-tray-windows-amd64.exe` from the same release, kept next to
  `mole.exe`, puts mole in the system tray. On a Mac, `Mole.dmg` from the same release is
  the menu bar app, with its own copy of the client.

  `mole update check` says whether a newer release is out. Run the installer again to
  take it; the sign-in is kept. The Mac app looks once a day (General settings) and
  offers the new `Mole.dmg`.
- **Tower and server:** the `ghcr.io/packetstream-llc/mole-server` image, tagged with the
  release version (`0.1.0`, `0.1`) and `latest`.

## Build from source

```sh
go build ./cmd/mole ./cmd/mole-server          # client, and tower + server
scripts/build-ui && go build -tags embedui ./cmd/mole-server   # with the web UI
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
client's defaults), `release.Set` (where `mole update check` and the tower's install scripts
find releases: a GitHub releases page, or a bucket holding `<tag>/<file>`, the latest
release's files in `latest/` and its tag in `latest/VERSION`) and `webui.Override` (the
admin UI the tower serves).

## License

[GNU Affero General Public License v3.0](LICENSE).
