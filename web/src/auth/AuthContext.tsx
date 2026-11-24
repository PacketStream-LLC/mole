import {
  createContext,
  useCallback,
  useContext,
  useMemo,
  useState,
  type ReactNode,
} from "react";

import { useAuthMethods } from "../api/hooks";
import { api } from "../api/client";
import {
  oidcConfigFrom,
  providerRequestInputsFrom,
  tokenExchangeURL,
  type OIDCConfig,
  type ProviderRequestInput,
} from "../config";
import {
  clearCredentials,
  getCredentials,
  setCredentials,
  setScopeHeaders,
  type Credentials,
} from "./credentials";
import { beginLogin, type TokenResponse } from "./pkce";

interface AuthState {
  signedIn: boolean;
  providerInputs: ProviderRequestInput[];
  providerValues: Record<string, string>;
  oidcEnabled: boolean;
  /** oidc is the resolved OAuth2 config, or null in token mode. The callback page
   *  needs it to complete the exchange with the same issuer that began it. */
  oidc: OIDCConfig | null;
  /** tokenExchangeURL is the tower endpoint the callback posts its code to when the
   *  tower exchanges server-side (confidential client), or null to exchange at the
   *  issuer directly. */
  tokenExchangeURL: string | null;
  signInWithOIDC: () => Promise<void>;
  finishOIDCSignIn: (tokens: TokenResponse) => void;
  /** signInWithToken supports standalone towers that authenticate a plain token. */
  signInWithToken: (token: string) => void;
  /**
   * signInWithPassword exchanges a username and password for a session token. Only
   * a tower whose provider owns its accounts accepts this; others answer 501, which
   * is what the sign-in page uses to decide whether to offer the form.
   */
  signInWithPassword: (username: string, password: string) => Promise<void>;
  setProviderValues: (values: Record<string, string>) => void;
  signOut: () => void;
  /** signOutRejected ends the session because the tower refused the credential. */
  signOutRejected: () => void;
  /**
   * rejected is true when the last session ended because the tower refused the
   * credential rather than because the operator signed out. The sign-in page says so,
   * since an unexplained bounce back to sign-in looks like the form did nothing.
   */
  rejected: boolean;
  clearRejected: () => void;
}

const AuthContext = createContext<AuthState | null>(null);

// A pasted tower token has no expiry we can read, so it is treated as valid for the
// session. The tower remains the authority: if the token is revoked, requests start
// failing with 401 and the UI returns to sign-in.
const TOKEN_SESSION_MS = 12 * 60 * 60 * 1000;

export function AuthProvider({ children }: { children: ReactNode }) {
  const [creds, setCredsState] = useState<Credentials | null>(() => getCredentials());
  const [rejected, setRejected] = useState(false);

  // The deployment's auth shape comes from the tower at runtime, not from this
  // bundle: the same UI serves a token-only local tower and an OIDC-backed vendor
  // tower. useAuthMethods caches with staleTime Infinity, so this is one request.
  const methods = useAuthMethods();
  const methodsData = methods.data;
  const oidc = useMemo(() => oidcConfigFrom(methodsData), [methodsData]);
  const exchangeURL = useMemo(() => tokenExchangeURL(methodsData), [methodsData]);
  const providerInputs = useMemo(() => providerRequestInputsFrom(methodsData), [methodsData]);
  const providerValues = creds?.scopeHeaders ?? {};

  // The browser drives its own public-client PKCE login against the tower's issuer.
  // The SSO button shows whenever the tower advertises an OAuth2 client.
  const oidcEnabled = oidc !== null;

  const signInWithOIDC = useCallback(async () => {
    if (!oidc) throw new Error("this tower does not offer OAuth2 sign-in");
    await beginLogin(oidc);
  }, [oidc]);

  const finishOIDCSignIn = useCallback((tokens: TokenResponse) => {
    const next: Credentials = {
      accessToken: tokens.access_token,
      expiresAt: Date.now() + (tokens.expires_in ?? 300) * 1000,
      refreshToken: tokens.refresh_token,
      scopeHeaders: creds?.scopeHeaders,
    };
    setCredentials(next);
    setCredsState(next);
  }, [creds]);

  const signInWithToken = useCallback((token: string) => {
    const next: Credentials = {
      accessToken: token.trim(),
      expiresAt: Date.now() + TOKEN_SESSION_MS,
      scopeHeaders: creds?.scopeHeaders,
    };
    setCredentials(next);
    setCredsState(next);
  }, [creds]);

  const signInWithPassword = useCallback(
    async (username: string, password: string) => {
      const res = await api.POST("/v1/auth/signin", { body: { username, password } });
      // The tower reports every credential failure identically, so this message must
      // not try to distinguish a bad password from an unknown user.
      if (res.error !== undefined || res.data === undefined) {
        throw new Error(
          res.response.status === 401
            ? "Incorrect username or password."
            : `Sign-in failed with status ${res.response.status}.`,
        );
      }
      // expires_in is the tower's own session TTL, so the client expires in step with
      // it rather than guessing.
      const next: Credentials = {
        accessToken: res.data.token,
        expiresAt: Date.now() + res.data.expires_in * 1000,
        scopeHeaders: creds?.scopeHeaders,
      };
      setCredentials(next);
      setCredsState(next);
    },
    [creds],
  );

  const setProviderValues = useCallback(
    (values: Record<string, string>) => {
      const headers = Object.fromEntries(
        providerInputs
          .map((input) => [input.header, values[input.header]?.trim() ?? ""] as const)
          .filter(([, value]) => value !== ""),
      );
      setScopeHeaders(headers);
      setCredsState(getCredentials());
    },
    [providerInputs],
  );

  const signOut = useCallback(() => {
    clearCredentials();
    setCredsState(null);
    setRejected(false);
  }, []);

  // Distinguished from signOut so the sign-in page can explain why it is showing.
  const signOutRejected = useCallback(() => {
    clearCredentials();
    setCredsState(null);
    setRejected(true);
  }, []);

  const clearRejected = useCallback(() => setRejected(false), []);

  const value = useMemo<AuthState>(
    () => ({
      signedIn: creds !== null,
      providerInputs,
      providerValues,
      oidcEnabled,
      oidc,
      tokenExchangeURL: exchangeURL,
      signInWithOIDC,
      finishOIDCSignIn,
      signInWithToken,
      signInWithPassword,
      setProviderValues,
      signOut,
      signOutRejected,
      rejected,
      clearRejected,
    }),
    [
      creds,
      providerInputs,
      providerValues,
      oidcEnabled,
      oidc,
      exchangeURL,
      signInWithOIDC,
      finishOIDCSignIn,
      signInWithToken,
      signInWithPassword,
      setProviderValues,
      signOut,
      signOutRejected,
      rejected,
      clearRejected,
    ],
  );

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth(): AuthState {
  const ctx = useContext(AuthContext);
  if (!ctx) throw new Error("useAuth must be used inside an AuthProvider");
  return ctx;
}
