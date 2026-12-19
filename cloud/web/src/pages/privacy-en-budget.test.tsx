// AI-budget, transcripten delen en de Bluetooth-brug per rol, tegen de nep-API.
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it } from "vitest";
import { createDemoSlingbag } from "../mocks/demoSlingbag";
import { db, ids, resetMockDb } from "../mocks/db";
import { mockTiming } from "../mocks/handlers";
import { mockLive } from "../mocks/live";
import { mockServer } from "../mocks/server";
import { renderApp } from "../test/renderApp";

beforeAll(() => {
  mockServer.listen({ onUnhandledFrame: "error" });
  mockTiming.deviceReplyMs = 0;
  mockTiming.digestMs = 0;
});
beforeEach(() => {
  resetMockDb();
});
afterEach(() => {
  mockServer.resetHandlers();
  mockServer.events.removeAllListeners();
});
afterAll(() => mockServer.close());

/** Verzoeken die de app naar de nep-API stuurt, om te zien wat er (niet) gebeurt. */
function recordRequests() {
  const seen: string[] = [];
  const listener = ({ request }: { request: Request }) => {
    seen.push(`${request.method} ${new URL(request.url).pathname}`);
  };
  mockServer.events.on("request:start", listener);
  return { seen, stop: () => mockServer.events.removeListener("request:start", listener) };
}

describe("AI-budget", () => {
  it("toont beheerders een melding als het budget op is, met de hulpknop die doorwerkt", async () => {
    db.aiSpentEur = 25.4;
    renderApp("/sjablonen", "admin");
    const banner = await screen.findByRole("status", { name: "AI-budget op" });
    expect(banner).toHaveTextContent("Het AI-budget van deze maand is op.");
    expect(banner).toHaveTextContent("€ 25,40 van € 25,00");
    expect(banner).toHaveTextContent("De vraagbox bij Trends, de automatische weekoverzichten en nieuwe suggesties bij patronen staan stil");
    expect(banner).toHaveTextContent("De hulpknop op de slingbags werkt gewoon door.");
    expect(within(banner).getByRole("link", { name: "Budget bekijken of aanpassen" })).toHaveAttribute("href", "/organisatie#ai-instellingen");
  });

  it("toont geen melding zolang het budget niet op is, en niet aan begeleiders", async () => {
    renderApp("/sjablonen", "admin");
    await screen.findByRole("list", { name: "Sjablonen" });
    expect(screen.queryByRole("status", { name: "AI-budget op" })).not.toBeInTheDocument();

    db.aiSpentEur = 99;
    renderApp("/sjablonen", "begeleider");
    await screen.findAllByRole("list", { name: "Sjablonen" });
    expect(screen.queryByRole("status", { name: "AI-budget op" })).not.toBeInTheDocument();
  });

  it("geeft in de vraagbox een duidelijke melding als de API het budget op meldt (402)", async () => {
    // Deze medewerker mag de budgetstatus niet zien; de vraagbox hoort het pas bij het stellen van de vraag.
    mockServer.use(
      http.get("*/v1/ai/budget", () => HttpResponse.json({ error: { code: "geen_toegang", message: "Nee.", request_id: "t" } }, { status: 403 })),
    );
    db.aiSpentEur = 30;
    const user = userEvent.setup();
    renderApp("/trends", "begeleider");
    await screen.findByRole("heading", { name: "Hele organisatie" });
    expect(screen.queryByRole("alert", { name: "Vraagbox staat stil" })).not.toBeInTheDocument();

    await user.type(screen.getByLabelText("Je vraag"), "Waarover gaan de meeste vragen?");
    await user.click(screen.getByRole("button", { name: "Vraag stellen" }));
    const notice = await screen.findByRole("alert", { name: "Vraagbox staat stil" });
    expect(notice).toHaveTextContent("Het AI-budget van deze maand is op.");
    expect(notice).toHaveTextContent("de hulpknop op de slingbag werkt gewoon door");
    expect(screen.getByRole("button", { name: "Vraag stellen" })).toBeDisabled();
    // Geen nieuwe vraag opgeslagen; de eerdere antwoorden blijven zichtbaar.
    expect(db.questions).toHaveLength(1);
  });

  it("zet de vraagbox vooraf stil als de budgetstatus dat al zegt", async () => {
    db.aiSpentEur = 30;
    renderApp("/trends", "begeleider");
    expect(await screen.findByRole("alert", { name: "Vraagbox staat stil" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Vraag stellen" })).toBeDisabled();
  });

  it("legt bij het weekoverzicht uit dat het budget op is", async () => {
    db.aiSpentEur = 30;
    const user = userEvent.setup();
    renderApp(`/trends?client=${ids.clientHenk}`, "begeleider");
    await user.click(await screen.findByRole("button", { name: "Overzicht van vorige week maken" }));
    expect(await screen.findByText(/wordt er nu geen nieuw weekoverzicht gemaakt/)).toBeInTheDocument();
    expect(db.digests.filter((d) => d.client_id === ids.clientHenk)).toHaveLength(1);
  });
});

describe("AI-instellingen van de organisatie", () => {
  it("toont ZDR, budget en bewaartermijn met duidelijke namen en slaat ze op", async () => {
    const user = userEvent.setup();
    renderApp("/organisatie", "admin");
    const section = (await screen.findByRole("heading", { name: "AI voor de hulpknop" })).closest("section")!;
    const s = within(section);
    expect(await s.findByText("Alleen aanbieders zonder dataopslag (ZDR)")).toBeInTheDocument();
    expect(s.getByText("Aan")).toBeInTheDocument();
    expect(s.getByText("€ 25,00")).toBeInTheDocument();
    expect(s.getByText("30 dagen")).toBeInTheDocument();
    expect(await s.findByText(/Deze maand uitgegeven: € 6,12 van € 25,00/)).toBeInTheDocument();

    await user.click(s.getByRole("button", { name: "AI-instellingen wijzigen" }));
    const budget = s.getByLabelText("Maandbudget in euro (leeg = geen grens)");
    expect(s.getByText(/stoppen alleen de vraagbox en de automatische weekoverzichten/)).toBeInTheDocument();
    await user.clear(budget);
    await user.type(budget, "40");
    const days = s.getByLabelText("Bewaartermijn transcripten (dagen)");
    await user.clear(days);
    await user.type(days, "14");
    await user.click(s.getByRole("button", { name: "Opslaan" }));
    expect(await s.findByText("AI-instellingen opgeslagen.")).toBeInTheDocument();
    expect(db.aiSettings).toMatchObject({ monthly_budget_eur: 40, zdr_only: true });
    // De bewaartermijn hoort bij de organisatie (PATCH /v1/org), met een auditregel.
    expect(db.org.transcript_bewaartermijn_dagen).toBe(14);
    expect(db.audit.find((a) => a.action === "org.updated")?.details).toMatchObject({ transcript_bewaartermijn_dagen: [30, 14] });
    expect(s.getByText("14 dagen")).toBeInTheDocument();
  });

  it("ZDR uitzetten kan alleen bewust en krijgt een eigen auditregel", async () => {
    const user = userEvent.setup();
    renderApp("/organisatie", "admin");
    await user.click(await screen.findByRole("button", { name: "AI-instellingen wijzigen" }));
    const zdr = screen.getByRole("checkbox", { name: "Alleen aanbieders zonder dataopslag (ZDR)" });
    expect(zdr).toBeChecked();
    await user.click(zdr);
    expect(screen.getByRole("note")).toHaveTextContent(/tijdelijk bewaren/);
    await user.click(screen.getByRole("button", { name: "Opslaan" }));
    expect(await screen.findByText("AI-instellingen opgeslagen.")).toBeInTheDocument();
    expect(db.aiSettings.zdr_only).toBe(false);
    expect(db.audit.filter((a) => a.action === "ai.zdr_only.uit")).toHaveLength(1);
    // De bewaartermijn bleef gelijk, dus geen wijziging van de organisatie.
    expect(db.audit.some((a) => a.action === "org.updated")).toBe(false);
  });

  it("haalt de budgetmelding weg zodra de beheerder het budget verhoogt", async () => {
    db.aiSpentEur = 26;
    const user = userEvent.setup();
    renderApp("/organisatie", "admin");
    expect(await screen.findByRole("status", { name: "AI-budget op" })).toBeInTheDocument();
    await user.click(await screen.findByRole("button", { name: "AI-instellingen wijzigen" }));
    const budget = screen.getByLabelText("Maandbudget in euro (leeg = geen grens)");
    await user.clear(budget);
    await user.type(budget, "50");
    await user.click(screen.getByRole("button", { name: "Opslaan" }));
    await waitFor(() => expect(screen.queryByRole("status", { name: "AI-budget op" })).not.toBeInTheDocument());
  });
});

describe("Transcripten", () => {
  it("beheerder zet transcripten delen aan na bevestiging; dat komt in het auditlog", async () => {
    const user = userEvent.setup();
    renderApp(`/clienten/${ids.clientRiet}?tab=gesprekken`, "admin");
    expect(await screen.findByRole("heading", { name: "Transcripten" })).toBeInTheDocument();
    expect(screen.getByText(/Standaard staat dit uit/)).toBeInTheDocument();
    // De bewaartermijn komt uit de organisatie en laadt later dan de rest van het scherm.
    await waitFor(() => expect(screen.getByText(/automatisch verwijderd/)).toHaveTextContent("na 30 dagen"));
    expect(screen.getByText(/Alleen beheerders en begeleiders kunnen transcripten lezen/)).toBeInTheDocument();
    expect(screen.getByText(/nooit gebruikt voor de AI-weekoverzichten of de vraagbox/)).toBeInTheDocument();

    const toggle = screen.getByRole("switch", { name: "Transcripten delen" });
    expect(toggle).not.toBeChecked();
    await user.click(toggle);
    // Eerst bevestigen; nog niets veranderd.
    const confirm = screen.getByRole("group", { name: "Transcripten delen aanzetten voor Riet?" });
    expect(db.clients.find((c) => c.id === ids.clientRiet)?.transcripten_delen).toBeFalsy();
    await user.click(within(confirm).getByRole("button", { name: "Ja, aanzetten" }));
    expect(await screen.findByText(/Transcripten delen staat nu aan voor Riet/)).toBeInTheDocument();
    expect(screen.getByRole("switch", { name: "Transcripten delen" })).toBeChecked();
    expect(db.clients.find((c) => c.id === ids.clientRiet)?.transcripten_delen).toBe(true);
    expect(db.audit[0]).toMatchObject({ action: "client.transcripten_delen_aan", entity_id: ids.clientRiet });

    await user.click(screen.getByRole("switch", { name: "Transcripten delen" }));
    expect(await screen.findByText(/Transcripten delen staat nu uit voor Riet/)).toBeInTheDocument();
    expect(db.clients.find((c) => c.id === ids.clientRiet)?.transcripten_delen).toBe(false);
  });

  it("annuleren laat transcripten delen uit", async () => {
    const user = userEvent.setup();
    renderApp(`/clienten/${ids.clientRiet}?tab=gesprekken`, "admin");
    await user.click(await screen.findByRole("switch", { name: "Transcripten delen" }));
    await user.click(within(screen.getByRole("group", { name: /aanzetten voor Riet/ })).getByRole("button", { name: "Annuleren" }));
    expect(screen.getByRole("switch", { name: "Transcripten delen" })).not.toBeChecked();
    expect(db.clients.find((c) => c.id === ids.clientRiet)?.transcripten_delen).toBeFalsy();
  });

  it("begeleider leest een transcript, ziet dat lezen wordt vastgelegd en kan delen niet wijzigen", async () => {
    const user = userEvent.setup();
    renderApp(`/clienten/${ids.clientHenk}?tab=gesprekken`, "begeleider");
    expect(await screen.findByRole("heading", { name: "Transcripten" })).toBeInTheDocument();
    expect(screen.queryByRole("switch", { name: "Transcripten delen" })).not.toBeInTheDocument();
    expect(screen.getByText(/Alleen een beheerder kan dit wijzigen/)).toHaveTextContent("staat aan voor Henk");
    expect(screen.getByRole("note")).toHaveTextContent("Elke keer dat je een transcript opent, wordt dat met je naam vastgelegd in het auditlog.");

    const list = await screen.findByRole("list", { name: "Gedeelde transcripten" });
    expect(within(list).getAllByRole("listitem")).toHaveLength(2);
    expect(db.audit.filter((a) => a.action === "transcript.viewed")).toHaveLength(0);
    expect(db.audit.filter((a) => a.action === "transcript.listed")).toHaveLength(1);

    await user.click(within(list).getAllByRole("button", { name: "Transcript openen" })[1]!);
    const transcript = await screen.findByRole("list", { name: /^Transcript van/ });
    expect(within(transcript).getByText("Welke dag is het vandaag?")).toBeInTheDocument();
    expect(within(transcript).getAllByText("Cliënt:")).toHaveLength(2);
    expect(db.audit.filter((a) => a.action === "transcript.viewed")).toHaveLength(1);
    expect(db.audit[0]).toMatchObject({ action: "transcript.viewed", actor_user_id: ids.userAnna, entity_id: db.transcripts[0]!.id });
  });

  it("alleen lezen ziet geen instelling en geen transcripten", async () => {
    const requests = recordRequests();
    renderApp(`/clienten/${ids.clientHenk}?tab=gesprekken`, "alleen_lezen");
    expect(await screen.findByText(/Per gesprek een korte samenvatting/)).toBeInTheDocument();
    await screen.findAllByText(/beurten/);
    expect(screen.queryByRole("heading", { name: "Transcripten" })).not.toBeInTheDocument();
    expect(screen.queryByRole("switch")).not.toBeInTheDocument();
    expect(screen.queryByText(/Welke dag is het vandaag/)).not.toBeInTheDocument();
    expect(requests.seen.some((r) => r.includes("/transcripts"))).toBe(false);
    requests.stop();
  });

  it("de nep-API weigert transcripten aan alleen lezen en het wijzigen van delen aan een begeleider", async () => {
    const { encodeToken } = await import("../mocks/handlers");
    const { loginAs } = await import("../test/renderApp");
    const reader = encodeToken(loginAs("alleen_lezen"));
    const list = await fetch(`http://api.test/v1/clients/${ids.clientHenk}/transcripts`, { headers: { Authorization: `Bearer ${reader}` } });
    expect(list.status).toBe(403);
    const begeleider = encodeToken(loginAs("begeleider"));
    const patch = await fetch(`http://api.test/v1/clients/${ids.clientRiet}`, {
      method: "PATCH",
      headers: { Authorization: `Bearer ${begeleider}`, "Content-Type": "application/json" },
      body: JSON.stringify({ transcripten_delen: true }),
    });
    expect(patch.status).toBe(403);
    expect(db.clients.find((c) => c.id === ids.clientRiet)?.transcripten_delen).toBeFalsy();
  });
});

describe("Bluetooth-brug per rol", () => {
  const demo = { support: { ok: true as const }, createDemoLink: (kind: "gekoppeld" | "nieuw") => createDemoSlingbag(kind, 0) };

  it("alleen lezen kan verbinden maar geeft niets door", async () => {
    const user = userEvent.setup();
    const before = db.events.filter((e) => e.device_id === ids.deviceRiet).length;
    const requests = recordRequests();
    renderApp("/apparaten/bluetooth", "alleen_lezen", { bluetooth: demo });
    await user.click(await screen.findByRole("button", { name: "Demo: slingbag van Riet (zonder wifi)" }));
    expect(await screen.findByRole("heading", { name: "Verbonden met Slingbag-B81C" })).toBeInTheDocument();
    expect(screen.getByText(/kan alleen een begeleider of beheerder/)).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Brug tussen cloud en slingbag" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Logboek doorgeven/ })).not.toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Bediening dichtbij" })).not.toBeInTheDocument();
    await new Promise((resolve) => setTimeout(resolve, 50));
    expect(db.events.filter((e) => e.device_id === ids.deviceRiet).length).toBe(before);
    expect(requests.seen.filter((r) => r.includes("/relay"))).toEqual([]);
    requests.stop();
  });

  it("begeleider: doorgeven bij verbinden, elke minuut het logboek staat standaard uit", async () => {
    const user = userEvent.setup();
    const before = db.events.filter((e) => e.device_id === ids.deviceRiet).length;
    renderApp("/apparaten/bluetooth", "begeleider", { bluetooth: demo, live: mockLive });
    await user.click(await screen.findByRole("button", { name: "Demo: slingbag van Riet (zonder wifi)" }));
    await waitFor(() => expect(db.events.filter((e) => e.device_id === ids.deviceRiet).length).toBe(before + 12), { timeout: 3000 });
    const periodic = screen.getByRole("checkbox", { name: "Logboek elke minuut doorgeven zolang de verbinding open is" });
    expect(periodic).not.toBeChecked();
    await user.click(periodic);
    expect(periodic).toBeChecked();
    expect(screen.getByRole("heading", { name: "Bediening dichtbij" })).toBeInTheDocument();
  });

  it("een opdracht via bluetooth: de ondertekende bevestiging komt ongewijzigd aan en het volume van de cliënt gaat mee", async () => {
    const user = userEvent.setup();
    const bodies: string[] = [];
    mockServer.events.on("request:start", ({ request }) => {
      if (request.url.includes("/relay/") && request.url.endsWith("/command-acks")) void request.clone().text().then((t) => bodies.push(t));
    });
    renderApp("/apparaten/bluetooth", "begeleider", { bluetooth: demo, live: mockLive });
    await user.click(await screen.findByRole("button", { name: "Demo: slingbag van Riet (zonder wifi)" }));
    const panel = (await screen.findByRole("heading", { name: "Bediening dichtbij" })).closest("section")!;
    await user.click(within(panel).getByRole("button", { name: "+ Harder" }));
    await waitFor(() => expect(bodies).toHaveLength(1));
    const ack = JSON.parse(bodies[0]!);
    expect(ack).toMatchObject({
      device_id: ids.deviceRiet,
      kind: "command_ack",
      body: { t: "ack", result: "ok" },
      signature: expect.stringMatching(/^sim-command_ack-/),
    });
    // De nagebootste slingbag stuurt met witruimte; de telefoon stuurt diezelfde tekst door.
    expect(bodies[0]).toContain('\n  "t": "ack"');
    await waitFor(() => expect(db.clients.find((c) => c.id === ids.clientRiet)?.volume).toBe(80));
  });
});
