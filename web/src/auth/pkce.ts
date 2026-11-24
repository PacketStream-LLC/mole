// OAuth2 Authorization Code + PKCE for a browser app.
//
// PKCE with no client secret is the correct flow here for the same reason it is in
// the Go client: this is a public client, and anything embedded in shipped code is
// readable by whoever receives it. There is deliberately no client_secret parameter
// anywhere in this file.
//
// Endpoints are discovered from the issuer's /.well-known/openid-configuration
// rather than hardcoded, so a deployment only has to supply an issuer and client id.

const VERIFIER_KEY = "mole.pkce.verifier";
const STATE_KEY = "mole.pkce.state";

export interface OIDCConfig {
  issuer: string;
  clientID: string;
  scopes?: string[];
}

interface Discovery {
  authorization_endpoint: string;
  token_endpoint: string;
}

export interface TokenResponse {
  access_token: string;
  expires_in?: number;
  refresh_token?: string;
}

interface TowerTokenResponse {
  token: string;
  expires_in?: number;
  refresh_token?: string;
}

function base64URL(bytes: Uint8Array): string {
  let binary = "";
  for (const byte of bytes) binary += String.fromCharCode(byte);
  return btoa(binary).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

function randomString(byteLength = 32): string {
  const bytes = new Uint8Array(byteLength);
  crypto.getRandomValues(bytes);
  return base64URL(bytes);
}

async function challengeFor(verifier: string): Promise<string> {
  const digest = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(verifier));
  return base64URL(new Uint8Array(digest));
}

async function discover(issuer: string): Promise<Discovery> {
  const url = `${issuer.replace(/\/+$/, "")}/.well-known/openid-configuration`;
  const resp = await fetch(url);
  if (!resp.ok) {
    throw new Error(`OIDC discovery failed for ${issuer}: status ${resp.status}`);
  }
  const doc = (await resp.json()) as Partial<Discovery>;
  if (!doc.authorization_endpoint || !doc.token_endpoint) {
    throw new Error(`OIDC discovery for ${issuer} is missing required endpoints`);
  }
  return doc as Discovery;
}

/** redirectURI is this app's callback, derived from where it is actually served.
 * The admin UI lives under /ui/, so the callback is /ui/auth/callback. This exact
 * URI must be registered on the OAuth2 client at the IdP. */
export function redirectURI(): string {
  return `${window.location.origin}/ui/auth/callback`;
}

/**
 * beginLogin redirects the browser to the authorization endpoint. The PKCE verifier
 * and an anti-CSRF state value are stored for the callback to consume.
 */
export async function beginLogin(cfg: OIDCConfig): Promise<void> {
  const { authorization_endpoint } = await discover(cfg.issuer);

  const verifier = randomString();
  const state = randomString(16);
  sessionStorage.setItem(VERIFIER_KEY, verifier);
  sessionStorage.setItem(STATE_KEY, state);

  const params = new URLSearchParams({
    response_type: "code",
    client_id: cfg.clientID,
    redirect_uri: redirectURI(),
    scope: (cfg.scopes ?? ["openid", "profile", "offline_access"]).join(" "),
    state,
    code_challenge: await challengeFor(verifier),
    code_challenge_method: "S256",
  });

  window.location.assign(`${authorization_endpoint}?${params.toString()}`);
}

/**
 * completeLogin exchanges the authorization code for tokens. It verifies the state
 * parameter first: without that check, an attacker could feed us their own code and
 * sign us in as them.
 *
 * When exchangeURL is provided the code is handed to the tower, which completes the
 * exchange server-side. That is the confidential-client path: the client secret
 * lives on the tower, not in this bundle. When it is null the browser exchanges the
 * code directly at the issuer, which is correct for a public (PKCE) client.
 */
export async function completeLogin(
  cfg: OIDCConfig,
  search: string,
  exchangeURL?: string | null,
): Promise<TokenResponse> {
  const params = new URLSearchParams(search);

  const error = params.get("error");
  if (error) {
    throw new Error(params.get("error_description") ?? `authorization failed: ${error}`);
  }

  const code = params.get("code");
  const state = params.get("state");
  const expectedState = sessionStorage.getItem(STATE_KEY);
  const verifier = sessionStorage.getItem(VERIFIER_KEY);

  // Single-use: clear before any early return so a replayed callback cannot reuse them.
  sessionStorage.removeItem(STATE_KEY);
  sessionStorage.removeItem(VERIFIER_KEY);

  if (!code) throw new Error("authorization response contained no code");
  if (!verifier) throw new Error("no PKCE verifier for this callback; restart sign-in");
  if (!state || !expectedState || state !== expectedState) {
    throw new Error("authorization state mismatch; restart sign-in");
  }

  if (exchangeURL) {
    return exchangeViaTower(exchangeURL, code, verifier);
  }

  const { token_endpoint } = await discover(cfg.issuer);
  const resp = await fetch(token_endpoint, {
    method: "POST",
    headers: { "Content-Type": "application/x-www-form-urlencoded" },
    body: new URLSearchParams({
      grant_type: "authorization_code",
      code,
      redirect_uri: redirectURI(),
      client_id: cfg.clientID,
      code_verifier: verifier,
    }),
  });
  if (!resp.ok) {
    throw new Error("The authorization service rejected the token exchange. Start a new sign-in and try again.");
  }
  return (await resp.json()) as TokenResponse;
}

// exchangeViaTower posts the authorization code to the tower's exchange endpoint. The
// PKCE verifier is still sent: a confidential client may also enforce PKCE, and a
// public one relies on it. The client secret, if any, is applied by the tower.
async function exchangeViaTower(
  exchangeURL: string,
  code: string,
  verifier: string,
): Promise<TokenResponse> {
  const resp = await fetch(exchangeURL, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({
      code,
      redirect_uri: redirectURI(),
      verifier,
    }),
  });
  if (!resp.ok) {
    throw new Error("The authorization service rejected the token exchange. Start a new sign-in and try again.");
  }
  const tokens = (await resp.json()) as TowerTokenResponse;
  if (!tokens.token) {
    throw new Error("The tower returned no access token. Start a new sign-in and try again.");
  }
  return {
    access_token: tokens.token,
    expires_in: tokens.expires_in,
    refresh_token: tokens.refresh_token,
  };
}
