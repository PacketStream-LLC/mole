import { useQueryClient } from "@tanstack/react-query";
import { useEffect } from "react";
import { Navigate, Outlet, Route, Routes } from "react-router-dom";

import { UnauthorizedError } from "./api/client";
import { useAuth } from "./auth/AuthContext";
import { AppSidebar } from "./components/app-sidebar";
import { SiteHeader } from "./components/site-header";
import { SidebarInset, SidebarProvider } from "./components/ui/sidebar";
import { sidebarOpenDefault } from "./lib/sidebar-state";
import { CallbackPage } from "./pages/CallbackPage";
import { ClientDetailPage } from "./pages/ClientDetailPage";
import { ClientsPage } from "./pages/ClientsPage";
import { OverviewPage } from "./pages/OverviewPage";
import { ServersPage } from "./pages/ServersPage";
import { SignInPage } from "./pages/SignInPage";
import { TunnelDetailPage } from "./pages/TunnelDetailPage";
import { TunnelsPage } from "./pages/TunnelsPage";
import { TokensPage } from "./pages/TokensPage";
import { UsersPage } from "./pages/UsersPage";


export function App() {
  const { signedIn } = useAuth();
  useSignOutWhenRejected();

  return (
    <Routes>
      <Route path="/auth/callback" element={<CallbackPage />} />
      {!signedIn ? (
        <>
          <Route path="/signin" element={<SignInPage />} />
          <Route path="*" element={<Navigate to="/signin" replace />} />
        </>
      ) : (
        <Route element={<Shell />}>
          <Route path="/" element={<OverviewPage />} />
          <Route path="/tunnels" element={<TunnelsPage />} />
          <Route path="/tunnels/:id" element={<TunnelDetailPage />} />
          <Route path="/clients" element={<ClientsPage />} />
          <Route path="/clients/:id" element={<ClientDetailPage />} />
          <Route path="/servers" element={<ServersPage />} />
          {/* Registered unconditionally so a deep link explains itself; the page
              reports why it is unavailable rather than redirecting silently. */}
          <Route path="/users" element={<UsersPage />} />
          <Route path="/tokens" element={<TokensPage />} />
          <Route path="*" element={<Navigate to="/" replace />} />
        </Route>
      )}
    </Routes>
  );
}

/**
 * useSignOutWhenRejected returns to sign-in when the tower rejects our credential.
 *
 * A pasted token is not validated at sign-in -- nothing to validate it against until
 * a request is made -- so a mistyped or revoked one is stored and only fails later.
 * Without this, every page renders "unauthorized" alerts and the console looks broken
 * rather than unauthenticated, with no route back except a manual sign out.
 */
function useSignOutWhenRejected() {
  const { signedIn, signOutRejected } = useAuth();
  const queryClient = useQueryClient();

  useEffect(() => {
    if (!signedIn) return;
    const cache = queryClient.getQueryCache();
    const stop = cache.subscribe((event) => {
      if (event.query.state.error instanceof UnauthorizedError) {
        // Drop the rejected credential and clear the failures it caused, so the
        // sign-in page is not rendered behind stale errors.
        signOutRejected();
        queryClient.clear();
      }
    });
    return stop;
  }, [signedIn, signOutRejected, queryClient]);
}

/**
 * Shell is the persistent frame: a collapsible sidebar, a header naming the current
 * page, and the routed page itself.
 *
 * The sidebar collapses to icons rather than sliding away entirely, so the nav counts
 * that say something needs attention stay on screen at narrow widths.
 */
function Shell() {
  return (
    <SidebarProvider
      defaultOpen={sidebarOpenDefault()}
      style={
        {
          "--sidebar-width": "15rem",
          "--header-height": "3.5rem",
        } as React.CSSProperties
      }
    >
      <AppSidebar />
      <SidebarInset>
        <SiteHeader />
        <div className="@container/main flex flex-1 flex-col">
          <Outlet />
        </div>
      </SidebarInset>
    </SidebarProvider>
  );
}

