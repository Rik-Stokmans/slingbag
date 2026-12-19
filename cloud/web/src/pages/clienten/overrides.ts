// Aanpassingen per cliënt berekenen: alleen de velden die afwijken van de sjabloonversie gaan mee.
// De API vervangt per veld, dus zodra één stap afwijkt, gaat de hele lijst stappen mee.
import type { Schemas } from "../../api/client";

type Content = Schemas["ActivityContent"];
type Overrides = Schemas["ActivityOverrides"];

const norm = (s: string | null | undefined) => (s ?? "").trim();

export function stepDiffers(a: Schemas["Step"] | undefined, b: Schemas["Step"] | undefined): boolean {
  return norm(a?.tekst) !== norm(b?.tekst) || norm(a?.kort) !== norm(b?.kort);
}

export function buildOverrides(base: Content, edited: Content, previous: Overrides = {}): Overrides {
  const out: Overrides = {};
  if (norm(edited.naam) !== norm(base.naam)) out.naam = edited.naam.trim();
  if (norm(edited.uitnodiging.tekst) !== norm(base.uitnodiging.tekst)) out.uitnodiging = { tekst: edited.uitnodiging.tekst.trim(), opname: null };
  if (norm(edited.afsluiting?.tekst) !== norm(base.afsluiting?.tekst)) {
    out.afsluiting = norm(edited.afsluiting?.tekst) ? { tekst: edited.afsluiting!.tekst.trim(), opname: null } : null;
  }
  const stepsChanged =
    edited.stappen.length !== base.stappen.length || edited.stappen.some((step, i) => stepDiffers(step, base.stappen[i]));
  if (stepsChanged) {
    out.stappen = edited.stappen.map((s) => {
      const kort = norm(s.kort);
      return { tekst: s.tekst.trim(), opname: null, ...(kort ? { kort } : {}) };
    });
  }
  // De Engelse versie past deze editor niet aan; een bestaande aanpassing blijft staan.
  if (previous.en !== undefined) out.en = previous.en;
  return out;
}
