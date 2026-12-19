interface ImportMetaEnv {
  /** Basis-URL van de API; leeg = zelfde origin (in dev via de Vite-proxy). */
  readonly VITE_API_BASE?: string;
  /**
   * "dev" (ontwikkel-login, standaard), "demo" (inloggen als demomedewerker met een gedeeld wachtwoord)
   * of "oidc" (Entra External ID, nog niet gebouwd).
   */
  readonly VITE_AUTH_MODE?: string;
  /** "mock" = nep-API in de browser (demo zonder Go-server); anders de echte API. */
  readonly VITE_API_MODE?: string;
}

interface ImportMeta {
  readonly env: ImportMetaEnv;
}
