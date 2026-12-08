// The tower reports how callers authenticate at runtime via /v1/auth/methods, so one
// bundle serves every deployment with no build-time auth configuration.

import type { components } from "./api/schema";

export type AuthMethod = components["schemas"]["AuthMethod"];
export type AuthMethodsResponse = components["schemas"]["AuthMethodsResponse"];

export interface OIDCConfig {
  issuer: string;
  clientID: string;
  scopes: string[];
}

export interface ProviderRequestInput {
  header: string;
  label: string;
  placeholder: string;
  description: string;
  emptyLabel: string;
  required: boolean;
}

// towerBaseURL is where API calls go. Empty means the same origin (the embedded UI); a
// separately hosted build sets VITE_TOWER_URL at build time.
export const towerBaseURL: string = import.meta.env.VITE_TOWER_URL ?? "";

const DEFAULT_SCOPES = ["openid", "profile", "offline_access"];

function methodsOf(res: AuthMethodsResponse | undefined): AuthMethod[] {
  return res?.methods ?? [];
}

/** hasPassword reports whether the tower accepts username/password sign-in. */
export function hasPassword(res: AuthMethodsResponse | undefined): boolean {
  return methodsOf(res).some((m) => m.kind === "password");
}

/**
 * oidcConfigFrom returns the OAuth2 sign-in configuration this tower advertises,
 * or null when it offers none. A null result is what puts the UI in token mode.
 */
export function oidcConfigFrom(res: AuthMethodsResponse | undefined): OIDCConfig | null {
  const m = methodsOf(res).find((x) => x.kind === "oauth2");
  if (!m || !m.issuer || !m.client_id) return null;
  const scopes = m.scopes && m.scopes.length > 0 ? m.scopes : DEFAULT_SCOPES;
  return { issuer: m.issuer, clientID: m.client_id, scopes };
}

/**
 * providerRequestInputsFrom returns the extra request headers (e.g. a scope) this
 * tower's auth methods ask the operator to supply.
 */
export function providerRequestInputsFrom(
  res: AuthMethodsResponse | undefined,
): ProviderRequestInput[] {
  return methodsOf(res).flatMap((method) =>
    (method.request_inputs ?? [])
      .filter((input) => input.header && input.label)
      .map((input) => ({
        header: input.header,
        label: input.label,
        placeholder: input.placeholder ?? input.label,
        description: input.description ?? "",
        emptyLabel: input.empty_label ?? `Configure ${input.label.toLowerCase()}`,
        required: input.required ?? false,
      })),
  );
}

/**
 * tokenExchangeURL returns the absolute URL the browser posts its authorization code to
 * for a server-side exchange, or null when the tower does not offer one. A confidential
 * client requires it, since the browser cannot hold the secret.
 */
export function tokenExchangeURL(res: AuthMethodsResponse | undefined): string | null {
  const path = res?.token_exchange_path;
  if (!path) return null;
  return `${towerBaseURL}${path}`;
}
