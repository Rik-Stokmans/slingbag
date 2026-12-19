// Datums, tijden en getallen in het Nederlands.

const dateTime = new Intl.DateTimeFormat("nl-NL", { dateStyle: "medium", timeStyle: "short" });
const dateOnly = new Intl.DateTimeFormat("nl-NL", { day: "numeric", month: "short", year: "numeric" });
const dayMonth = new Intl.DateTimeFormat("nl-NL", { day: "numeric", month: "short" });
const relative = new Intl.RelativeTimeFormat("nl", { numeric: "auto" });

export function formatDateTime(value: string | null | undefined): string {
  if (!value) return "—";
  const d = new Date(value);
  return Number.isNaN(d.getTime()) ? "—" : dateTime.format(d);
}

export function formatDate(value: string | null | undefined): string {
  if (!value) return "—";
  const d = new Date(value.length === 10 ? `${value}T12:00:00` : value);
  return Number.isNaN(d.getTime()) ? "—" : dateOnly.format(d);
}

export function formatDayMonth(value: string): string {
  const d = new Date(value.length === 10 ? `${value}T12:00:00` : value);
  return Number.isNaN(d.getTime()) ? value : dayMonth.format(d);
}

/** "3 minuten geleden", "gisteren" … */
export function formatRelative(value: string | null | undefined, now = Date.now()): string {
  if (!value) return "nooit";
  const diff = (new Date(value).getTime() - now) / 1000;
  const abs = Math.abs(diff);
  if (abs < 45) return "zojuist";
  if (abs < 3600) return relative.format(Math.round(diff / 60), "minute");
  if (abs < 86_400) return relative.format(Math.round(diff / 3600), "hour");
  return relative.format(Math.round(diff / 86_400), "day");
}

export function formatNumber(value: number | null | undefined, digits = 0): string {
  if (value === null || value === undefined || Number.isNaN(value)) return "—";
  return value.toLocaleString("nl-NL", { minimumFractionDigits: digits, maximumFractionDigits: digits });
}

export function formatDuration(seconds: number | null | undefined): string {
  if (seconds === null || seconds === undefined) return "—";
  const m = Math.floor(seconds / 60);
  const s = Math.round(seconds % 60);
  return m ? `${m} min ${s} s` : `${s} s`;
}

export const weekdayShort = ["ma", "di", "wo", "do", "vr", "za", "zo"] as const;
export const weekdayLong = ["maandag", "dinsdag", "woensdag", "donderdag", "vrijdag", "zaterdag", "zondag"] as const;

/** "ma t/m vr", "elke dag" of "di, do, za". */
export function formatDays(days: number[]): string {
  const sorted = [...days].sort((a, b) => a - b);
  if (sorted.length === 7) return "elke dag";
  if (sorted.join() === "1,2,3,4,5") return "ma t/m vr";
  if (sorted.join() === "6,7") return "weekend";
  return sorted.map((d) => weekdayShort[d - 1]).join(", ");
}

export const categoryLabels: Record<string, string> = {
  activiteit: "Activiteit",
  orientatie: "Oriëntatie (dag, tijd, plaats)",
  herinnering: "Herinnering",
  gezelschap: "Gezelschap",
  praktisch: "Praktisch",
  gezondheid: "Gezondheid",
  onrust: "Onrust",
  begeleider: "Begeleider gevraagd",
  technisch: "Technisch",
  overig: "Overig",
};

export const outcomeLabels: Record<string, string> = {
  opgelost: "Opgelost",
  activiteit_gestart: "Activiteit gestart",
  begeleider_ingeschakeld: "Begeleider ingeschakeld",
  doorverwezen_noodplan: "Noodplan gevolgd",
  afgebroken: "Afgebroken",
  niet_begrepen: "Niet begrepen",
  technische_fout: "Technische fout",
};

export const toestandLabels: Record<string, string> = {
  rust: "In rust",
  uitnodiging: "Nodigt uit",
  keuze: "Wacht op een keuze",
  zelfstandig: "Zelfstandig bezig",
  begeleiding: "Begeleidt een activiteit",
  pauze: "Pauze",
  afronden: "Rondt af",
  hulpgesprek: "In een hulpgesprek",
};

export const helpKindLabels: Record<string, string> = {
  aanwijzing: "Iets gezegd",
  voorgedaan: "Voorgedaan",
  overgenomen: "Overgenomen",
};

export const commandLabels: Record<string, string> = {
  volume: "Volume",
  hulp_begeleider: "Begeleiderhulp",
  profiel: "Profiel wisselen",
  uitnodigen: "Activiteit starten",
  stop: "Stoppen",
};

export const resultLabels: Record<string, string> = {
  ok: "Uitgevoerd",
  fout: "Fout",
  verlopen: "Verlopen",
  geweigerd: "Geweigerd",
};
