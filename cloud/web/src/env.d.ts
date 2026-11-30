interface ImportMetaEnv {
  /** Basis-URL van de API; leeg = zelfde origin (in dev via de Vite-proxy). */
  readonly VITE_API_BASE?: string;
  /** "dev" (ontwikkel-login, standaard) of "oidc" (Entra External ID, nog niet gebouwd). */
  readonly VITE_AUTH_MODE?: string;
}

interface ImportMeta {
  readonly env: ImportMetaEnv;
}
