// Aggregaten voor de nep-API, berekend uit de nagebootste gebeurtenissen (zelfde vorm als TrendSeries).
import type { Schemas } from "../api/client";
import { emptySeries } from "../lib/trends";

export { emptySeries, sumSeries } from "../lib/trends";

type Series = Schemas["TrendSeries"];
type StoredEvent = Schemas["StoredEvent"];

const dayKey = (ts: string) => {
  const d = new Date(ts);
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
};

/** Telt alle gebeurtenissen in één reeks. */
export function computeSeries(events: StoredEvent[], periodStart: string): Series {
  const series = emptySeries(periodStart);
  let duration = 0;
  const seenCategoryPerDay = new Set<string>();
  const steps = new Map<string, NonNullable<Series["caretaker_help_by_step"]>[number]>();
  for (const event of events) {
    if (event.type === "gesprek_samenvatting" && event.summary) {
      const s = event.summary;
      series.help_conversations++;
      if (s.urgent) series.urgent++;
      series.misunderstandings += s.misunderstandings;
      duration += s.duration_s;
      series.by_category![s.category] = (series.by_category![s.category] ?? 0) + 1;
      series.by_outcome![s.outcome] = (series.by_outcome![s.outcome] ?? 0) + 1;
      series.by_hour![new Date(s.started_at).getHours()]!++;
      const key = `${dayKey(s.started_at)}|${s.category}`;
      if (seenCategoryPerDay.has(key)) {
        series.repeated_questions![s.category] = (series.repeated_questions![s.category] ?? 0) + 1;
      }
      seenCategoryPerDay.add(key);
    } else if (event.type === "uitnodiging") {
      series.activities_started++;
    } else if (event.type === "afgerond") {
      series.activities_completed++;
    } else if (event.type === "hulp_begeleider") {
      series.caretaker_help = (series.caretaker_help ?? 0) + 1;
      const key = `${event.activity ?? ""}|${event.step ?? ""}`;
      const entry = steps.get(key) ?? { activity: event.activity ?? "", step: event.step ?? null, count: 0, by_kind: {} };
      entry.count++;
      const kind = event.detail || "onbekend";
      entry.by_kind![kind] = (entry.by_kind![kind] ?? 0) + 1;
      steps.set(key, entry);
    }
  }
  series.avg_duration_s = series.help_conversations ? Math.round(duration / series.help_conversations) : null;
  series.caretaker_help_by_step = [...steps.values()].sort((a, b) => b.count - a.count);
  return series;
}

export function inRange(events: StoredEvent[], from: Date, to: Date): StoredEvent[] {
  return events.filter((e) => {
    const t = Date.parse(e.ts);
    return t >= from.getTime() && t < to.getTime();
  });
}

function startOfDay(d: Date): Date {
  return new Date(d.getFullYear(), d.getMonth(), d.getDate());
}

function localDate(d: Date): string {
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
}

/** Reeksen per dag of per week (maandag) binnen [from, to). */
export function bucketSeries(events: StoredEvent[], from: Date, to: Date, granularity: "dag" | "week"): Series[] {
  const out: Series[] = [];
  let cursor = startOfDay(from);
  if (granularity === "week") {
    const day = cursor.getDay() || 7;
    cursor.setDate(cursor.getDate() - (day - 1));
  }
  while (cursor < to) {
    const next = new Date(cursor);
    next.setDate(next.getDate() + (granularity === "dag" ? 1 : 7));
    const start = cursor < from ? from : cursor;
    out.push(computeSeries(inRange(events, start, next < to ? next : to), localDate(cursor)));
    cursor = next;
  }
  return out;
}

