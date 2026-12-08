// Tokens are held in memory and mirrored to sessionStorage so a reload keeps the session.
// sessionStorage, not localStorage, so the credential dies with the tab. XSS can still
// read it; the mitigations are the CSP and short token lifetimes.

const STORAGE_KEY = "mole.credentials";

export interface Credentials {
  /** accessToken is a token-mode credential (pasted token, password, or OIDC). */
  accessToken?: string;
  /** Epoch milliseconds after which the credential is no longer valid. */
  expiresAt: number;
  refreshToken?: string;
  /**
   * scopeHeaders are extra request headers this deployment requires, e.g. a project id
   * for a project-scoped tower. The shared client attaches them without interpreting them.
   */
  scopeHeaders?: Record<string, string>;
}

let current: Credentials | null = null;
let loaded = false;

function load(): Credentials | null {
  if (loaded) return current;
  loaded = true;
  try {
    const raw = sessionStorage.getItem(STORAGE_KEY);
    if (raw) current = JSON.parse(raw) as Credentials;
  } catch {
    // Corrupt or unreadable storage is treated as "not signed in".
    current = null;
  }
  return current;
}

/** getCredentials returns the stored credentials, or null when signed out. */
export function getCredentials(): Credentials | null {
  const creds = load();
  if (!creds) return null;
  // Expired credentials would produce 401s instead of a clean redirect to sign-in.
  if (creds.expiresAt <= Date.now()) {
    clearCredentials();
    return null;
  }
  return creds;
}

export function setCredentials(creds: Credentials): void {
  current = creds;
  loaded = true;
  try {
    sessionStorage.setItem(STORAGE_KEY, JSON.stringify(creds));
  } catch {
    // Storage may be unavailable (private mode, quota). The in-memory copy still
    // works for this page view.
  }
}

export function clearCredentials(): void {
  current = null;
  loaded = true;
  try {
    sessionStorage.removeItem(STORAGE_KEY);
  } catch {
    // Nothing actionable.
  }
}

/** setScopeHeaders updates the deployment-specific headers on stored credentials. */
export function setScopeHeaders(headers: Record<string, string>): void {
  const creds = getCredentials();
  if (!creds) return;
  setCredentials({ ...creds, scopeHeaders: headers });
}
