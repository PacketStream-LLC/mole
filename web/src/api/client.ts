import createClient, { type Middleware } from "openapi-fetch";

import type { paths } from "./schema";
import { getCredentials } from "../auth/credentials";

// baseUrl is empty in development so requests go to the Vite dev server, which
// proxies /v1 to the tower on the same origin (no CORS involved). A production
// build reads the tower URL from the environment at build time and then does need
// the tower's cors_origins to list this app's origin.
const baseUrl = import.meta.env.VITE_TOWER_URL ?? "";

// authMiddleware is the browser counterpart of the Go AuthorizeHook seam: it
// attaches whatever this deployment requires to every request. Core knows about a
// bearer token; a vendor deployment layers additional values on top (see
// scopeHeaders), which keeps deployment-specific concepts out of the shared client.
const authMiddleware: Middleware = {
  async onRequest({ request }) {
    const creds = getCredentials();
    if (!creds) return request;

    // The access token is attached as a bearer header, plus any deployment-specific
    // scope headers (e.g. a project id).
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

// UnauthorizedError signals that the tower rejected our credentials, so the UI
// should send the user back to sign-in rather than showing a generic failure.
export class UnauthorizedError extends Error {
  constructor() {
    super("unauthorized");
    this.name = "UnauthorizedError";
  }
}

// unwrap turns an openapi-fetch result into data or a thrown error. It exists so
// callers (and react-query) deal in values and exceptions rather than in a
// two-field result object at every call site.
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
