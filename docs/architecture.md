# Architecture

mole is four parts. A tunnel is either `relayed`, where a server carries its traffic, or
peer to peer over WebRTC, where the two clients talk directly and the tower only sets the
session up.

| Part | What it does |
| --- | --- |
| Tower | Control plane: accounts, the registry of tunnels, clients and servers, and setting up sessions. |
| Server | Data plane: carries `relayed` tunnels, exports them as Unix sockets, and meshes with other servers. |
| Client | Runs next to your service: exports local ports as tunnels and reaches tunnels it may use. |
| Web UI | The management console, served by the tower. |

The tower and the server are one binary, `mole-server`; the client is `mole`.
