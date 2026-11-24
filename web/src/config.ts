// Deployment configuration for the admin UI.
//
// The tower reports how it expects callers to authenticate at runtime, via
// /v1/auth/methods: the provider name, whether OAuth2 is available and with which
// issuer/client/scopes, and whether a scope header is required. The UI reads that
// response rather than values baked into this bundle, so one image serves every
// deployment -- a local tower in token mode and a vendor tower behind an OIDC
// issuer -- with no build-time configuration and no rebuild to change it.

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

// towerBaseURL is where API calls go. Empty means the same origin, which is the
// embedded-UI case; a separately hosted build sets it at build time. It is the one
// thing that is genuinely a property of where the bundle runs, not of the tower's
// auth config.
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
 * scopeSelectorFrom returns the scope header this deployment requires, or null when
 * the tower scopes by the caller's identity alone. The label defaults to "Scope" so
 * the UI always has something to show.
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
 * tokenExchangeURL returns the absolute URL the browser posts its authorization code
 * to for the tower to exchange server-side, or null when the tower does not offer it.
 * It is required for a confidential client (the browser cannot hold the secret) and
 * optional for a public one, where the browser can exchange the code itself.
 */
export function tokenExchangeURL(res: AuthMethodsResponse | undefined): string | null {
  const path = res?.token_exchange_path;
  if (!path) return null;
  return `${towerBaseURL}${path}`;
}
