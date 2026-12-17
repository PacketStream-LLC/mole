// The tower publishes no health field for a tunnel, so reachability is derived here by
// joining tunnels to their clients and servers.
import type { ClientInfo, ServerInfo, TunnelInfo } from "./types";

/** A tunnel in relayed mode needs a mesh server to carry its bytes; a direct one does not. */
export const RELAYED = "relayed";

/** modeLabel is a tunnel's mode as shown, marking a UDP tunnel and a direct one that refuses the relayed fallback. */
export function modeLabel(tunnel: { mode: string; protocol?: string; direct_only?: boolean }): string {
  return [tunnel.protocol, tunnel.mode, tunnel.direct_only && "no relay"].filter(Boolean).join(", ");
}

/**
 * Whether a client may be given this server: it allows ingress, is connected, out of
 * maintenance and not draining. Mirrors the tower's own check.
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
  /** Why the path cannot carry traffic, as a sentence. Null when the path is fine. */
  reason: string | null;
  /** Which hop is blocking: what to go look at next. */
  blockedAt: "client" | "server" | null;
}

/**
 * resolveTunnel decides whether one tunnel's path can carry traffic: its client must be
 * connected and, for a relayed tunnel, some connected server must advertise an endpoint.
 *
 * `unknown` covers a client this caller cannot see (another owner's), where calling the
 * path broken would be a guess.
 */
export function resolveTunnel(
  tunnel: TunnelInfo,
  clientsByID: Map<string, ClientInfo>,
  servers: ServerInfo[],
  /**
   * False while the clients list is still loading, so a client that has not arrived is
   * not mistaken for one hidden by permissions.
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

  if (tunnel.protocol === "udp" && !client.datagrams) {
    return {
      tunnel,
      client,
      reach: "unreachable",
      reason: `Its client ${displayName(client)} runs a version of mole without UDP tunnels. Update it there.`,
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

/** shortID trims a UUID to its leading block, so summary lines stay readable. */
export function shortID(id: string): string {
  const head = id.split("-")[0] ?? id;
  return head.length >= 8 ? head : id;
}
