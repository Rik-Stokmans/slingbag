import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";
import { AppRoutes } from "./App";
import { AuthProvider } from "./auth/AuthContext";

const identity = {
  kind: "medewerker",
  user_id: "8a1f0c2e-0000-4000-8000-000000000001",
  org_id: "8a1f0c2e-0000-4000-8000-000000000002",
  role: "begeleider",
  email: "anna@example.org",
};

function renderApp(fetchImpl: (req: Request) => Promise<Response>, path = "/") {
  return render(
    <AuthProvider mode="dev" baseUrl="http://api.test" fetch={fetchImpl as unknown as typeof fetch}>
      <MemoryRouter initialEntries={[path]}>
        <AppRoutes />
      </MemoryRouter>
    </AuthProvider>,
  );
}

describe("app", () => {
  it("stuurt naar inloggen en toont na de ontwikkel-login het menu", async () => {
    const fetchMock = vi.fn(async (req: Request) => {
      expect(req.url).toBe("http://api.test/v1/auth/dev/login");
      expect(await req.json()).toEqual({ email: "anna@example.org", org_slug: "de-linde", role: "begeleider" });
      return new Response(
        JSON.stringify({ token: "tok", expires_at: new Date(Date.now() + 3600_000).toISOString(), identity }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    });
    const user = userEvent.setup();
    renderApp(fetchMock, "/clienten");

    expect(screen.getByRole("heading", { name: "Inloggen" })).toBeInTheDocument();
    await user.type(screen.getByLabelText("E-mailadres"), "anna@example.org");
    const org = screen.getByLabelText("Organisatie (korte naam)");
    await user.clear(org);
    await user.type(org, "de-linde");
    await user.selectOptions(screen.getByLabelText("Rol"), "begeleider");
    await user.click(screen.getByRole("button", { name: "Inloggen" }));

    // Terug naar de pagina die eerst gevraagd werd.
    expect(await screen.findByRole("heading", { name: "Cliënten" })).toBeInTheDocument();
    const nav = screen.getByRole("navigation", { name: "Hoofdmenu" });
    const links = within(nav).getAllByRole("link").map((a) => a.textContent);
    expect(links).toEqual(["Organisatie", "Sjablonen", "Cliënten", "Apparaten", "Trends"]);
    expect(screen.getByText("Begeleider")).toBeInTheDocument();

    await user.click(within(nav).getByRole("link", { name: "Trends" }));
    expect(screen.getByRole("heading", { name: "Trends" })).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Uitloggen" }));
    expect(screen.getByRole("heading", { name: "Inloggen" })).toBeInTheDocument();
  });

  it("vraagt in de demo-omgeving om een rol en het demowachtwoord", async () => {
    const fetchMock = vi.fn(async (req: Request) => {
      expect(req.url).toBe("http://api.test/v1/auth/dev/login");
      expect(await req.json()).toEqual({
        email: "begeleider@demozorg.example",
        org_slug: "demo-zorg",
        role: "begeleider",
        password: "geheim-demo-ww",
      });
      return new Response(
        JSON.stringify({ token: "tok", expires_at: new Date(Date.now() + 3600_000).toISOString(), identity }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    });
    const user = userEvent.setup();
    render(
      <AuthProvider mode="demo" baseUrl="http://api.test" fetch={fetchMock as unknown as typeof fetch}>
        <MemoryRouter initialEntries={["/clienten"]}>
          <AppRoutes />
        </MemoryRouter>
      </AuthProvider>,
    );
    expect(screen.queryByLabelText("E-mailadres")).not.toBeInTheDocument();
    await user.selectOptions(screen.getByLabelText("Rol"), "begeleider");
    await user.type(screen.getByLabelText("Wachtwoord"), "geheim-demo-ww");
    await user.click(screen.getByRole("button", { name: "Inloggen" }));
    expect(await screen.findByRole("heading", { name: "Cliënten" })).toBeInTheDocument();
  });

  it("toont de melding van de API als inloggen mislukt", async () => {
    const fetchMock = vi.fn(
      async () =>
        new Response(
          JSON.stringify({ error: { code: "validatie", message: "Niet alle velden zijn goed ingevuld.", request_id: "r" } }),
          { status: 422, headers: { "Content-Type": "application/json" } },
        ),
    );
    const user = userEvent.setup();
    renderApp(fetchMock);
    await user.click(screen.getByRole("button", { name: "Inloggen" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Niet alle velden zijn goed ingevuld.");
  });

  it("onthoudt de sessie binnen het tabblad", () => {
    window.sessionStorage.setItem(
      "slingbag.sessie",
      JSON.stringify({ token: "t", expiresAt: new Date(Date.now() + 60_000).toISOString(), identity }),
    );
    renderApp(vi.fn(), "/apparaten");
    expect(screen.getByRole("heading", { name: "Apparaten" })).toBeInTheDocument();
  });

  it("negeert een verlopen sessie", () => {
    window.sessionStorage.setItem(
      "slingbag.sessie",
      JSON.stringify({ token: "t", expiresAt: new Date(Date.now() - 1000).toISOString(), identity }),
    );
    renderApp(vi.fn(), "/apparaten");
    expect(screen.getByRole("heading", { name: "Inloggen" })).toBeInTheDocument();
  });

  it("toont een nette pagina voor onbekende adressen", () => {
    window.sessionStorage.setItem(
      "slingbag.sessie",
      JSON.stringify({ token: "t", expiresAt: new Date(Date.now() + 60_000).toISOString(), identity }),
    );
    renderApp(vi.fn(), "/bestaat-niet");
    expect(screen.getByRole("heading", { name: "Pagina niet gevonden" })).toBeInTheDocument();
  });
});
