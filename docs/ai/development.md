# Development

## Checks

`scripts/test` runs what CI runs (`.github/workflows/e2e.yml`). Run the parts you touched:

```sh
scripts/test go      # build, vet, gofmt, race tests
scripts/test web     # regenerate API types, typecheck, build, unit tests
scripts/test ui      # the embedded-UI build (-tags embedui)
scripts/test db      # migrations against Postgres and MariaDB
scripts/test e2e http   # the containerized topologies
```

CI also has a `windows` job that `scripts/test` does not reproduce: it builds, vets and
tests `./cmd/... ./internal/... ./pkg/...` (without the tower's packages, which are not shipped for Windows) on a Windows runner, then starts `mole.exe` signed out
and the tray. It is the only place the Windows client runs.

## Local environment

`scripts/dev up` starts two towers, one per bundled auth provider; see
[deploy/dev](../../deploy/dev/README.md).

## Releasing

Push a `v*` tag. `release.yml` attaches the client binaries and `SHA256SUMS` to a GitHub
Release, and `publish.yml` pushes the matching `mole-server` image.

```sh
git tag -a v0.1.0 -m v0.1.0 && git push origin v0.1.0
```

## The Mac app

`apps/apple/Mole.xcodeproj` is a menu bar app that runs `mole daemon` and shows the
tunnels this Mac serves. It carries the `mole` CLI inside the bundle and has no logic
of its own: everything it shows comes from the CLI. Run the `MoleClient` scheme from
Xcode; Go must be installed, since the build compiles the CLI.

```sh
VERSION=0.2.0 apps/apple/MoleClient/make-app.sh   # build/Mole.app, both architectures
```

The script signs ad hoc unless `SIGN_IDENTITY` names a certificate, so it never picks
one from the keychain on its own.

A release's app is built by `release.yml` once the release exists, with
`release-app.sh`, which signs with the team's Developer ID certificate (`NUP54B832L` unless
`TEAM` says otherwise), stops unless the app and the CLI in it both carry the team's id, has
Apple notarize the app, and puts it in a disk image laid out by Finder. If only that job
fails, re-run it alone. `Mole.dmg` is not in `SHA256SUMS`.

The `release` environment, open to `v*` tags only, holds what it needs:
`DEVELOPER_ID_P12` (base64) and `DEVELOPER_ID_P12_PASSWORD`, and an App Store Connect team
key with the Developer role as `NOTARY_KEY_P8`, `NOTARY_KEY_ID` and `NOTARY_ISSUER_ID`.
Before replacing one, check that it belongs to the team: the script checks the certificate
but not the key, and submitting under another team's key puts that account at risk. The
certificate expires on 2028-01-15.

By hand it needs the certificate in the keychain, and without `NOTARY_KEY` an account on
the team signed in to Xcode:

```sh
VERSION=0.3.1 apps/apple/MoleClient/release-app.sh    # build/release/Mole.dmg
gh release upload v0.3.1 build/release/Mole.dmg
```

The app finds a newer release by running `mole update check --json --asset Mole.dmg`: as
it opens and once a day while "Check for updates automatically" is on, and from "Check
Now". A release counts only once it carries `Mole.dmg`, so a tag whose app has not been
uploaded yet is not offered. The app opens the download in the browser and replaces
nothing itself.

## The tray

`cmd/mole-tray` is the same idea for Windows, and builds for Linux (StatusNotifierItem):
a tray icon that runs `mole daemon` and has no logic of its own. It looks for `mole`
next to itself, then on `PATH`. Windows and Linux need no cgo, so both cross-compile;
macOS needs cgo and is only for trying it out; without cgo the package is left out there.

```sh
go run ./cmd/mole-tray                                                      # here
GOOS=windows GOARCH=amd64 go build -ldflags "-H windowsgui" ./cmd/mole-tray   # no console window
```

Releases carry `mole-tray-windows-amd64.exe`, built in the Dockerfile's `client-artifacts`
stage; `install.ps1` does not install it. Its icons are committed bytes, drawn once from
`apps/apple/MoleClient/Mole.icon/Assets`.
