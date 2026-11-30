// Kleine nep-API voor unittests: routes op "METHODE /pad", met een lijst van alle verzoeken.
import { createApiClient } from "../api/client";

export interface RecordedCall {
  method: string;
  path: string;
  body: string;
}

export type Route = (body: string, request: Request) => Response | Promise<Response>;

export function json(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

export function text(body: string, status = 200): Response {
  return new Response(body, { status, headers: { "Content-Type": "application/json" } });
}

export function fakeApi(routes: Record<string, Route>) {
  const calls: RecordedCall[] = [];
  const fetchImpl = async (request: Request) => {
    const url = new URL(request.url);
    const body = request.method === "GET" ? "" : await request.text();
    const key = `${request.method} ${url.pathname}`;
    calls.push({ method: request.method, path: url.pathname, body });
    const route = routes[key];
    if (!route) {
      return json({ error: { code: "niet_gevonden", message: `Geen route voor ${key}`, request_id: "test" } }, 404);
    }
    return route(body, request);
  };
  const api = createApiClient({
    baseUrl: "http://api.test",
    fetch: fetchImpl as unknown as typeof fetch,
    getToken: () => "test-token",
  });
  return { api, calls, callsTo: (key: string) => calls.filter((c) => `${c.method} ${c.path}` === key) };
}
