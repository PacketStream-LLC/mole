import { TriangleAlertIcon } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { useNavigate } from "react-router-dom";

import { useAuth } from "@/auth/AuthContext";
import { completeLogin } from "@/auth/pkce";
import { Alert, AlertDescription, AlertTitle } from "@/components/reui/alert";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Spinner } from "@/components/ui/spinner";

// CallbackPage completes the PKCE exchange and then leaves the callback URL behind.
// The authorization code is single-use, so the exchange must run exactly once --
// hence the ref guard, which matters under StrictMode's double-invoked effects.
export function CallbackPage() {
  const navigate = useNavigate();
  const { finishOIDCSignIn, oidc, signInWithOIDC, tokenExchangeURL } = useAuth();
  const [error, setError] = useState<string | null>(null);
  const started = useRef(false);

  useEffect(() => {
    // The OIDC config is fetched from the tower at runtime, so it may not be ready
    // on the first render. Wait for it: the same issuer that began the flow must
    // complete it, and the authorization code is single-use.
    if (!oidc || started.current) return;
    started.current = true;

    completeLogin(oidc, window.location.search, tokenExchangeURL)
      .then((tokens) => {
        finishOIDCSignIn(tokens);
        // replace: the callback URL holds a spent code and should not be revisited.
        navigate("/clients", { replace: true });
      })
      .catch((err: unknown) => {
        setError(err instanceof Error ? err.message : String(err));
      });
  }, [finishOIDCSignIn, navigate, oidc, tokenExchangeURL]);

  if (error) {
    return (
      <Frame>
        <CardHeader>
          <CardTitle>Sign-in failed</CardTitle>
        </CardHeader>
        <CardContent className="flex flex-col gap-4">
          <Alert variant="destructive">
            <TriangleAlertIcon />
            <AlertTitle>We couldn't finish signing you in</AlertTitle>
            <AlertDescription>{error}</AlertDescription>
          </Alert>
          <Button onClick={signInWithOIDC}>Start a new sign-in</Button>
        </CardContent>
      </Frame>
    );
  }

  return (
    <Frame>
      <CardContent className="text-muted-foreground flex items-center gap-3 py-8 text-sm">
        <Spinner />
        Completing sign-in…
      </CardContent>
    </Frame>
  );
}

function Frame({ children }: { children: React.ReactNode }) {
  return (
    <div className="bg-muted/40 flex min-h-svh items-center justify-center p-4">
      <Card className="w-full max-w-sm">{children}</Card>
    </div>
  );
}
