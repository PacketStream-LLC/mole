import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import { api, unwrap, unwrapEmpty } from "./client";

// Query keys are namespaced per resource so a mutation can invalidate exactly what
// it changed. Deleting a client also affects tunnels, which is why those
// invalidations are grouped rather than targeted.
const keys = {
  info: ["info"] as const,
  clients: (q: string) => ["clients", q] as const,
  servers: (q: string) => ["servers", q] as const,
  tunnels: (q: string) => ["tunnels", q] as const,
  users: ["users"] as const,
  tokens: ["tokens"] as const,
  authMethods: ["auth-methods"] as const,
};

/** useTowerInfo reports the deployment shape so the UI can adapt to it. */
export function useTowerInfo() {
  return useQuery({
    queryKey: keys.info,
    queryFn: async () => unwrap(await api.GET("/v1/info", {})),
  });
}

/**
 * useAuthMethods reports how this tower expects callers to authenticate. Unlike
 * /v1/info it is public, so the sign-in page can adapt BEFORE any credential
 * exists -- which is the whole point of asking.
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
 * useCreateTunnel defines a tunnel on a client.
 *
 * The tower is the single source of truth for tunnels, so this is the same write a
 * client makes when it reports one: the row lands in the tower, and the tower pushes
 * the assignment to the client, which then serves it. The client needs no local
 * configuration for a tunnel created here.
 */
export function useCreateTunnel() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (body: {
      client_id: string;
      name: string;
      target: string;
      mode?: string;
    }) => unwrap(await api.POST("/v1/tunnels", { body })),
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: ["tunnels"] });
      await qc.invalidateQueries({ queryKey: ["clients"] });
    },
  });
}

/** useUpdateTunnel edits a tunnel's name, target or mode. Omitted fields are left alone. */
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
    }) => unwrap(await api.PATCH("/v1/tunnels/{id}", { params: { path: { id } }, body })),
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: ["tunnels"] });
    },
  });
}

/**
 * useTunnel reads a single tunnel, including its target.
 *
 * The list endpoint deliberately omits the target -- that shape is what consumers
 * receive. Editing one means seeing where it points, so the edit form reads the tunnel
 * on its own rather than the list carrying a field most callers must not have.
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
// These only work on a tower whose provider owns its accounts; /v1/info reports
// that as user_management, and the Users page is gated on it. The endpoints answer
// 501 elsewhere, so the query is not even attempted.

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
// A server is not a person and cannot sign in, so it authenticates with a long-lived
// token. Minting one per server is what makes a credential revocable on its own, and it
// is what a deployment needs in order to stop reusing the seed token.
//
// A token's VALUE comes back from the create call and nowhere else. /v1/info reports
// token_management, and the page is gated on it; the endpoints answer 501 elsewhere.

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
