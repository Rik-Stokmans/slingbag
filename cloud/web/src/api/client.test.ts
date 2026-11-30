import { describe, expect, it, vi } from "vitest";
import { createApiClient, errorMessage, fieldErrors } from "./client";

function jsonResponse(status: number, body: unknown) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

describe("createApiClient", () => {
  it("zet het token en de organisatie in de headers", async () => {
    const fetchMock = vi.fn(async (_req: Request) =>
      jsonResponse(200, { kind: "medewerker", org_id: "o1", user_id: "u1", role: "admin" }),
    );
    const api = createApiClient({
      baseUrl: "http://api.test",
      fetch: fetchMock as unknown as typeof fetch,
      getToken: () => "tok-123",
      getOrgId: () => "org-9",
    });
    const { data, error } = await api.GET("/v1/auth/me");
    expect(error).toBeUndefined();
    expect(data?.role).toBe("admin");
    const request = fetchMock.mock.calls[0]![0];
    expect(request.url).toBe("http://api.test/v1/auth/me");
    expect(request.headers.get("Authorization")).toBe("Bearer tok-123");
    expect(request.headers.get("X-Org-Id")).toBe("org-9");
  });

  it("stuurt geen Authorization zonder token en meldt een 401", async () => {
    const onUnauthorized = vi.fn();
    const fetchMock = vi.fn(async (_req: Request) =>
      jsonResponse(401, { error: { code: "niet_ingelogd", message: "Log eerst in.", request_id: "r1" } }),
    );
    const api = createApiClient({
      baseUrl: "http://api.test",
      fetch: fetchMock as unknown as typeof fetch,
      getToken: () => null,
      onUnauthorized,
    });
    const { error } = await api.GET("/v1/auth/me");
    expect(fetchMock.mock.calls[0]![0].headers.has("Authorization")).toBe(false);
    expect(onUnauthorized).toHaveBeenCalledOnce();
    expect(errorMessage(error)).toBe("Log eerst in.");
  });
});

describe("foutmeldingen", () => {
  it("geeft een algemene melding bij onbekende fouten", () => {
    expect(errorMessage(undefined)).toBe("Er ging iets mis. Probeer het opnieuw.");
    expect(errorMessage(new TypeError("Failed to fetch"))).toMatch(/niet bereikbaar/);
  });

  it("haalt veldmeldingen uit een validatiefout", () => {
    const error = {
      error: {
        code: "validatie",
        message: "Niet alle velden zijn goed ingevuld.",
        request_id: "r",
        details: { fields: { email: "Vul een geldig e-mailadres in." } },
      },
    };
    expect(fieldErrors(error)).toEqual({ email: "Vul een geldig e-mailadres in." });
    expect(fieldErrors({})).toEqual({});
  });
});
