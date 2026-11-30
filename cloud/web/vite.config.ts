/// <reference types="vitest/config" />
import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import { VitePWA } from "vite-plugin-pwa";

// De API draait lokaal op :8080 (cloud/api, make run). In dev stuurt Vite /v1 door,
// zodat de browser geen CORS nodig heeft. In productie zet je VITE_API_BASE.
const apiTarget = process.env.VITE_API_PROXY ?? "http://localhost:8080";

// Code van de nep-API (src/mocks en MSW) komt in chunks met het voorvoegsel "mock-". De echte
// app laadt die nooit, dus ze gaan alleen in de PWA-precache bij de demobouw (--mode demo).
const isMockModule = (id: string) => id.includes("/src/mocks/") || id.includes("/node_modules/msw/");

export default defineConfig(({ mode }) => ({
  build: {
    rollupOptions: {
      output: {
        chunkFileNames: (chunk: { moduleIds: string[]; facadeModuleId: string | null }) =>
          (chunk.facadeModuleId && isMockModule(chunk.facadeModuleId)) ||
          (chunk.moduleIds.length > 0 && chunk.moduleIds.every(isMockModule))
            ? "assets/mock-[name]-[hash].js"
            : "assets/[name]-[hash].js",
      },
    },
  },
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
        globIgnores: mode === "demo" ? [] : ["**/assets/mock-*.js", "mockServiceWorker.js"],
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
}));
