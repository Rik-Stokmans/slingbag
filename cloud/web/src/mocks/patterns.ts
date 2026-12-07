// Patronen en suggesties voor de nep-API (zelfde vorm als Pattern en PatternSuggestion in openapi.yaml).
import type { Schemas } from "../api/client";

type Pattern = Schemas["Pattern"];
type Suggestion = Schemas["PatternSuggestion"];

const DAY = 86_400_000;
const iso = (ms: number) => new Date(ms).toISOString();

export const defaultPatternSettings: Schemas["PatternSettings"] = { min_count: 3, window_days: 14 };

/** Vergelijking vóór en na "gedaan", zoals de API die berekent (hier met vaste aantallen). */
export function mockEffect(doneAt: string, before: number, after: number, periodDays: number, now = Date.now()): Schemas["SuggestionEffect"] {
  const afterDays = Math.min(periodDays, Math.max(0, Math.floor((now - Date.parse(doneAt)) / DAY)));
  let change: Schemas["SuggestionEffect"]["change"] = "gelijk";
  if (afterDays < 3) change = "te_vroeg";
  else if (after * periodDays < before * afterDays) change = "minder";
  else if (after * periodDays > before * afterDays) change = "meer";
  return { done_at: doneAt, period_days: periodDays, before, after_days: afterDays, after, change };
}

function suggestion(id: string, patternId: string, kind: Suggestion["kind"], text: string, extra: Partial<Suggestion> = {}): Suggestion {
  return {
    id,
    pattern_id: patternId,
    kind,
    text,
    source: "ai",
    status: "open",
    note: null,
    done_at: null,
    acted_by: null,
    acted_at: null,
    created_at: iso(Date.now() - 2 * DAY),
    ...extra,
  };
}

/** Demopatronen: een nieuw patroon bij Henk (borden) en een afgenomen patroon bij Riet (bril). */
export function seedPatterns(ids: { clientHenk: string; clientRiet: string; userAnna: string }, id: (n: number) => string): Pattern[] {
  const now = Date.now();
  const plates = id(200);
  const glasses = id(201);
  const doneAt = iso(now - 9 * DAY);
  return [
    {
      id: plates,
      client_id: ids.clientHenk,
      client_code: "C-0001",
      category: "praktisch",
      label: "Praktisch: borden",
      keywords: ["borden"],
      occurrences: 4,
      recent_count: 3,
      previous_count: 1,
      trend: "stijgend",
      status: "actief",
      is_new: true,
      first_seen_at: iso(now - 12 * DAY),
      last_seen_at: iso(now - 1 * DAY),
      detected_at: iso(now - 2 * DAY),
      analysed_at: iso(now - 3600_000),
      examples: ["Vraagt waar de borden staan.", "Zoekt de borden in de keuken.", "Waar staan de borden?"],
      sources: { hulpvraag: 3, gesprek: 2 },
      window_days: 14,
      min_count: 3,
      suggestion_state: "klaar",
      suggestions: [
        suggestion(id(210), plates, "label_foto", "Zet een label met een foto van borden op de kast waar de borden staan."),
        suggestion(id(211), plates, "vaste_plek", "Zet de borden altijd op dezelfde plank, op ooghoogte."),
      ],
    },
    {
      id: glasses,
      client_id: ids.clientRiet,
      client_code: "C-0002",
      category: "praktisch",
      label: "Praktisch: bril",
      keywords: ["bril"],
      occurrences: 1,
      recent_count: 0,
      previous_count: 1,
      trend: "dalend",
      status: "afgenomen",
      is_new: false,
      first_seen_at: iso(now - 25 * DAY),
      last_seen_at: iso(now - 8 * DAY),
      detected_at: iso(now - 20 * DAY),
      analysed_at: iso(now - 3600_000),
      examples: ["Zoekt de bril.", "Vraagt waar de bril ligt."],
      sources: { hulpvraag: 4 },
      window_days: 14,
      min_count: 3,
      suggestion_state: "klaar",
      suggestions: [
        suggestion(id(212), glasses, "vaste_plek", "Geef de bril een vaste plek naast de stoel, bijvoorbeeld in een opvallend bakje.", {
          source: "regel",
          status: "gedaan",
          note: "Bakje op het bijzettafeltje gezet.",
          done_at: doneAt,
          acted_by: ids.userAnna,
          acted_at: doneAt,
          effect: mockEffect(doneAt, 5, 1, 14, now),
        }),
      ],
    },
  ];
}
