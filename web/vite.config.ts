import { defineConfig, type ProxyOptions } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

/**
 * Local engine for dev/preview. The trust secret arrives through the
 * environment (HANGAR_TRUST) — never through this file.
 */
const engine = process.env.HANGAR_DEV_ENGINE || "http://127.0.0.1:8099";

type ProxyInstance = Parameters<NonNullable<ProxyOptions["configure"]>>[0];

function engineProxy(): Record<string, ProxyOptions> {
  const inject = (proxy: ProxyInstance) => {
    proxy.on("proxyReq", (proxyReq) => {
      if (process.env.HANGAR_TRUST) proxyReq.setHeader("X-Hangar-Trust", process.env.HANGAR_TRUST);
    });
  };
  return {
    "/api": { target: engine, changeOrigin: true, configure: inject },
    "/v1": { target: engine, changeOrigin: true },
    "/health": { target: engine, changeOrigin: true },
  };
}

export default defineConfig({
  plugins: [react(), tailwindcss()],
  server: {
    proxy: engineProxy(),
  },
  preview: {
    // Pre-deploy verification: `npm run preview` serves the built SPA and
    // forwards API traffic to the engine, cookies included.
    proxy: engineProxy(),
  },
});
