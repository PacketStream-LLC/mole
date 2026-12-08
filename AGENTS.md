# AGENTS.md

How to work on mole. The code is the truth: where it and a document disagree, go by the
code, and fix the document in the same change.

- `README.md` and `docs/*.md` are for people who run mole. Notes for agents and
  maintainers go in `docs/ai/`.
- [docs/ai/development.md](docs/ai/development.md): the checks, the local environment, and
  how a release is cut.
- [docs/ai/traffic.md](docs/ai/traffic.md), [docs/ai/cluster.md](docs/ai/cluster.md): how relay
  traffic is counted, and what towers keep in valkey.
- [docs/ai/web-design.md](docs/ai/web-design.md): why the admin console is built the way it is.
- [PRODUCT.md](PRODUCT.md): the model mole implements.
