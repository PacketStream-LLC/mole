import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import { api, unwrap, unwrapEmpty } from "./client";

// Keys are per resource so a mutation invalidates only what it changed.
const keys = {
  info: ["info"] as const,
  clients: (q: string) => ["clients", q] as const,
  servers: (q: string) => ["servers", q] as const,
  tunnels: (q: string) => ["tunnels", q] as const,
  users: ["users"] as const,
  tokens: ["tokens"] as const,
  zeroRatings: ["zero-ratings"] as const,
  authMethods: ["auth-methods"] as const,
  traffic: (tunnelId: string, byTunnel: boolean) => ["traffic", tunnelId, byTunnel] as const,
};

/** useTowerInfo reports the deployment shape so the UI can adapt to it. */
export function useTowerInfo() {
  return useQuery({
    queryKey: keys.info,
    queryFn: async () => unwrap(await api.GET("/v1/info", {})),
  });
}

/**
 * useAuthMethods reports how this tower expects callers to authenticate. The endpoint is
 * public, so the sign-in page can call it before any credential exists.
 */
export function useAuthMethods() {
  return useQuery({
    queryKey: keys.authMethods,
    queryFn: async () => unwrap(await api.GET("/v1/auth/methods", {})),
    // The deployment's auth shape does not change while a page is open.
    staleTime: Infinity,
    retry: false,
  });
}

export function useClients(query = "") {
  return useQuery({
    queryKey: keys.clients(query),
    queryFn: async () =>
      unwrap(await api.GET("/v1/clients", { params: { query: { q: query } } })),
  });
}

export function useServers(query = "") {
  return useQuery({
    queryKey: keys.servers(query),
    queryFn: async () =>
      unwrap(await api.GET("/v1/servers", { params: { query: { q: query } } })),
  });
}

export function useTunnels(query = "") {
  return useQuery({
    queryKey: keys.tunnels(query),
    queryFn: async () =>
      unwrap(await api.GET("/v1/tunnels", { params: { query: { q: query } } })),
  });
}

/**
 * useTraffic reads the last 24 hours by the hour, split by type and rating, so one answer
 * serves the relayed, peer-to-peer and combined views and the billed traffic is never summed with the
 * other by the tower. byTunnel keeps the tunnel on each row, for a caller that filters.
 */
export function useTraffic({ tunnelId = "", byTunnel = false } = {}) {
  return useQuery({
    queryKey: keys.traffic(tunnelId, byTunnel),
    queryFn: async () =>
      unwrap(
        await api.GET("/v1/traffic", {
          params: {
            query: {
              step: "1h",
              group_by: byTunnel ? "type,rating,tunnel" : "type,rating",
              type: "combined",
              ...(tunnelId && { tunnel_id: tunnelId }),
            },
          },
        }),
      ),
  });
}

export function useDeleteClient() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (id: string) =>
      unwrapEmpty(await api.DELETE("/v1/clients/{id}", { params: { path: { id } } })),
    // Deleting a client removes its tunnels too, so both lists are stale.
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: ["clients"] });
      await qc.invalidateQueries({ queryKey: ["tunnels"] });
    },
  });
}

/**
 * useRenameClient renames a client. The name holds across the client's reconnects; an
 * empty name drops the rename, so the client is listed under the name it reports.
 */
export function useRenameClient() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async ({ id, name }: { id: string; name: string }) =>
      unwrap(await api.PATCH("/v1/clients/{id}", { params: { path: { id } }, body: { name } })),
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: ["clients"] });
    },
  });
}

export function useDeleteServer() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (id: string) =>
      unwrapEmpty(await api.DELETE("/v1/servers/{id}", { params: { path: { id } } })),
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: ["servers"] });
    },
  });
}

export function useSetServerMaintenance() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async ({ id, maintenance }: { id: string; maintenance: boolean }) =>
      unwrap(
        await api.PUT("/v1/servers/{id}/maintenance", {
          params: { path: { id } },
          body: { maintenance },
        }),
      ),
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: ["servers"] });
    },
  });
}

export type ZeroRatingKind = "client" | "server" | "user";

export function useZeroRatings(enabled: boolean) {
  return useQuery({
    queryKey: keys.zeroRatings,
    queryFn: async () => unwrap(await api.GET("/v1/zero-ratings", {})),
    enabled,
  });
}

/** useSetZeroRating exempts someone from relay billing (on), or ends that. */
export function useSetZeroRating() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async ({
      on,
      ...rule
    }: {
      on: boolean;
      kind: ZeroRatingKind;
      id: string;
      note?: string;
    }) => {
      if (on) {
        unwrap(await api.PUT("/v1/zero-ratings", { body: rule }));
        return;
      }
      const { kind, id } = rule;
      unwrapEmpty(await api.DELETE("/v1/zero-ratings", { params: { query: { kind, id } } }));
    },
    // A rule shows on the client or server it names too.
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: keys.zeroRatings });
      await qc.invalidateQueries({ queryKey: ["clients"] });
      await qc.invalidateQueries({ queryKey: ["servers"] });
    },
  });
}

export function useDeleteTunnel() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (id: string) =>
      unwrapEmpty(await api.DELETE("/v1/tunnels/{id}", { params: { path: { id } } })),
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: ["tunnels"] });
      await qc.invalidateQueries({ queryKey: ["clients"] });
    },
  });
}

/**
 * useCreateTunnel defines a tunnel on a client. The tower pushes the assignment to the
 * client, which needs no local configuration for it.
 */
export function useCreateTunnel() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (body: {
      client_id: string;
      name: string;
      target: string;
      mode?: string;
      protocol?: "tcp" | "udp";
      direct_only?: boolean;
    }) => unwrap(await api.POST("/v1/tunnels", { body })),
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: ["tunnels"] });
      await qc.invalidateQueries({ queryKey: ["clients"] });
    },
  });
}

/** useUpdateTunnel edits a tunnel's name, target, mode or direct-only setting. Omitted fields are left alone. */
export function useUpdateTunnel() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async ({
      id,
      ...body
    }: {
      id: string;
      name?: string;
      target?: string;
      mode?: string;
      direct_only?: boolean;
    }) => unwrap(await api.PATCH("/v1/tunnels/{id}", { params: { path: { id } }, body })),
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: ["tunnels"] });
    },
  });
}

/**
 * useTunnelConfig reads a single tunnel, including its target, which the list endpoint
 * omits because consumers must not see it.
 */
export function useTunnelConfig(id: string | null) {
  return useQuery({
    queryKey: ["tunnel-config", id] as const,
    queryFn: async () =>
      unwrap(
        await api.GET("/v1/tunnels/{id}/config", { params: { path: { id: id as string } } }),
      ),
    enabled: id !== null,
  });
}

// --- local accounts ---
//
// These endpoints answer 501 unless /v1/info reports user_management, and the Users page
// is gated on it.

export function useUsers(enabled = true) {
  return useQuery({
    queryKey: keys.users,
    queryFn: async () => unwrap(await api.GET("/v1/users", {})),
    enabled,
  });
}

export function useCreateUser() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (body: { username: string; password: string; admin: boolean }) =>
      unwrap(await api.POST("/v1/users", { body })),
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: keys.users });
    },
  });
}

export function useDeleteUser() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (id: string) =>
      unwrapEmpty(await api.DELETE("/v1/users/{id}", { params: { path: { id } } })),
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: keys.users });
    },
  });
}

export function useSetUserPassword() {
  return useMutation({
    mutationFn: async ({ id, password }: { id: string; password: string }) =>
      unwrapEmpty(
        await api.PUT("/v1/users/{id}/password", {
          params: { path: { id } },
          body: { password },
        }),
      ),
  });
}

// --- agent tokens ---
//
// A server cannot sign in, so it authenticates with a long-lived token. The value comes
// back from the create call only. The endpoints answer 501 unless /v1/info reports
// token_management, and the page is gated on it.

export function useTokens(enabled = true) {
  return useQuery({
    queryKey: keys.tokens,
    queryFn: async () => unwrap(await api.GET("/v1/tokens", {})),
    enabled,
  });
}

export function useCreateToken() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (body: { label?: string; admin?: boolean; owner_id?: string }) =>
      unwrap(await api.POST("/v1/tokens", { body })),
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: keys.tokens });
    },
  });
}

export function useRevokeToken() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (id: string) =>
      unwrapEmpty(await api.DELETE("/v1/tokens/{id}", { params: { path: { id } } })),
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: keys.tokens });
    },
  });
}

export function useSetUserAdmin() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async ({ id, admin }: { id: string; admin: boolean }) =>
      unwrapEmpty(
        await api.PUT("/v1/users/{id}/admin", {
          params: { path: { id } },
          body: { admin },
        }),
      ),
    // Admin changes affect the caller's own view when self-applied, so refresh info too.
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: keys.users });
      await qc.invalidateQueries({ queryKey: keys.info });
    },
  });
}
