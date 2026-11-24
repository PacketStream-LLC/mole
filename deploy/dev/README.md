# Development environment

Two towers side by side, one per auth provider, so the difference between them is
visible without reconfiguring anything.

```
scripts/dev up       # build and start
scripts/dev smoke    # verify both providers end to end
scripts/dev down     # stop and remove volumes
```

| Service | URL | Provider | How a caller authenticates |
|---|---|---|---|
| `tower-local` | http://127.0.0.1:8080 | `local` | clients: username/password. servers: an admin token |
| `tower-oauth2` | http://127.0.0.1:8081 | `oauth2` | bearer token from the mock issuer |
| `mockoidc` | http://127.0.0.1:9000 | — | test-only OIDC issuer |

Each tower has a server, an exporting client and a shared `echo` origin. The
origin publishes **no port**, so reaching it proves a tunnel actually carried bytes.

## Where tunnels come from

The tower is the single source of truth, so a tunnel is a row in its database and
there is no way to put one in a client's config file. `client-local` therefore starts
its daemon, waits to be issued a client id, and then asks the tower for its two
tunnels (`deploy/mole-client-bootstrap.sh`):

```bash
mole tunnel add echo:7000 --name echo --mode relayed
mole tunnel add echo:7000 --name echo-p2p --mode direct
mole tunnel list
```

Adding one by hand works the same way, against a running or a stopped client — the
tower records it either way, and pushes it down to a client that is connected:

```bash
docker compose -f deploy/dev/docker-compose.yml exec client-local \
  mole tunnel add 8080 --name web
```

## Who authenticates how

There are two distinct credentials, and mixing them up is what the current model
exists to prevent.

**A client is a person.** It signs in as a user, and that session is its credential:
whoever logged in owns the tunnels that client serves.

```bash
mole login --tower http://127.0.0.1:8080   # prompts; stores the session
mole whoami                                # what the tower says you are
mole logout                                # revokes it server-side too
```

`mole login` first asks the tower what it supports (`GET /v1/auth/methods`) and runs
the matching flow, so the same binary works against `tower-local` (password) and
`tower-oauth2` (OIDC). An explicit `--token`/`MOLE_TOKEN` still wins over the stored
session.

**A server is not a person.** It cannot type a password, so it authenticates with a
token — and that token must be an **admin** one, because registering a server requires
admin and admin is what gives the server reach across owners.

```bash
# Mint one per server so it can be revoked on its own:
docker compose -f deploy/dev/docker-compose.yml exec tower-local \
  mole-server tokens add --admin --label server-1 --database /data/tower.db

scripts/dev tokens local     # list them (values are never shown again)
docker compose -f deploy/dev/docker-compose.yml exec tower-local \
  mole-server tokens revoke 2 --database /data/tower.db
```

`--bootstrap-token` seeds one admin token so a fresh tower can mint the rest. It is
not meant to be handed out: a shared credential cannot be revoked for one agent.

## The three providers

### `local` — everything is local

Accounts live in the tower's database and sign in with a password. Ownership is
per-user: your `OwnerID` is your own user id, so you own what you create.

```bash
scripts/dev token local                 # session token for the seeded admin
scripts/dev api local /v1/clients       # authenticated call

# Manage accounts directly against the database, which works before any
# credential exists:
docker compose -f deploy/dev/docker-compose.yml exec tower-local \
  mole-server users add bob --database /data/tower.db --password 'hunter2-longer'
```

### `oauth2` — any standards-compliant OIDC issuer

The tower validates a bearer token and derives the owner from a **configurable
claim**. Here `MOLE_OIDC_OWNER_CLAIM=org_id`, so ownership is per-tenant: several
users can act as the same owner. Set it to `sub` for per-user ownership instead.

```bash
scripts/dev token oauth2               # sub=alice, org_id=team-a
scripts/dev token oauth2-admin         # adds the mole-admin role
scripts/dev api oauth2 /v1/info
```

Tokens are verified locally against the issuer's JWKS, so there is no per-request
call to the issuer. Set `MOLE_OIDC_OPAQUE_TOKENS=true` to validate via `userinfo`
instead, which is what opaque (non-JWT) tokens require.

The gates are worth knowing: `MOLE_OIDC_AUDIENCE` stops a token minted for another
service from working here, and `MOLE_OIDC_REQUIRED_SCOPE` is the coarse "may use this
tower at all" check. Leaving the audience empty accepts any token the issuer signed.

Admin comes from the token too: `MOLE_OIDC_ADMIN_CLAIM`/`MOLE_OIDC_ADMIN_VALUE` name
the claim that grants it (here `roles` containing `mole-admin`). A missing claim is
never admin.

## Admin UI

Run it on the host so it can be edited live (`scripts/dev ui` prints this too):

```bash
cd web && npm install

# local tower: sign in as admin / admin-dev-password
MOLE_TOWER_URL=http://127.0.0.1:8080 npm run dev

# oauth2 tower: "Sign in with SSO" against the mock issuer
MOLE_TOWER_URL=http://127.0.0.1:8081 \
VITE_OIDC_ISSUER=http://127.0.0.1:9000 \
VITE_OIDC_CLIENT_ID=mole-dev \
VITE_OIDC_SCOPES="openid profile offline_access mole.use" \
  npm run dev
```

Both towers allow `http://localhost:5173` via `--cors-origin`. A wildcard origin is
rejected at startup: the API is credentialed, so `*` would let any site drive it as
the signed-in user.

## Caveats

`mockoidc` is a **test fixture**. It approves every authorization request without
authenticating anyone, accepts any client id, and mints a new signing key on each
start. It lives in the `e2e` image stage precisely so it never reaches production.

The seeded admin password comes from the compose file, which is fine for a dev box and
not for anything else. Use `mole-server users add` beyond first-run setup.
