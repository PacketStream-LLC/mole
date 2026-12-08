# Authentication

Every caller (the CLI, agents, machine clients and the web UI) sends an access token as
`Authorization: Bearer <token>`. The tower keeps no sessions and sets no cookies.

Which tokens are accepted depends on the tower's auth provider
(`auth_provider`, `MOLE_TOWER_AUTH_PROVIDER`).

## `local` (default)

The tower has its own accounts and tokens.

- People sign in with a username and password (`mole login`, or the web UI) and get a
  token back.
- Servers and other machines use an admin token: `mole-server tokens add --admin`.
- `MOLE_TOWER_BOOTSTRAP_TOKEN` is an admin token for a tower with no admin account yet.
  It is never stored, and stops working once an admin account exists.
- `MOLE_TOWER_BOOTSTRAP_ADMIN` / `MOLE_TOWER_BOOTSTRAP_ADMIN_PASSWORD` create one admin
  account on first start. Existing accounts are left alone.

## `oauth2`

Any OIDC issuer. The tower checks the token and takes the owner from one of its claims.

| Env | |
|---|---|
| `MOLE_OIDC_ISSUER` | The issuer. Tokens are JWTs checked against its published keys. |
| `MOLE_OIDC_OPAQUE_TOKENS` | Check tokens at the issuer's userinfo endpoint instead, for tokens that are not JWTs. |
| `MOLE_OIDC_AUDIENCE` | Required `aud`. Empty accepts any token the issuer signed. |
| `MOLE_OIDC_REQUIRED_SCOPE` | Scope a token must carry to use this tower. |
| `MOLE_OIDC_OWNER_CLAIM` | Claim that names the owner (default `sub`). A token without it is refused. |
| `MOLE_OIDC_USER_CLAIM` | Claim that names the user (default `sub`). |
| `MOLE_OIDC_ADMIN_CLAIM`, `MOLE_OIDC_ADMIN_VALUE` | Claim and value that make the caller an admin. |
| `MOLE_OIDC_CLIENT_ID`, `MOLE_OIDC_CLIENT_SECRET`, `MOLE_OIDC_SCOPES` | The OAuth2 client the web UI signs in with. |

Two OAuth2 clients are involved, and they are separate registrations at the issuer:

- **The web UI's client** (`MOLE_OIDC_CLIENT_ID`). It may be public or confidential. With
  a secret set, the tower does the code exchange for the browser (`POST /v1/auth/token`),
  so the secret stays on the tower.
- **The mole client's** (`MOLE_TOWER_CLIENT_AUTH_CLIENT_ID`), which `mole login` uses. It
  is a public client with the loopback redirect `http://127.0.0.1/callback` (any port).
  `MOLE_TOWER_CLIENT_AUTH_ISSUER` and `MOLE_TOWER_CLIENT_AUTH_SCOPES` default to the
  provider's. Without it, `mole login` offers no OAuth2 sign-in.

A `mole-server` signs in with client credentials (`MOLE_SERVER_OAUTH_TOKEN_URL`,
`MOLE_SERVER_OAUTH_CLIENT_ID`, `MOLE_SERVER_OAUTH_CLIENT_SECRET`,
`MOLE_SERVER_OAUTH_AUDIENCE`) and renews its token itself.

## Your own provider

A distribution (see the README) registers a provider with `auth.Register`. Its resolver
reads what it needs from the request and returns who the caller is and which owner they
act for. It can also ask `mole login` for extra inputs, such as a project, which are then
sent as headers on every request (`--input NAME=VALUE`).
