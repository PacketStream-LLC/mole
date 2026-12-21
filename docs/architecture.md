# Architecture

mole is four parts. A tunnel is either `relayed`, where a server carries its traffic, or
peer to peer over WebRTC, where the two clients talk directly and the tower only sets the
session up. A tunnel is peer to peer (`direct`) unless it is created `relayed`. A `direct` tunnel falls back to `relayed` when the two ends
cannot reach each other, unless it is set direct-only, with
`mole tunnel add --mode direct --direct-only` or `direct_only` in the API: then the
connection is refused instead. Turning it on applies to connections made from then on: one
that is already relayed stays so until it closes, and its consumer may open more for up to
30 seconds.

A tunnel carries TCP unless it is created with `mole tunnel add --protocol udp` (`protocol`
in the API), which is fixed from then on. A consumer reaches a UDP tunnel with
`mole export --udp 127.0.0.1:5353 <tunnel-id>`: each address that sends to that port gets a
flow of its own, which ends after two minutes with nothing sent either way. A front proxy
written with the Go SDK opens one flow per sender with `molesdk.Client.DialPacketFrom`,
which refuses a TCP tunnel. Peer to peer,
datagrams are sent as UDP would send them, unordered and never resent. Relayed, they
travel over a connection that resends, so a lost packet delays the ones after it: use
`direct` for games, voice and VPNs. UDP tunnels have no PROXY protocol header, no
socket in an export directory, no `mole connect` and no terminal in the web UI. Both
clients must be a version that has them, or the tower refuses the session. Where several
towers form one deployment, upgrade all of them before adding a UDP tunnel.

| Part | What it does |
| --- | --- |
| Tower | Control plane: accounts, the registry of tunnels, clients and servers, and setting up sessions. |
| Server | Data plane: carries `relayed` tunnels, exports them as Unix sockets, and meshes with other servers. |
| Client | Runs next to your service: exports local ports as tunnels and reaches tunnels it may use. |
| Web UI | The management console, served by the tower. |

The tower and the server are one binary, `mole-server`; the client is `mole`.

A tower whose people manage tunnels somewhere else, such as a product's own portal, names
that place with `console_url` (`MOLE_TOWER_CONSOLE_URL`). The clients then open it instead
of the tower's web UI. A tower built without the web UI and with no `console_url` tells
them there is no console, and they offer none.
