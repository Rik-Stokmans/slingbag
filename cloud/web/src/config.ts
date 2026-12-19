// Instellingen uit de omgeving (Vite). Zie README.md.

export type ApiMode = "mock" | "echt";

/** "mock" = nep-API in de browser (demo zonder Go-server); anders de echte API. */
export function apiMode(): ApiMode {
  return import.meta.env.VITE_API_MODE === "mock" ? "mock" : "echt";
}
