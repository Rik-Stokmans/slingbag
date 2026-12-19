// Grafieken voor één reeks (organisatie of cliënt), met de vorige periode ernaast.
import type { Schemas } from "../../api/client";
import { BarList, ColumnChart, StatTile, type Datum } from "../../components/charts";
import { categoryLabels, formatDuration, helpKindLabels, outcomeLabels } from "../../lib/format";

type Series = Schemas["TrendSeries"];

function fromRecord(current: Record<string, number> | undefined, previous: Record<string, number> | undefined, labels: Record<string, string>): Datum[] {
  const keys = new Set([...Object.keys(current ?? {}), ...Object.keys(previous ?? {})]);
  return [...keys]
    .map((key) => ({ key, label: labels[key] ?? key, value: current?.[key] ?? 0, previous: previous?.[key] ?? 0 }))
    .sort((a, b) => b.value - a.value || b.previous - a.previous);
}

export function stepData(series: Series, activityNames: Record<string, string> = {}): Datum[] {
  return (series.caretaker_help_by_step ?? []).slice(0, 10).map((s) => ({
    key: `${s.activity}|${s.step ?? ""}`,
    label: `${activityNames[s.activity] ?? s.activity}${s.step != null ? `, stap ${s.step + 1}` : ""}`,
    value: s.count,
    detail: Object.entries(s.by_kind ?? {})
      .map(([k, v]) => `${helpKindLabels[k] ?? k}: ${v}`)
      .join(", "),
  }));
}

export function TrendStats({ current, previous }: { current: Series; previous: Series | undefined }) {
  return (
    <div className="stats" role="list" aria-label="Kerncijfers">
      <div role="listitem">
        <StatTile label="Hulpknopgesprekken" value={current.help_conversations} previous={previous?.help_conversations} />
      </div>
      <div role="listitem">
        <StatTile label="Met spoed" value={current.urgent} previous={previous?.urgent} higherIsConcern />
      </div>
      <div role="listitem">
        <StatTile label="Keer niet verstaan" value={current.misunderstandings} previous={previous?.misunderstandings} higherIsConcern />
      </div>
      <div role="listitem">
        <StatTile label="Gemiddelde duur" value={current.avg_duration_s} previous={previous?.avg_duration_s} format={(v) => formatDuration(v)} />
      </div>
      <div role="listitem">
        <StatTile label="Activiteiten gestart" value={current.activities_started} previous={previous?.activities_started} />
      </div>
      <div role="listitem">
        <StatTile label="Activiteiten afgerond" value={current.activities_completed} previous={previous?.activities_completed} />
      </div>
      <div role="listitem">
        <StatTile label="Begeleiderhulp" value={current.caretaker_help ?? 0} previous={previous?.caretaker_help} higherIsConcern />
      </div>
    </div>
  );
}

export function TrendCharts({ current, previous, activityNames }: { current: Series; previous: Series | undefined; activityNames?: Record<string, string> }) {
  const hours: Datum[] = (current.by_hour ?? Array.from({ length: 24 }, () => 0)).map((value, hour) => ({
    key: String(hour),
    label: `${hour}`,
    value,
    previous: previous?.by_hour?.[hour] ?? 0,
  }));
  const hasPrevious = Boolean(previous);
  return (
    <div className="chart-grid">
      <ColumnChart
        title="Hulpvragen per uur van de dag"
        description="Aantal hulpknopgesprekken per uur (0 = middernacht)."
        data={hours.map((h) => ({ ...h, label: `${h.label}:00` }))}
        unit="gesprekken"
        labelEvery={3}
        showPrevious={hasPrevious}
      />
      <BarList title="Onderwerpen" data={fromRecord(current.by_category, previous?.by_category, categoryLabels)} unit="gesprekken" showPrevious={hasPrevious} />
      <BarList title="Uitkomsten" data={fromRecord(current.by_outcome, previous?.by_outcome, outcomeLabels)} unit="gesprekken" showPrevious={hasPrevious} />
      <BarList
        title="Herhaalde vragen"
        description="Gesprekken over een onderwerp dat dezelfde dag al eerder aan bod kwam."
        data={fromRecord(current.repeated_questions, previous?.repeated_questions, categoryLabels)}
        unit="keer herhaald"
        showPrevious={hasPrevious}
        empty="Geen herhaalde vragen in deze periode (of de API levert dit cijfer nog niet)."
      />
      <BarList
        title="Begeleiderhulp per stap"
        description="Waar een begeleider iets zei, voordeed of overnam. Laat zien welke stappen lastig zijn."
        data={stepData(current, activityNames)}
        unit="keer"
        empty="Geen begeleiderhulp gemarkeerd in deze periode."
      />
    </div>
  );
}
