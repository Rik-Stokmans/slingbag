// Getypte API-client. De typen komen uit schema.d.ts, gegenereerd uit cloud/api/openapi.yaml
// met `npm run gen:api`. Pas het contract aan, genereer opnieuw en de compiler wijst aan wat er
// in de app moet veranderen.
import createClient, { type Client, type Middleware } from "openapi-fetch";
import type { components, paths } from "./schema";

export type Schemas = components["schemas"];
export type Identity = Schemas["Identity"];
export type Role = Schemas["Role"];
export type ApiErrorBody = Schemas["Error"];
export type ApiClient = Client<paths>;

export interface ApiClientOptions {
  /** Basis-URL van de API; leeg = zelfde origin (in dev via de Vite-proxy). */
  baseUrl?: string;
  /** Huidig token van de medewerker, of null. */
  getToken: () => string | null;
  /** Gekozen organisatie voor medewerkers met meer lidmaatschappen. */
  getOrgId?: () => string | null;
  /** Wordt aangeroepen bij een 401, bijvoorbeeld om uit te loggen. */
  onUnauthorized?: () => void;
  /** Eigen fetch, handig in tests. */
  fetch?: typeof fetch;
}

export function defaultBaseUrl(): string {
  return import.meta.env.VITE_API_BASE ?? "";
}

export function createApiClient(options: ApiClientOptions): ApiClient {
  const client = createClient<paths>({
    baseUrl: options.baseUrl ?? defaultBaseUrl(),
    ...(options.fetch ? { fetch: options.fetch } : {}),
  });
  const auth: Middleware = {
    onRequest({ request }) {
      const token = options.getToken();
      if (token) request.headers.set("Authorization", `Bearer ${token}`);
      const org = options.getOrgId?.();
      if (org) request.headers.set("X-Org-Id", org);
      return request;
    },
    onResponse({ response }) {
      if (response.status === 401) options.onUnauthorized?.();
      return response;
    },
  };
  client.use(auth);
  return client;
}

function isApiError(value: unknown): value is ApiErrorBody {
  if (typeof value !== "object" || value === null || !("error" in value)) return false;
  const inner = (value as { error: unknown }).error;
  return typeof inner === "object" && inner !== null && typeof (inner as { message?: unknown }).message === "string";
}

/** Een begrijpelijke melding voor de gebruiker bij een fout van de API of het netwerk. */
export function errorMessage(error: unknown): string {
  if (isApiError(error)) return error.error.message;
  if (error instanceof TypeError) return "De server is niet bereikbaar. Controleer je internetverbinding.";
  return "Er ging iets mis. Probeer het opnieuw.";
}

/** Meldingen per veld uit een validatiefout (422), of een leeg object. */
export function fieldErrors(error: unknown): Record<string, string> {
  if (!isApiError(error)) return {};
  const fields = error.error.details?.fields;
  return fields && typeof fields === "object" ? (fields as Record<string, string>) : {};
}
