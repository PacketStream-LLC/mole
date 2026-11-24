// Reachability derivation.
//
// The tower publishes no health field for a tunnel: TunnelInfo carries only its id,
// name, mode and client_id. Whether a consumer can actually reach it is a property of
// the PATH, and the path spans three resources the API returns separately. So the
// answer has to be derived here, by joining them.
//
// This is the join the operator was previously doing by hand -- reading a client_id
// off a tunnel row, finding that UUID in the clients table, and remembering whether a
// relayed tunnel also needs a server. Doing it once, in one place, is what lets the
// UI answer "is it up" and "why can't it reach" instead of printing identifiers.
import type { ClientInfo, ServerInfo, TunnelInfo } from "./types";

/** A tunnel in relayed mode needs a mesh server to carry its bytes; a direct one does not. */
export const RELAYED = "relayed";

/**
 * Whether a client may be given this server now: it allows ingress and is connected,
 * out of maintenance and not draining -- what the tower checks before handing a
 * server to a client.
 */
export function takesIngress(s: ServerInfo): boolean {
  return s.connected && s.allow_ingress && !s.maintenance && !s.draining;
}

export type Reach = "reachable" | "unreachable" | "unknown";

export interface TunnelHealth {
  tunnel: TunnelInfo;
  /** The exporting client, when it is visible to this caller. */
  client: ClientInfo | undefined;
  reach: Reach;
  /**
   * Why the path cannot carry traffic, phrased as the blocking condition rather than
   * a status word. Null when the path is fine. This is the answer to the question an
   * operator actually opens the console with.
   */
  reason: string | null;
  /** Which hop is blocking: what to go look at next. */
  blockedAt: "client" | "server" | null;
}

/**
 * resolveTunnel decides whether one tunnel's path can carry traffic.
 *
 * A tunnel is reachable when its exporting client holds a live control connection,
 * and -- for a relayed tunnel -- some mesh server is also connected and advertising an
 * endpoint a consumer can dial. A server with no endpoints is connected but useless
 * for relaying, which is a genuinely confusing state worth naming separately.
 *
 * `unknown` is distinct from `unreachable` on purpose. A non-admin caller may see a
 * tunnel whose client belongs to another owner and is therefore absent from the
 * clients list; claiming that path is broken would be a guess. Saying so is honest.
 */
export function resolveTunnel(
  tunnel: TunnelInfo,
  clientsByID: Map<string, ClientInfo>,
  servers: ServerInfo[],
  /**
   * Whether the clients list has actually arrived. A map that is merely not loaded
   * yet looks exactly like one that omits a client for permission reasons, and
   * guessing between them tells the operator a tunnel is broken for the wrong
   * reason during the first paint. Absent means "assume loaded".
   */
  resolved = true,
): TunnelHealth {
  const client = clientsByID.get(tunnel.client_id);

  if (!client) {
    return {
      tunnel,
      client,
      reach: "unknown",
      // Do not name a cause that has not been established.
      reason: resolved
        ? "Its client is not visible to your account, so its state cannot be read."
        : null,
      blockedAt: null,
    };
  }

  if (!client.connected) {
    return {
      tunnel,
      client,
      reach: "unreachable",
      reason: `Its client ${displayName(client)} is offline.`,
      blockedAt: "client",
    };
  }

  if (tunnel.mode === RELAYED) {
    const usable = servers.filter(takesIngress);
    if (usable.length === 0 && !resolved) {
      // An empty server list that has not loaded is not evidence of a missing server.
      return { tunnel, client, reach: "unknown", reason: null, blockedAt: null };
    }
    if (usable.length === 0) {
      const connected = servers.filter((s) => s.connected);
      const reason =
        connected.length > 0
          ? "It is relayed, and no connected server takes clients: none allows ingress."
          : servers.length > 0
            ? "It is relayed, and no mesh server is connected to carry it."
            : "It is relayed, but no mesh server is registered to carry it.";
      return { tunnel, client, reach: "unreachable", reason, blockedAt: "server" };
    }
  }

  return { tunnel, client, reach: "reachable", reason: null, blockedAt: null };
}

/** resolveAll derives health for every tunnel against one snapshot of the mesh. */
export function resolveAll(
  tunnels: TunnelInfo[],
  clients: ClientInfo[],
  servers: ServerInfo[],
  /** Pass false while the clients or servers lists are still in flight. */
  resolved = true,
): TunnelHealth[] {
  const byID = new Map(clients.map((c) => [c.id, c]));
  return tunnels.map((t) => resolveTunnel(t, byID, servers, resolved));
}

export interface MeshSummary {
  tunnels: number;
  reachable: number;
  unreachable: number;
  unknown: number;
  clientsOnline: number;
  clientsTotal: number;
  serversUsable: number;
  serversTotal: number;
  /** True when nothing is registered at all, which is a fresh install rather than an outage. */
  empty: boolean;
}

export function summarize(
  health: TunnelHealth[],
  clients: ClientInfo[],
  servers: ServerInfo[],
): MeshSummary {
  return {
    tunnels: health.length,
    reachable: health.filter((h) => h.reach === "reachable").length,
    unreachable: health.filter((h) => h.reach === "unreachable").length,
    unknown: health.filter((h) => h.reach === "unknown").length,
    clientsOnline: clients.filter((c) => c.connected).length,
    clientsTotal: clients.length,
    serversUsable: servers.filter(takesIngress).length,
    serversTotal: servers.length,
    empty: health.length === 0 && clients.length === 0 && servers.length === 0,
  };
}

/** displayName prefers the operator-assigned name, falling back to a short id. */
export function displayName(r: { name?: string; id: string }): string {
  const name = r.name?.trim();
  return name ? name : shortID(r.id);
}

/**
 * shortID trims a UUID to its leading block. Full ids stay available on the resource's
 * own row; a summary line that spells out three UUIDs is unreadable at a glance.
 */
export function shortID(id: string): string {
  const head = id.split("-")[0] ?? id;
  return head.length >= 8 ? head : id;
}
