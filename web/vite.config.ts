import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

export default defineConfig({
  plugins: [react(), tailwindcss()],
  server: {
    proxy: {
      // Dev only: the SPA runs on :5173 and talks to the isolated local engine on :8099.
      "/api": "http://127.0.0.1:8099",
      "/v1": "http://127.0.0.1:8099",
      "/health": "http://127.0.0.1:8099",
    },
  },
  preview: {
    // Pre-deploy verification: `npm run preview` serves the built SPA and
    // forwards API traffic to the engine, cookies included.
    proxy: {
      "/api": "http://127.0.0.1:8099",
      "/v1": "http://127.0.0.1:8099",
      "/health": "http://127.0.0.1:8099",
    },
  },
});
