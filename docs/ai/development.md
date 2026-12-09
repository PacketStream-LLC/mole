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
one from the keychain on its own. No workflow builds the app, and releases do not carry
it: that waits on a Developer ID certificate for the team, to notarize it with.
