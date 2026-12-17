import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { BrowserRouter } from "react-router";
import { registerSW } from "virtual:pwa-register";
import { AppRoutes, type AppRoutesProps } from "./App";
import { AuthProvider } from "./auth/AuthContext";
import "@fontsource-variable/inter";
import { applyTheme, storedTheme } from "./layout/theme";
import "./styles.css";
import "./app.css";

applyTheme(storedTheme());

async function start() {
  const root = document.getElementById("root");
  if (!root) throw new Error("element #root ontbreekt");

  let options: AppRoutesProps = {};
  // Rechtstreeks import.meta.env (geen functieaanroep): Vite vult de waarde bij het bouwen in, zodat
  // de productiebouw dit blok en de nep-API helemaal weglaat (scripts/controleer-productiebouw.mjs).
  if (import.meta.env.VITE_API_MODE === "mock") {
    // Demomodus: de nep-API draait in de browser (MSW). Alleen dan wordt die code geladen.
    // De service worker van MSW en die van de PWA kunnen niet samen; in de demo dus geen PWA-cache.
    const [{ startMockApi }, { mockLive }, { createDemoSlingbag }] = await Promise.all([
      import("./mocks/browser"),
      import("./mocks/live"),
      import("./mocks/demoSlingbag"),
    ]);
    await startMockApi();
    options = { live: mockLive, bluetooth: { createDemoLink: (kind) => createDemoSlingbag(kind) } };
  } else {
    registerSW({ immediate: true });
  }

  createRoot(root).render(
    <StrictMode>
      <AuthProvider>
        <BrowserRouter>
          <AppRoutes {...options} />
        </BrowserRouter>
      </AuthProvider>
    </StrictMode>,
  );
}

void start();
