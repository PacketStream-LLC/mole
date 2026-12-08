# Development

## Checks

`scripts/test` runs what CI runs (`.github/workflows/e2e.yml`). Run the parts you touched:

```sh
scripts/test go      # build, vet, gofmt, race tests
scripts/test web     # regenerate API types, typecheck, build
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
