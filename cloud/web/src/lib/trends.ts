// Rekenhulpjes voor trendreeksen (TrendSeries uit de API): optellen en een lege reeks.
import type { Schemas } from "../api/client";

type Series = Schemas["TrendSeries"];

export function emptySeries(periodStart: string): Series {
  return {
    period_start: periodStart,
    help_conversations: 0,
    urgent: 0,
    misunderstandings: 0,
    avg_duration_s: null,
    activities_started: 0,
    activities_completed: 0,
    caretaker_help: 0,
    by_category: {},
    by_outcome: {},
    by_hour: Array.from({ length: 24 }, () => 0),
    repeated_questions: {},
    caretaker_help_by_step: [],
  };
}

export function sumSeries(list: Series[], periodStart: string): Series {
  const total = emptySeries(periodStart);
  let weighted = 0;
  const steps = new Map<string, NonNullable<Series["caretaker_help_by_step"]>[number]>();
  for (const s of list) {
    total.help_conversations += s.help_conversations;
    total.urgent += s.urgent;
    total.misunderstandings += s.misunderstandings;
    total.activities_started += s.activities_started;
    total.activities_completed += s.activities_completed;
    total.caretaker_help = (total.caretaker_help ?? 0) + (s.caretaker_help ?? 0);
    weighted += (s.avg_duration_s ?? 0) * s.help_conversations;
    for (const [k, v] of Object.entries(s.by_category ?? {})) total.by_category![k] = (total.by_category![k] ?? 0) + v;
    for (const [k, v] of Object.entries(s.by_outcome ?? {})) total.by_outcome![k] = (total.by_outcome![k] ?? 0) + v;
    for (const [k, v] of Object.entries(s.repeated_questions ?? {}))
      total.repeated_questions![k] = (total.repeated_questions![k] ?? 0) + v;
    (s.by_hour ?? []).forEach((v, i) => (total.by_hour![i]! += v));
    for (const step of s.caretaker_help_by_step ?? []) {
      const key = `${step.activity}|${step.step ?? ""}`;
      const entry = steps.get(key) ?? { activity: step.activity, step: step.step, count: 0, by_kind: {} };
      entry.count += step.count;
      for (const [k, v] of Object.entries(step.by_kind ?? {})) entry.by_kind![k] = (entry.by_kind![k] ?? 0) + v;
      steps.set(key, entry);
    }
  }
  total.avg_duration_s = total.help_conversations ? Math.round(weighted / total.help_conversations) : null;
  total.caretaker_help_by_step = [...steps.values()].sort((a, b) => b.count - a.count);
  return total;
}
