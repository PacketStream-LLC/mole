# Running several towers

Each agent keeps one websocket open to one tower, and what that tower knows about the
agent lives in its memory. Two towers that share only a database disagree: a server
connected to one is offline to the other.

Towers that share a **valkey** (or Redis) form one deployment. Without one, run a
single tower.

## Configuration

| Setting | Env | |
|---|---|---|
| `valkey.init_address` | `MOLE_TOWER_VALKEY_INIT_ADDRESS` | Comma-separated nodes; a cluster is discovered from them. Empty = single tower. |
| `valkey.username` | `MOLE_TOWER_VALKEY_USERNAME` | |
| `valkey.password` | `MOLE_TOWER_VALKEY_PASSWORD` | |
| `valkey.key_prefix` | `MOLE_TOWER_VALKEY_KEY_PREFIX` | Default `mole`. Give each deployment sharing a valkey its own, e.g. `mole-dev` and `mole-prod`. |

All towers of a deployment also share the tower database. Every key is under the hash
tag `{<prefix>}`, so on a valkey cluster they share a slot.

## Limits

- Pub/sub delivers at most once. A lost presence event is repaired by the next resync;
  a lost offer fails that broker after the offer timeout and the agent retries.
