import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { fileURLToPath } from "node:url";
import { defineConfig, loadEnv } from "vite";

// The dev server proxies /v1 to the tower so the browser sees a single origin during
// development and CORS is not involved at all. In production the UI is served from
// its own origin, which is when the tower's cors_origins must list that origin.
export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, process.cwd(), "");
  const towerURL = env.MOLE_TOWER_URL || "http://127.0.0.1:8080";

  return {
    // The admin UI is served under /ui/ by the tower, so asset URLs must be
    // prefixed accordingly. index.html and the bundle reference /ui/assets/...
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
          // The tower's agent RPC endpoints are websockets; proxying them keeps the
          // whole API reachable through one origin even though the UI does not use them.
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
