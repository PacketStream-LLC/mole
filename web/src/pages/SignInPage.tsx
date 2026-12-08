import { TriangleAlertIcon } from "lucide-react";
import { useState } from "react";

import { useAuthMethods } from "@/api/hooks";
import { useAuth } from "@/auth/AuthContext";
import { hasPassword } from "@/config";
import { Alert, AlertDescription, AlertTitle } from "@/components/reui/alert";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import {
  Field,
  FieldDescription,
  FieldGroup,
  FieldLabel,
  FieldSeparator,
} from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Spinner } from "@/components/ui/spinner";

// SignInPage offers the sign-ins this tower reports on /v1/auth/methods: username and
// password when it owns its accounts, OAuth2 when it advertises a client, and a pasted
// token as the fallback for agents and break-glass access.
export function SignInPage() {
  const {
    oidcEnabled,
    signInWithOIDC,
    signInWithToken,
    signInWithPassword,
    rejected,
    clearRejected,
  } = useAuth();
  const methods = useAuthMethods();

  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [token, setToken] = useState("");
  const [showToken, setShowToken] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const passwordEnabled = hasPassword(methods.data);

  async function onOIDC() {
    setError(null);
    clearRejected();
    try {
      await signInWithOIDC();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }

  async function onPassword(e: React.FormEvent) {
    e.preventDefault();
    setError(null);
    clearRejected();
    setBusy(true);
    try {
      await signInWithPassword(username.trim(), password);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="bg-muted/40 flex min-h-svh items-center justify-center p-4">
      <div className="flex w-full max-w-sm flex-col gap-6">
        <div className="flex items-center gap-3">
          <span
            className="bg-primary text-primary-foreground flex size-9 items-center justify-center rounded-lg font-semibold"
            aria-hidden
          >
            m
          </span>
          <div className="flex flex-col">
            <span className="font-semibold">mole tower</span>
            <span className="text-muted-foreground text-xs">{window.location.host}</span>
          </div>
        </div>

        <Card>
          <CardHeader>
            <CardTitle>Sign in</CardTitle>
            <CardDescription>
              This console manages the tunnels, clients, and servers on this tower.
            </CardDescription>
          </CardHeader>
          <CardContent>
            <FieldGroup>
              {error && (
                <Alert variant="destructive">
                  <TriangleAlertIcon />
                  <AlertTitle>Sign-in failed</AlertTitle>
                  <AlertDescription>{error}</AlertDescription>
                </Alert>
              )}

              {/* A token is only tested when a request uses it, so a bad one lands here
                  afterwards. */}
              {!error && rejected && (
                <Alert variant="destructive">
                  <TriangleAlertIcon />
                  <AlertTitle>The tower rejected that credential</AlertTitle>
                  <AlertDescription>
                    It may be mistyped, revoked, or expired.
                  </AlertDescription>
                </Alert>
              )}

              {passwordEnabled && (
                <form onSubmit={onPassword}>
                  <FieldGroup>
                    <Field>
                      <FieldLabel htmlFor="username">Username</FieldLabel>
                      <Input
                        id="username"
                        value={username}
                        onChange={(e) => setUsername(e.target.value)}
                        autoComplete="username"
                        spellCheck={false}
                      />
                    </Field>
                    <Field>
                      <FieldLabel htmlFor="password">Password</FieldLabel>
                      <Input
                        id="password"
                        type="password"
                        value={password}
                        onChange={(e) => setPassword(e.target.value)}
                        autoComplete="current-password"
                      />
                    </Field>
                    <Button type="submit" disabled={busy || !username.trim() || !password}>
                      {busy && <Spinner data-icon="inline-start" />}
                      {busy ? "Signing in…" : "Sign in"}
                    </Button>
                  </FieldGroup>
                </form>
              )}

              {oidcEnabled && passwordEnabled && <FieldSeparator>or</FieldSeparator>}

              {oidcEnabled && (
                <Button
                  type="button"
                  variant={passwordEnabled ? "outline" : "default"}
                  onClick={onOIDC}
                >
                  Sign in with SSO
                </Button>
              )}

              {/* The token is the break-glass path, so it stays collapsed until asked for. */}
              {showToken ? (
                <>
                  <FieldSeparator>tower token</FieldSeparator>
                  <form
                    onSubmit={(e) => {
                      e.preventDefault();
                      if (!token.trim()) return;
                      clearRejected();
                      signInWithToken(token);
                    }}
                  >
                    <FieldGroup>
                      <Field>
                        <FieldLabel htmlFor="token">Token</FieldLabel>
                        <Input
                          id="token"
                          type="password"
                          value={token}
                          onChange={(e) => setToken(e.target.value)}
                          placeholder="paste a token issued by the tower"
                          autoComplete="off"
                          spellCheck={false}
                          autoFocus
                        />
                        <FieldDescription>
                          Used by agents and for break-glass access when a provider is
                          unavailable.
                        </FieldDescription>
                      </Field>
                      <Button type="submit" variant="outline" disabled={!token.trim()}>
                        Continue with token
                      </Button>
                    </FieldGroup>
                  </form>
                </>
              ) : (
                <>
                  {(passwordEnabled || oidcEnabled) && <FieldSeparator>or</FieldSeparator>}
                  <Button
                    type="button"
                    variant={passwordEnabled || oidcEnabled ? "ghost" : "default"}
                    onClick={() => setShowToken(true)}
                  >
                    Use a tower token
                  </Button>
                </>
              )}
            </FieldGroup>
          </CardContent>
        </Card>
      </div>
    </div>
  );
}
