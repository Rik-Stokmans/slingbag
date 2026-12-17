/// <reference types="vitest/config" />
import { rm } from "node:fs/promises";
import { resolve } from "node:path";
import { defineConfig, type Plugin } from "vite";
import react from "@vitejs/plugin-react";
import { VitePWA } from "vite-plugin-pwa";

// De API draait lokaal op :8080 (cloud/api, make run). In dev stuurt Vite /v1 door,
// zodat de browser geen CORS nodig heeft. In productie zet je VITE_API_BASE.
const apiTarget = process.env.VITE_API_PROXY ?? "http://localhost:8080";

// Code van de nep-API (src/mocks en MSW) komt in chunks met het voorvoegsel "mock-". In de
// productiebouw laat Vite die code helemaal weg (main.tsx kijkt rechtstreeks naar VITE_API_MODE); voor
// het geval er toch iets doorheen glipt, gaan mock-chunks en de MSW-worker nooit in de PWA-precache.
// Alleen de demobouw (--mode demo) gebruikt ze. scripts/controleer-productiebouw.mjs controleert dit.
const isMockModule = (id: string) => id.includes("/src/mocks/") || id.includes("/node_modules/msw/");

/** Bestanden en chunks van de nep-API die nooit in de precache van de echte app mogen. */
export const mockGlobIgnores = ["**/assets/mock-*.js", "**/mockServiceWorker.js"];

/** Haalt de service worker van MSW (uit public/) weg uit de productiebouw; alleen de demo heeft hem nodig. */
function zonderMswWorker(mode: string): Plugin {
  let outDir = "dist";
  return {
    name: "slingbag:zonder-msw-worker",
    apply: "build",
    configResolved(config) {
      outDir = resolve(config.root, config.build.outDir);
    },
    async writeBundle() {
      if (mode === "demo") return;
      await rm(resolve(outDir, "mockServiceWorker.js"), { force: true });
    },
  };
}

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
    zonderMswWorker(mode),
    VitePWA({
      registerType: "autoUpdate",
      includeAssets: ["icon.svg", "favicon-32.png", "apple-touch-icon.png"],
      manifest: {
        name: "Slingbag voor zorgteams",
        short_name: "Slingbag",
        description: "Activiteiten, cliënten en slingbags beheren voor je zorgorganisatie.",
        lang: "nl",
        start_url: "/",
        display: "standalone",
        background_color: "#f5f6f8",
        theme_color: "#0e1726",
        icons: [
          { src: "icon.svg", sizes: "any", type: "image/svg+xml", purpose: "any" },
          { src: "icon-192.png", sizes: "192x192", type: "image/png", purpose: "any" },
          { src: "icon-512.png", sizes: "512x512", type: "image/png", purpose: "any" },
          { src: "icon-maskable-512.png", sizes: "512x512", type: "image/png", purpose: "maskable" },
        ],
      },
      workbox: {
        // API-verzoeken nooit uit de cache: altijd actuele gegevens.
        navigateFallbackDenylist: [/^\/v1\//],
        globIgnores: mode === "demo" ? [] : mockGlobIgnores,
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
