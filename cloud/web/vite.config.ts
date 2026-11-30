/// <reference types="vitest/config" />
import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import { VitePWA } from "vite-plugin-pwa";

// De API draait lokaal op :8080 (cloud/api, make run). In dev stuurt Vite /v1 door,
// zodat de browser geen CORS nodig heeft. In productie zet je VITE_API_BASE.
const apiTarget = process.env.VITE_API_PROXY ?? "http://localhost:8080";

export default defineConfig({
  plugins: [
    react(),
    VitePWA({
      registerType: "autoUpdate",
      includeAssets: ["icon.svg"],
      manifest: {
        name: "Slingbag voor zorgteams",
        short_name: "Slingbag",
        description: "Activiteiten, cliënten en slingbags beheren voor je zorgorganisatie.",
        lang: "nl",
        start_url: "/",
        display: "standalone",
        background_color: "#f6f4ef",
        theme_color: "#2f5d50",
        icons: [{ src: "icon.svg", sizes: "any", type: "image/svg+xml", purpose: "any maskable" }],
      },
      workbox: {
        // API-verzoeken nooit uit de cache: altijd actuele gegevens.
        navigateFallbackDenylist: [/^\/v1\//],
        runtimeCaching: [],
      },
    }),
  ],
  server: {
    port: 5173,
    proxy: { "/v1": { target: apiTarget, changeOrigin: true, ws: true } },
  },
  test: {
    environment: "jsdom",
    setupFiles: ["./src/test/setup.ts"],
    css: false,
  },
});
