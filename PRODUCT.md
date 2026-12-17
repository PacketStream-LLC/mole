# mole

Self-hosted tunneling. A Client exports a local service as a Tunnel, and an
authorized consumer elsewhere reaches it as if it were local.

mole is cloudflared for a self-hosted environment: an orchestrated relay/P2P
system that creates tunnels.

## Components

**Tower:** the control plane.

**Server:** the deployed, listening role. Carries tunnel traffic for Tunnels in
`relayed` mode, exports Tunnels as Unix sockets, and meshes with other Servers.

**Client:** the edge agent. Exports local ports as Tunnels, discovers
registered Tunnels, and accesses them locally. A Client is long-lived.

**Ephemeral Client:** the short-lived form, for zero-trust and browser access.
It accesses exported Tunnels only.

## Authentication

### Initial seeding token

The Tower accepts a seed token at startup, following the standard
Vault-style pattern:

- If no admin exists, the seed token creates one.
- If an admin exists, the seed token is ignored.

### Providers

Authentication is pluggable.

- **Vanilla:** the Tower owns its own accounts and tokens.
- **OIDC/OAuth2:** optional provider integrating an external SSO.
- **Distribution providers:** a vendor's own provider, bringing its own
  ownership model in place of vanilla ownership. It lives in the vendor's module,
  which imports mole and registers the provider; see `pkg/auth/providers`.

### Users

A user has:

- a configurable `isAdmin` flag: administrator of the entire mole Tower and its
  infrastructure
- ownership of Tunnels

### M2M

Admin access is available to machine-to-machine authentication.

## Servers

Admins register Servers.

A Server:

- receives and sends traffic for Tunnels in `relayed` mode
- exports Tunnels as **Unix sockets**, so a Tunnel is reachable on the Server
- **meshes** with other Servers, so a consumer on one Server reaches a Tunnel
  exported by a Client connected to a different Server

## Tunnels

A Tunnel carries TCP or UDP, chosen when it is created, and has a mode:

- **`direct`** (the default): the peers connect directly and the Tunnel is exported over P2P.
  It falls back to `relayed` when P2P cannot be set up, unless the Tunnel is
  direct-only: then the connection is refused.
- **`relayed`:** traffic travels through a Server.

The relayed path costs the operator bandwidth, so a Tower can cap what each owner
relays (a monthly quota) or draw it from a credit system of its own. An owner that
has run out has no relayed path: its relayed sessions are cut and its Tunnels work
only over P2P.

## Clients

A Client:

- exports local ports as Tunnels
- discovers registered Tunnels and accesses them locally

An **Ephemeral Client** accesses exported Tunnels only. It does not export.

## Web UI

The management console. It covers both admin and tunnel management, and shows the
visibility stack: the Tunnels, and what is on the Clients and the Servers.
