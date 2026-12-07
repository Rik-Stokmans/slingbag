// Patronen en suggesties tegen de nep-API: wat ziet een medewerker, en wat mag hij per rol?
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it } from "vitest";
import { db, ids, resetMockDb } from "../mocks/db";
import { mockTiming } from "../mocks/handlers";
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
afterEach(() => mockServer.resetHandlers());
afterAll(() => mockServer.close());

async function openPattern(label: string) {
  const heading = await screen.findByRole("heading", { name: new RegExp(label) });
  return heading.closest("article")!;
}

describe("Patronen en suggesties bij een cliënt", () => {
  it("toont het patroon, hoe vaak, sinds wanneer, de trend, voorbeelden en suggesties", async () => {
    renderApp(`/clienten/${ids.clientHenk}?tab=patronen`, "begeleider");
    const card = await openPattern("Praktisch: borden");
    expect(within(card).getByText("Nieuw")).toBeInTheDocument();
    expect(within(card).getByText("4 keer")).toBeInTheDocument();
    expect(card).toHaveTextContent("in de laatste 14 dagen");
    expect(card).toHaveTextContent("sinds");
    expect(within(card).getByText("Neemt toe")).toBeInTheDocument();
    expect(card).toHaveTextContent("Laatste 7 dagen: 3 keer, de 7 dagen daarvoor: 1 keer.");
    expect(within(card).getByText("“Vraagt waar de borden staan.”")).toBeInTheDocument();
    const suggestions = within(card).getByRole("list", { name: "Suggesties bij Praktisch: borden" });
    expect(within(suggestions).getByText("Zet een label met een foto van borden op de kast waar de borden staan.")).toBeInTheDocument();
    expect(within(suggestions).getAllByRole("button", { name: "Gedaan" })).toHaveLength(2);
    // De melding dat het om signalen gaat, niet om diagnoses.
    expect(screen.getByRole("note")).toHaveTextContent("signalen, geen diagnoses");
    // Bekijken komt in het auditlog.
    expect(db.audit.some((a) => a.action === "client.patterns_viewed" && a.entity_id === ids.clientHenk)).toBe(true);
  });

  it("begeleider markeert een suggestie als gedaan met een notitie en ziet de vergelijking vóór en na", async () => {
    const user = userEvent.setup();
    renderApp(`/clienten/${ids.clientHenk}?tab=patronen`, "begeleider");
    const card = await openPattern("Praktisch: borden");
    const item = within(card).getByText("Zet een label met een foto van borden op de kast waar de borden staan.").closest("li")!;
    await user.type(within(item).getByLabelText("Notitie (optioneel)"), "Foto op de kastdeur geplakt.");
    await user.click(within(item).getByRole("button", { name: "Gedaan" }));
    expect(await within(item).findByText("Gemarkeerd als gedaan.")).toBeInTheDocument();
    expect(within(item).getByText(/^Gedaan op/)).toBeInTheDocument();
    expect(within(item).getByText("Foto op de kastdeur geplakt.")).toBeInTheDocument();
    const effect = within(item).getByRole("group", { name: "Vóór en na" });
    expect(effect).toHaveTextContent("14 dagen ervoor");
    expect(effect).toHaveTextContent("Het is nog te kort geleden om te vergelijken.");
    expect(within(item).queryByRole("button", { name: "Gedaan" })).not.toBeInTheDocument();
    const stored = db.patterns[0]!.suggestions[0]!;
    expect(stored).toMatchObject({ status: "gedaan", note: "Foto op de kastdeur geplakt.", acted_by: ids.userAnna });
    expect(stored.done_at).toBeTruthy();
    expect(db.audit.some((a) => a.action === "pattern_suggestion.feedback")).toBe(true);
  });

  it("begeleider markeert een suggestie als niet nuttig", async () => {
    const user = userEvent.setup();
    renderApp(`/clienten/${ids.clientHenk}?tab=patronen`, "begeleider");
    const card = await openPattern("Praktisch: borden");
    const item = within(card).getByText("Zet de borden altijd op dezelfde plank, op ooghoogte.").closest("li")!;
    await user.click(within(item).getByRole("button", { name: "Niet nuttig" }));
    expect(await within(item).findByText("Gemarkeerd als niet nuttig.")).toBeInTheDocument();
    expect(within(item).getByText("Niet nuttig", { selector: ".badge" })).toBeInTheDocument();
    expect(within(item).queryByRole("button", { name: "Niet nuttig" })).not.toBeInTheDocument();
    expect(db.patterns[0]!.suggestions[1]).toMatchObject({ status: "niet_nuttig", done_at: null });
  });

  it("toont bij een uitgevoerde suggestie of het patroon daarna minder voorkwam", async () => {
    renderApp(`/clienten/${ids.clientRiet}?tab=patronen`, "alleen_lezen");
    const card = await openPattern("Praktisch: bril");
    expect(within(card).getByText("Afgenomen")).toBeInTheDocument();
    expect(within(card).getByText("Neemt af")).toBeInTheDocument();
    const effect = within(card).getByRole("group", { name: "Vóór en na" });
    expect(effect).toHaveTextContent("14 dagen ervoor5 keer");
    expect(effect).toHaveTextContent("Sinds de aanpassing (9 dagen)1 keer");
    expect(effect).toHaveTextContent("Daarna kwam de vraag minder vaak voor.");
    expect(within(card).getByText("Bakje op het bijzettafeltje gezet.")).toBeInTheDocument();
  });

  it("alleen lezen ziet de suggesties maar geen knoppen", async () => {
    renderApp(`/clienten/${ids.clientHenk}?tab=patronen`, "alleen_lezen");
    const card = await openPattern("Praktisch: borden");
    expect(within(card).getByText("Zet een label met een foto van borden op de kast waar de borden staan.")).toBeInTheDocument();
    expect(within(card).queryByRole("button", { name: "Gedaan" })).not.toBeInTheDocument();
    expect(within(card).queryByRole("button", { name: "Niet nuttig" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Nu opnieuw bekijken" })).not.toBeInTheDocument();
  });

  it("zonder patronen staat uitgelegd wanneer er een verschijnt, en opnieuw bekijken geeft een melding", async () => {
    const user = userEvent.setup();
    renderApp(`/clienten/${ids.clientJoop}?tab=patronen`, "admin");
    expect(await screen.findByText(/Nog geen patronen. Een patroon verschijnt als dezelfde vraag minstens 3 keer in 14 dagen terugkomt./)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Nu opnieuw bekijken" }));
    expect(await screen.findByText("Patronen bijgewerkt. Er zijn geen nieuwe patronen.")).toBeInTheDocument();
  });
});

describe("Patronen op de pagina Trends", () => {
  it("toont de actieve patronen van de organisatie met een link naar de cliënt", async () => {
    renderApp("/trends", "begeleider");
    const card = await openPattern("Praktisch: borden");
    const link = within(card).getByRole("link", { name: "Henk" });
    expect(link).toHaveAttribute("href", `/clienten/${ids.clientHenk}?tab=patronen`);
    expect(within(card).getByText("Nieuw")).toBeInTheDocument();
    // Afgenomen patronen staan standaard niet in het overzicht.
    expect(screen.queryByRole("heading", { name: /Praktisch: bril/ })).not.toBeInTheDocument();
    expect(screen.getAllByRole("note").some((n) => n.textContent?.includes("signalen, geen diagnoses"))).toBe(true);
  });

  it("het weekoverzicht noemt nieuwe patronen en openstaande suggesties", async () => {
    renderApp(`/trends?client=${ids.clientHenk}`, "begeleider");
    expect(await screen.findByRole("heading", { name: "Nieuwe patronen" })).toBeInTheDocument();
    expect(screen.getByText("Praktisch: borden: 4 keer, neemt toe")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Openstaande suggesties" })).toBeInTheDocument();
  });
});
