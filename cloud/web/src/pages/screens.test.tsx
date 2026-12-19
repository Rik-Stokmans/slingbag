// Belangrijkste schermen tegen de nep-API: wat ziet en kan een medewerker per rol?
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it } from "vitest";
import { db, ids, resetMockDb } from "../mocks/db";
import { encodeToken, mockTiming } from "../mocks/handlers";
import { mockLive } from "../mocks/live";
import { mockServer } from "../mocks/server";
import { createDemoSlingbag } from "../mocks/demoSlingbag";
import { loginAs, renderApp } from "../test/renderApp";

beforeAll(() => {
  mockServer.listen({ onUnhandledFrame: "error" });
  mockTiming.deviceReplyMs = 0;
  mockTiming.digestMs = 0;
});
beforeEach(() => {
  resetMockDb();
});
afterEach(() => mockServer.resetHandlers());
afterAll(() => mockServer.close());

describe("Organisatie", () => {
  it("beheerder nodigt een medewerker uit en wijzigt een rol", async () => {
    const user = userEvent.setup();
    renderApp("/organisatie", "admin");
    const table = await screen.findByRole("table", { name: "Medewerkers met rol en locatie" });
    expect(within(table).getByText("Anna de Wit")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Medewerker uitnodigen" }));
    const form = screen.getByRole("form", { name: "Medewerker uitnodigen" });
    await user.type(within(form).getByLabelText("E-mailadres"), "kees@delinde.example");
    await user.type(within(form).getByLabelText("Naam (optioneel)"), "Kees");
    await user.selectOptions(within(form).getByLabelText("Rol"), "alleen_lezen");
    await user.click(within(form).getByRole("button", { name: "Uitnodigen" }));

    const row = (await within(table).findByText("Kees")).closest("tr")!;
    expect(within(row).getByText("Uitgenodigd")).toBeInTheDocument();
    expect(db.staff.find((s) => s.email === "kees@delinde.example")).toMatchObject({ role: "alleen_lezen", invited: true });

    await user.selectOptions(screen.getByLabelText("Rol van Anna de Wit"), "admin");
    expect(await screen.findByText("Rol van Anna de Wit gewijzigd.")).toBeInTheDocument();
    expect(db.staff.find((s) => s.user_id === ids.userAnna)?.role).toBe("admin");
  });

  it("toont een fout als de laatste beheerder zijn rol kwijt zou raken", async () => {
    const user = userEvent.setup();
    renderApp("/organisatie", "admin");
    await user.selectOptions(await screen.findByLabelText("Rol van Mira Beheer"), "begeleider");
    expect(await screen.findByRole("alert")).toHaveTextContent("minstens één beheerder");
  });

  it("alleen lezen ziet de gegevens maar geen bewerkknoppen", async () => {
    renderApp("/organisatie", "alleen_lezen");
    const table = await screen.findByRole("table", { name: "Medewerkers met rol en locatie" });
    expect(within(table).getByText("Anna de Wit")).toBeInTheDocument();
    expect(screen.getByText("Alleen een beheerder kan deze gegevens wijzigen.")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Medewerker uitnodigen" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Locatie toevoegen" })).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Rol van Anna de Wit")).not.toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: /Auditlog/ })).not.toBeInTheDocument();
  });

  it("beheerder voegt een locatie toe", async () => {
    const user = userEvent.setup();
    renderApp("/organisatie", "admin");
    await user.click(await screen.findByRole("button", { name: "Locatie toevoegen" }));
    await user.type(screen.getByLabelText("Naam van de locatie"), "Hof van Ekeren");
    await user.click(screen.getByRole("button", { name: "Toevoegen" }));
    const list = await screen.findByRole("list", { name: "Locaties" });
    expect(await within(list).findByText("Hof van Ekeren", { selector: "strong" })).toBeInTheDocument();
  });
});

describe("Sjablonen", () => {
  it("toont de lijst, filtert en publiceert een nieuwe versie", async () => {
    const user = userEvent.setup();
    renderApp("/sjablonen");
    const list = await screen.findByRole("list", { name: "Sjablonen" });
    expect(within(list).getByText("Koffie zetten")).toBeInTheDocument();
    expect(within(list).getByText("Korte wandeling")).toBeInTheDocument();

    await user.type(screen.getByLabelText("Zoeken"), "wandel");
    expect(within(list).queryByText("Koffie zetten")).not.toBeInTheDocument();
    await user.clear(screen.getByLabelText("Zoeken"));

    await user.click(within(list).getByRole("link", { name: "Koffie zetten" }));
    expect(await screen.findByRole("heading", { name: "Koffie zetten", level: 1 })).toBeInTheDocument();
    const publish = await screen.findByRole("button", { name: "Publiceren als versie 3" });
    expect(publish).toBeDisabled();

    const step = screen.getByLabelText("Tekst stap 1");
    await user.clear(step);
    await user.type(step, "Pak een kopje.");
    await user.type(screen.getByLabelText("Wat is er veranderd? (optioneel)"), "Kortere eerste stap.");
    await user.click(publish);

    expect(await screen.findByText(/Versie 3 is gepubliceerd/)).toBeInTheDocument();
    const stored = db.versions.find((v) => v.template_id === ids.tplKoffie && v.version === 3);
    expect(stored?.content.stappen[0]?.tekst).toBe("Pak een kopje.");
    expect(stored?.change_note).toBe("Kortere eerste stap.");
  });

  it("alleen lezen kan geen sjabloon maken of publiceren", async () => {
    renderApp(`/sjablonen/${ids.tplKoffie}`, "alleen_lezen");
    expect(await screen.findByRole("heading", { name: "Koffie zetten", level: 1 })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Publiceren/ })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Gegevens wijzigen" })).not.toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Inhoud van versie 2" })).toBeInTheDocument();
  });
});

describe("Cliënten", () => {
  it("zoekt in de lijst en voegt een cliënt toe", async () => {
    const user = userEvent.setup();
    renderApp("/clienten");
    const list = await screen.findByRole("list", { name: "Cliënten" });
    expect(within(list).getByText("Henk")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Cliënt toevoegen" }));
    const form = screen.getByRole("form", { name: "Nieuwe cliënt" });
    await user.type(within(form).getByLabelText(/^Naam/), "Truus");
    await user.type(within(form).getByLabelText(/^Code/), "C-0099");
    await user.click(within(form).getByRole("button", { name: "Toevoegen" }));

    expect(await screen.findByRole("heading", { name: "Truus", level: 1 })).toBeInTheDocument();
    expect(db.clients.find((c) => c.code === "C-0099")).toBeTruthy();
  });

  it("toont ‘update beschikbaar’ en werkt bij met behoud van aanpassingen", async () => {
    const user = userEvent.setup();
    renderApp(`/clienten/${ids.clientHenk}`);
    expect(await screen.findByRole("heading", { name: "Henk", level: 1 })).toBeInTheDocument();
    expect(await screen.findByText("Update beschikbaar: versie 2")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /^Update bekijken\s*voor Koffie zetten$/ }));
    const region = screen.getByRole("region", { name: "Update voor Koffie zetten" });
    expect(await within(region).findByText(/Stap toegevoegd: water controleren/)).toBeInTheDocument();
    expect(within(region).getByLabelText("Aanpassingen voor deze cliënt behouden")).toBeChecked();
    await user.click(within(region).getByRole("button", { name: "Bijwerken naar versie 2" }));

    await waitFor(() => expect(screen.queryByText("Update beschikbaar: versie 2")).not.toBeInTheDocument());
    const activity = db.activities.find((a) => a.client_id === ids.clientHenk && a.key === "koffie");
    expect(activity?.template_version).toBe(2);
    expect(activity?.overrides.uitnodiging?.tekst).toContain("Henk, het is koffietijd");
  });

  it("toont profielen met spreeksnelheid, wachttijd, knopuitleg, korte stappen en spreekpauze", async () => {
    const user = userEvent.setup();
    renderApp(`/clienten/${ids.clientHenk}?tab=profielen`);
    expect(await screen.findByText("Rustige dag")).toBeInTheDocument();
    expect(screen.getByLabelText(/^Spreekpauze: 1,6 seconden/)).toBeInTheDocument();
    await user.click(screen.getByRole("tab", { name: "Planning" }));
    expect(screen.getByRole("tab", { name: "Planning" })).toHaveAttribute("aria-selected", "true");
  });
});

describe("Apparaten", () => {
  it("toont de slingbags en maakt een koppelcode", async () => {
    const user = userEvent.setup();
    renderApp("/apparaten");
    const list = await screen.findByRole("list", { name: "Slingbags" });
    const henk = within(list).getByText("Slingbag Henk").closest("li")!;
    expect(within(henk).getByText("Online")).toBeInTheDocument();
    const riet = within(list).getByText("Slingbag Riet").closest("li")!;
    expect(within(riet).getByText("Offline, via telefoon gezien")).toBeInTheDocument();
    expect(within(riet).getByText("Wacht op versie 2")).toBeInTheDocument();

    const form = screen.getByRole("form", { name: "Koppelcode maken" });
    await waitFor(() => expect(within(form).getAllByRole("option").length).toBeGreaterThan(1));
    await user.selectOptions(within(form).getByLabelText("Voor cliënt"), ids.clientJoop);
    await user.click(within(form).getByRole("button", { name: "Koppelcode maken" }));
    const code = db.pairingCodes[0]!;
    expect(await screen.findByText(code.code)).toBeInTheDocument();
    expect(code.client_id).toBe(ids.clientJoop);
    expect(screen.getByText(/10\.42\.0\.1\/koppelen/)).toBeInTheDocument();
  });

  it("bedient een online slingbag live via de cloud", async () => {
    const user = userEvent.setup();
    renderApp(`/apparaten/${ids.deviceHenk}`, "begeleider", { live: mockLive });
    expect(await screen.findByRole("heading", { name: "Slingbag Henk", level: 1 })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "+ Harder" }));
    const log = await screen.findByRole("list", { name: "Verstuurde opdrachten" });
    expect(within(log).getByText("Volume harder")).toBeInTheDocument();
    expect(await within(log).findByText("Uitgevoerd")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Voorgedaan" }));
    expect(await within(log).findByText("Begeleiderhulp: Voorgedaan")).toBeInTheDocument();
    expect(db.commands[ids.deviceHenk]!.some((c) => c.command === "hulp_begeleider" && c.args.soort === "voorgedaan")).toBe(true);
  });

  it("alleen lezen ziet de status maar geen bediening", async () => {
    renderApp(`/apparaten/${ids.deviceHenk}`, "alleen_lezen");
    expect(await screen.findByRole("heading", { name: "Slingbag Henk", level: 1 })).toBeInTheDocument();
    expect(screen.queryByRole("group", { name: "Volume" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Ontkoppelen" })).not.toBeInTheDocument();
  });
});

describe("Bluetooth", () => {
  it("legt op een iPhone uit dat het via de cloud en de hotspot gaat", async () => {
    renderApp("/apparaten/bluetooth", "begeleider", {
      bluetooth: { support: { ok: false, reason: "ios", title: "Bluetooth werkt niet op een iPhone", message: "Gebruik de hotspot Slingbag." } },
    });
    const note = await screen.findByRole("note", { name: "Bluetooth werkt niet op een iPhone" });
    expect(note).toHaveTextContent("hotspot");
    expect(screen.queryByRole("button", { name: "Slingbag zoeken" })).not.toBeInTheDocument();
  });

  it("verbindt met een (nagebootste) slingbag en geeft het logboek door aan de cloud", async () => {
    const user = userEvent.setup();
    const before = db.events.filter((e) => e.device_id === ids.deviceRiet).length;
    // Eerst een ondertekend pakket klaarzetten in de cloud, zoals vanaf de apparaatpagina.
    const token = encodeToken(loginAs("begeleider"));
    const published = await fetch(`http://api.test/v1/devices/${ids.deviceRiet}/settings`, { method: "POST", headers: { Authorization: `Bearer ${token}` } });
    expect(published.status).toBe(201);
    const version = db.devices.find((d) => d.id === ids.deviceRiet)!.settings_version;
    renderApp("/apparaten/bluetooth", "begeleider", {
      bluetooth: { support: { ok: true }, createDemoLink: (kind) => createDemoSlingbag(kind, 0) },
    });
    await user.click(await screen.findByRole("button", { name: "Demo: slingbag van Riet (zonder wifi)" }));
    expect(await screen.findByRole("heading", { name: "Verbonden met Slingbag-B81C" })).toBeInTheDocument();
    // De brug start vanzelf: instellingen naar de slingbag, logboek naar de cloud.
    await waitFor(() => expect(db.events.filter((e) => e.device_id === ids.deviceRiet).length).toBe(before + 12), { timeout: 3000 });
    await waitFor(() => expect(db.devices.find((d) => d.id === ids.deviceRiet)?.applied_version).toBe(version), { timeout: 3000 });
    expect(await screen.findByText(/Instellingen versie \d+ toegepast op de slingbag/)).toBeInTheDocument();
  });
});

describe("Eerste installatie via Bluetooth", () => {
  it("stelt wifi in en koppelt een nieuwe slingbag met een koppelcode", async () => {
    const user = userEvent.setup();
    renderApp("/apparaten/bluetooth", "begeleider", {
      bluetooth: { support: { ok: true }, createDemoLink: (kind) => createDemoSlingbag(kind, 0) },
    });
    await user.click(await screen.findByRole("button", { name: "Demo: nieuwe slingbag in koppelmodus" }));
    expect(await screen.findByRole("heading", { name: "Eerste installatie" })).toBeInTheDocument();

    // Koppelcode maken voor Joop vanuit hetzelfde scherm.
    await user.click(screen.getByText("Nog geen koppelcode? Maak er hier een"));
    await user.selectOptions(screen.getByLabelText("Cliënt"), ids.clientJoop);
    await user.click(screen.getByRole("button", { name: "Koppelcode maken" }));
    await waitFor(() => expect(screen.getByLabelText(/^Koppelcode/)).toHaveValue(db.pairingCodes[0]?.code));

    await user.type(screen.getByLabelText("Wifinetwerk (naam)"), "Thuis");
    await user.type(screen.getByLabelText("Wifiwachtwoord"), "geheim123");
    await user.click(screen.getByRole("button", { name: "Installeren" }));

    expect(await screen.findByText(/De slingbag is gekoppeld/)).toBeInTheDocument();
    const paired = db.devices.find((d) => d.client_id === ids.clientJoop);
    expect(paired).toBeTruthy();
    // Het installatieformulier verdwijnt (koppelmodus is uit) en het wachtwoord staat nergens meer.
    expect(screen.queryByRole("heading", { name: "Eerste installatie" })).not.toBeInTheDocument();
    expect(document.body.innerHTML).not.toContain("geheim123");
    expect(await screen.findByRole("heading", { name: "Brug tussen cloud en slingbag" })).toBeInTheDocument();
  });
});

describe("Trends", () => {
  it("toont organisatiecijfers met de opmerking dat het signalen zijn en beantwoordt een vraag", async () => {
    const user = userEvent.setup();
    renderApp("/trends");
    const notes = screen.getAllByRole("note");
    expect(notes.some((n) => /signalen, geen diagnoses/.test(n.textContent ?? ""))).toBe(true);
    expect(await screen.findByRole("heading", { name: "Hele organisatie" })).toBeInTheDocument();
    expect(await screen.findByRole("list", { name: "Kerncijfers" })).toBeInTheDocument();
    expect(screen.getByText("Hulpvragen per uur van de dag")).toBeInTheDocument();
    expect(screen.getByRole("table", { name: "Hulpknopgesprekken per cliënt" })).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Welke vragen komen het vaakst terug?" }));
    await user.click(screen.getByRole("button", { name: "Vraag stellen" }));
    const chat = await screen.findByRole("list", { name: "Eerdere vragen en antwoorden" });
    expect(within(chat).getByText("Welke vragen komen het vaakst terug?")).toBeInTheDocument();
    expect(within(chat).getByText(/geen diagnose/)).toBeInTheDocument();
    expect(within(chat).getByText(/Gebruikte cijfers/)).toBeInTheDocument();
  });

  it("toont per cliënt de grafieken en maakt een weekoverzicht", async () => {
    const user = userEvent.setup();
    renderApp(`/trends?client=${ids.clientHenk}`);
    expect(await screen.findByRole("heading", { name: "Henk (C-0001)" })).toBeInTheDocument();
    expect(await screen.findByText("Begeleiderhulp per stap")).toBeInTheDocument();
    await user.click(await screen.findByRole("button", { name: "Overzicht van vorige week maken" }));
    expect(await screen.findByText(/wordt gemaakt/)).toBeInTheDocument();
    await waitFor(() => expect(db.digests.some((d) => d.client_id === ids.clientHenk && d.status === "klaar")).toBe(true));
  });
});
