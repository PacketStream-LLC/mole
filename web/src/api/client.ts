import createClient, { type Middleware } from "openapi-fetch";

import type { paths } from "./schema";
import { getCredentials } from "../auth/credentials";

// Empty in development, where the Vite dev server proxies /v1 to the tower on the same
// origin. A build with VITE_TOWER_URL set needs the tower's cors_origins to list this
// app's origin.
const baseUrl = import.meta.env.VITE_TOWER_URL ?? "";

// authMiddleware attaches the bearer token and any deployment-specific scope headers to
// every request, like the Go AuthorizeHook.
const authMiddleware: Middleware = {
  async onRequest({ request }) {
    const creds = getCredentials();
    if (!creds) return request;

    if (creds.accessToken) {
      request.headers.set("Authorization", `Bearer ${creds.accessToken}`);
    }
    for (const [key, value] of Object.entries(creds.scopeHeaders ?? {})) {
      request.headers.set(key, value);
    }
    return request;
  },
};

export const api = createClient<paths>({ baseUrl });
api.use(authMiddleware);

// UnauthorizedError means the tower rejected the credentials, so the UI returns to sign-in.
export class UnauthorizedError extends Error {
  constructor() {
    super("unauthorized");
    this.name = "UnauthorizedError";
  }
}

// unwrap turns an openapi-fetch result into data or a thrown error, so callers and
// react-query deal in values and exceptions.
export function unwrap<T>(result: {
  data?: T;
  error?: unknown;
  response: Response;
}): T {
  if (result.response.status === 401) throw new UnauthorizedError();
  if (result.error !== undefined) {
    const detail =
      typeof result.error === "object" && result.error !== null && "detail" in result.error
        ? String((result.error as { detail: unknown }).detail)
        : `request failed with status ${result.response.status}`;
    throw new Error(detail);
  }
  if (result.data === undefined) {
    // A 204 has no body; callers that expect nothing use unwrapEmpty instead.
    throw new Error("response contained no data");
  }
  return result.data;
}

// unwrapEmpty validates a no-content response (e.g. DELETE returning 204).
export function unwrapEmpty(result: { error?: unknown; response: Response }): void {
  if (result.response.status === 401) throw new UnauthorizedError();
  if (!result.response.ok) {
    throw new Error(`request failed with status ${result.response.status}`);
  }
}
