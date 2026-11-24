import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { BrowserRouter } from "react-router-dom";

import { App } from "./App";
import { UnauthorizedError } from "./api/client";
import { AuthProvider } from "./auth/AuthContext";
import { TooltipProvider } from "./components/ui/tooltip";
import { followSystemColorScheme } from "./lib/color-scheme";
import "./index.css";

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      // Retrying a 401 is pointless: the credential is wrong, not the network.
      retry: (failureCount, error) =>
        !(error instanceof UnauthorizedError) && failureCount < 2,
      staleTime: 5_000,
      refetchOnWindowFocus: false,
    },
  },
});

const rootElement = document.getElementById("root");
if (!rootElement) throw new Error("index.html is missing #root");

followSystemColorScheme();

createRoot(rootElement).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <BrowserRouter basename="/ui">
        <AuthProvider>
          <TooltipProvider delayDuration={300}>
            <App />
          </TooltipProvider>
        </AuthProvider>
      </BrowserRouter>
    </QueryClientProvider>
  </StrictMode>,
);
