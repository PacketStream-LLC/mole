# Mole Tower — Authentication Flow

> Single bearer-token authentication. Every caller — CLI, agents, M2M, and the
> browser admin UI — presents an access token as `Authorization: Bearer <token>`.
> There is no server-side session store and no cookie flow.

## 1. Entry point: one resolver

Every authenticated request runs through `Server.resolvePrincipal`
(`pkg/tower/auth.go`), which delegates to the active provider's bearer resolver:

```
resolvePrincipal(c) -> s.resolver(c)
```

Shared by both callers:
- REST: `authMiddleware` (`pkg/tower/auth.go`)
- RPC websocket upgrade (`pkg/tower/rpc.go`)

`publicOperations` (`auth-signin`, `auth-methods`) skip auth, since they are how
a caller discovers how to authenticate / obtains a token.

## 2. Bearer token flow — a distribution's provider

A distribution of mole (a vendor's module that imports this one) registers its own
provider with `auth.Register`. Its resolver reads whatever the deployment needs from
the request -- a bearer token plus a project header, say -- and returns the
`Principal` the tower scopes resources by. Core knows neither the header nor the
services behind it.

## 3. Bearer token flow — generic `oauth2` provider

`pkg/auth/providers/oauth2`. Vendor-independent; any OIDC issuer.

- JWKS mode (default): the token is a JWT, verified locally against the issuer's
  published keys. `alg` is allow-listed (no `alg:none`/HMAC confusion). `iss`,
  `exp` (required), `nbf`, and optional `aud`/`RequiredScope` are all checked.
- UserInfo mode (`Opaque`): token validated by calling the issuer's userinfo
  endpoint, cached for 30s.
- `OwnerClaim` (default `sub`) -> `Principal.OwnerID`; `UserClaim` (default
  `sub`) -> `UserID`; optional `AdminClaim`/`AdminValue`.
- Note: `owner == "" -> 403`. A deployment that points `OwnerClaim` at a claim a
  token lacks will reject that token; this provider has no privileged bypass of
  its own.

## 4. Password flow (local provider only)

`POST /v1/auth/signin` exchanges username/password for a tower-issued bearer
token, but only when the provider implements `PasswordAuthenticator` (the local
provider). Any other provider answers 501. The returned token is then used as a
normal bearer, exactly like every other credential.

## 5. Token exchange (public + confidential clients)

A browser cannot hold a `client_secret`, so a **confidential** OAuth2 client
cannot complete the code→token exchange itself. The tower exposes a server-side
exchanger for this:

```
POST /v1/auth/token   { code, redirect_uri, verifier? } -> { token, refresh_token?, expires_in? }
```

- Implemented by any provider that satisfies `auth.TokenExchanger`
  (`ExchangeCode`). The generic `oauth2` provider does.
- One path serves both client shapes (`pkg/oidc.Config.Exchange`):
  - **Public client** (no secret): the code is authenticated by the PKCE
    `verifier`; nothing secret is sent.
  - **Confidential client** (`*_CLIENT_SECRET` set): the tower authenticates to
    the token endpoint with the secret (HTTP Basic). The secret never leaves the
    tower and is never advertised.
- The tower stores nothing: the token is returned to the caller, which uses it
  as a bearer like every other credential.
- Advertised as `token_exchange_path` in `/v1/auth/methods`. The endpoint is only
  registered when the provider implements the exchanger.

Two distinct OAuth2 clients (do not conflate):
- **mole-client** — PUBLIC, what mole clients (`mole login`) sign in with.
  Registered with the issuer with a loopback redirect `http://127.0.0.1/callback`
  (any port). It is the tower's own `client_auth` setting, kept apart from the auth
  provider that signs in the web UI: `MOLE_TOWER_CLIENT_AUTH_CLIENT_ID`, with
  `MOLE_TOWER_CLIENT_AUTH_ISSUER` / `MOLE_TOWER_CLIENT_AUTH_SCOPES` defaulting to the
  provider's OAuth2 issuer and scopes. It is advertised as `client_id` at
  `/v1/client-auth/methods`, a separate endpoint from the web UI's `/v1/auth/methods`.
  `mole login` discovers it there -- nothing is baked into the binary -- runs PKCE
  against the issuer, and refreshes on its own. Once signed in it answers the
  advertised `request_inputs` (a project, say) with `--input
  NAME=VALUE` (a distribution may give one its own flag, `cli.AddLoginInput`) or, on a terminal, a
  selection of the values listed at the input's `choices_path` (the caller's
  projects), and sends them as headers on every request. Without `client_auth`,
  mole clients are offered no OAuth2 sign-in.
- **the provider's client** (`MOLE_OIDC_CLIENT_ID` + optional
  `MOLE_OIDC_CLIENT_SECRET` for the generic `oauth2` provider) — what the web UI signs
  in with. When it is confidential, the secret lives only on the tower.

A `mole-server` data-plane process authenticates with OAuth2 client credentials
(`MOLE_SERVER_OAUTH_*`) and refreshes its access token automatically.

## 6. Browser admin UI

The SPA runs public-client **PKCE** against the tower's issuer
(`web/src/auth/pkce.ts`, `AuthContext.signInWithOIDC`) and lands on `/callback`.
At the callback it completes the exchange one of two ways
(`completeLogin` in `pkce.ts`):
- If the tower advertises `token_exchange_path`, it POSTs the code there and the
  tower exchanges it (required for a confidential client).
- Otherwise it exchanges the code directly at the issuer (public client).

Either way it stores the access token in `sessionStorage` and attaches it as
`Authorization: Bearer <token>` on every API call (`web/src/api/client.ts`), so
the browser ends up authenticating exactly like the CLI. Token-mode (paste a
token) and password sign-in end in the same bearer credential.

## 7. Provider capability interfaces

- `Resolver` — per-request bearer auth (all providers).
- `MethodDescriber` — advertises sign-in methods at `/v1/auth/methods`.
- `TokenExchanger` — server-side code→token exchange (`oauth2`).
- `PasswordAuthenticator` — local provider only; 501 elsewhere.
- `TokenAdministrator` / `UserAdministrator` — optional admin of a provider's
  own credentials/accounts; 501 when the provider does not own them.
