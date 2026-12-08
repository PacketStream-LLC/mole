import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { fileURLToPath } from "node:url";
import { defineConfig, loadEnv } from "vite";

// The dev server proxies /v1 to the tower so the browser sees one origin and CORS is not
// involved. A UI served from its own origin needs the tower's cors_origins to list it.
export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, process.cwd(), "");
  const towerURL = env.MOLE_TOWER_URL || "http://127.0.0.1:8080";

  return {
    // The tower serves the admin UI under /ui/, so asset URLs carry that prefix.
    base: "/ui/",
    plugins: [react(), tailwindcss()],
    resolve: {
      alias: {
        "@": fileURLToPath(new URL("./src", import.meta.url)),
      },
    },
    server: {
      port: 5173,
      proxy: {
        "/v1": {
          target: towerURL,
          changeOrigin: true,
          // The tower's agent RPC endpoints are websockets.
          ws: true,
        },
      },
    },
    build: {
      outDir: "dist",
      sourcemap: true,
    },
  };
});
