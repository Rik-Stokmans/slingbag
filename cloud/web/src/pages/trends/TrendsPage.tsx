// Trends: hoe wordt de hulpknop gebruikt, per organisatie of per cliënt, vergeleken met de vorige
// periode. Met AI-weekoverzichten per cliënt en een vraagbox. Alles zijn signalen, geen diagnoses.
import { useMemo } from "react";
import { Link, useSearchParams } from "react-router";
import type { Schemas } from "../../api/client";
import { useLoad } from "../../api/useApi";
import { useAuth } from "../../auth/AuthContext";
import { ColumnChart, type Datum } from "../../components/charts";
import { Badge, Field, LoadGate, PageHeader, Section } from "../../components/ui";
import { formatDate, formatDayMonth, formatNumber } from "../../lib/format";
import { sumSeries } from "../../lib/trends";
import { Digests } from "./Digests";
import { OrgPatterns } from "./Patterns";
import { QuestionBox } from "./QuestionBox";
import { TrendCharts, TrendStats } from "./TrendCharts";

const periods = [
  { days: 7, label: "Laatste 7 dagen" },
  { days: 28, label: "Laatste 4 weken" },
  { days: 90, label: "Laatste 3 maanden" },
] as const;

export interface Range {
  from: string;
  to: string;
  prevFrom: string;
}

/** Huidige periode tot nu, en de even lange periode daarvoor (om te vergelijken). */
export function periodRange(days: number, now = new Date()): Range {
  const to = new Date(now);
  const from = new Date(to.getTime() - days * 86_400_000);
  const prevFrom = new Date(from.getTime() - days * 86_400_000);
  return { from: from.toISOString(), to: to.toISOString(), prevFrom: prevFrom.toISOString() };
}

export function TrendsPage() {
  const { api } = useAuth();
  const [search, setSearch] = useSearchParams();
  const clientId = search.get("client") ?? "";
  const days = Number(search.get("dagen")) || 28;
  const location = search.get("locatie") ?? "";
  // Eén keer per keuze vastleggen, zodat de periode niet bij elke render verschuift.
  const range = useMemo(() => periodRange(days), [days]);
  const clients = useLoad(() => api.GET("/v1/clients"), [api]);
  const locations = useLoad(() => api.GET("/v1/locations"), [api]);
  const client = clients.data?.items.find((c) => c.id === clientId);

  function update(key: string, value: string) {
    const next = new URLSearchParams(search);
    if (value) next.set(key, value);
    else next.delete(key);
    setSearch(next, { replace: true });
  }

  return (
    <section className="page">
      <PageHeader
        title="Trends"
        intro="Hoe de hulpknop en de activiteiten worden gebruikt. De cijfers komen uit korte samenvattingen per gesprek; gesprekken zelf blijven op de slingbag."
      />
      <p className="signal-note" role="note">
        Dit zijn <strong>signalen, geen diagnoses</strong>. Een verandering kan veel oorzaken hebben (een nieuwe activiteit, een
        drukke week, een andere begeleider). Gebruik ze als aanleiding voor een gesprek met het team, de cliënt of familie.
      </p>

      <Section title="Wat wil je zien?">
        <div className="filters">
          <Field label="Voor wie">
            {(p) => (
              <select {...p} value={clientId} onChange={(e) => update("client", e.target.value)}>
                <option value="">Hele organisatie</option>
                {clients.data?.items.map((c) => (
                  <option key={c.id} value={c.id}>
                    {c.display_name} ({c.code})
                  </option>
                ))}
              </select>
            )}
          </Field>
          <Field label="Periode" hint="Vergeleken met de even lange periode ervoor.">
            {(p) => (
              <select {...p} value={days} onChange={(e) => update("dagen", e.target.value === "28" ? "" : e.target.value)}>
                {periods.map((x) => (
                  <option key={x.days} value={x.days}>
                    {x.label}
                  </option>
                ))}
              </select>
            )}
          </Field>
          {!clientId && (
            <Field label="Locatie">
              {(p) => (
                <select {...p} value={location} onChange={(e) => update("locatie", e.target.value)}>
                  <option value="">Alle locaties</option>
                  {locations.data?.items.map((l) => (
                    <option key={l.id} value={l.id}>
                      {l.name}
                    </option>
                  ))}
                </select>
              )}
            </Field>
          )}
        </div>
      </Section>

      {clientId ? (
        <ClientTrends key={`${clientId}-${days}`} clientId={clientId} client={client} range={range} />
      ) : (
        <OrganisationTrends key={`${location}-${days}`} range={range} location={location} onPick={(id) => update("client", id)} />
      )}
    </section>
  );
}

function PeriodLine({ range }: { range: Range }) {
  return (
    <p className="muted small">
      {formatDate(range.from)} t/m {formatDate(range.to)}, vergeleken met {formatDate(range.prevFrom)} t/m {formatDate(range.from)} (lichte
      balken).
    </p>
  );
}

function OrganisationTrends({ range, location, onPick }: { range: Range; location: string; onPick: (clientId: string) => void }) {
  const { api } = useAuth();
  const loc = location ? { location_id: location } : {};
  const current = useLoad(() => api.GET("/v1/trends/overview", { params: { query: { from: range.from, to: range.to, ...loc } } }), [api, range, location]);
  const previous = useLoad(() => api.GET("/v1/trends/overview", { params: { query: { from: range.prevFrom, to: range.from, ...loc } } }), [api, range, location]);

  return (
    <>
      <Section title="Hele organisatie">
        <PeriodLine range={range} />
        <LoadGate state={current}>
          {(data) =>
            data.totals ? (
              <>
                <TrendStats current={data.totals} previous={previous.data?.totals} />
                <TrendCharts current={data.totals} previous={previous.data?.totals} />
              </>
            ) : (
              <p className="muted">Nog geen cijfers voor deze periode.</p>
            )
          }
        </LoadGate>
      </Section>
      <Section title="Per cliënt">
        <LoadGate state={current}>
          {(data) => <ClientTable rows={data.clients} onPick={onPick} />}
        </LoadGate>
      </Section>
      <OrgPatterns />
      <QuestionBox clientId={null} />
    </>
  );
}

function ClientTable({ rows, onPick }: { rows: Schemas["TrendOverview"]["clients"]; onPick: (clientId: string) => void }) {
  if (rows.length === 0) return <p className="muted">Geen cliënten in deze selectie.</p>;
  const sorted = [...rows].sort((a, b) => b.help_conversations - a.help_conversations);
  return (
    <div className="table-wrap">
      <table>
        <caption className="sr-only">Hulpknopgesprekken per cliënt</caption>
        <thead>
          <tr>
            <th scope="col">Cliënt</th>
            <th scope="col" className="num">
              Gesprekken
            </th>
            <th scope="col" className="num">
              Met spoed
            </th>
            <th scope="col" className="num">
              Verandering
            </th>
          </tr>
        </thead>
        <tbody>
          {sorted.map((r) => (
            <tr key={r.client_id}>
              <td>
                <button type="button" className="link-button" onClick={() => onPick(r.client_id)}>
                  {r.display_name ?? r.code}
                </button>{" "}
                <span className="muted small">{r.code}</span>
              </td>
              <td className="num">{r.help_conversations}</td>
              <td className="num">{r.urgent ? <Badge tone="let-op">{r.urgent}</Badge> : 0}</td>
              <td className="num">{formatChange(r.change_pct)}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

export function formatChange(pct: number | null | undefined): string {
  if (pct === null || pct === undefined) return "—";
  if (pct === 0) return "gelijk";
  return `${pct > 0 ? "+" : "−"}${formatNumber(Math.abs(pct))}%`;
}

function ClientTrends({ clientId, client, range }: { clientId: string; client: Schemas["Client"] | undefined; range: Range }) {
  const { api } = useAuth();
  const current = useLoad(
    () => api.GET("/v1/trends/clients/{clientId}/aggregates", { params: { path: { clientId }, query: { from: range.from, to: range.to, granularity: "dag" } } }),
    [api, clientId, range],
  );
  const previous = useLoad(
    () => api.GET("/v1/trends/clients/{clientId}/aggregates", { params: { path: { clientId }, query: { from: range.prevFrom, to: range.from, granularity: "dag" } } }),
    [api, clientId, range],
  );
  const activities = useLoad(() => api.GET("/v1/clients/{clientId}/activities", { params: { path: { clientId } } }), [api, clientId]);
  const activityNames = useMemo(
    () => Object.fromEntries((activities.data?.items ?? []).map((a) => [a.key, a.content.naam])),
    [activities.data],
  );
  const startDate = range.from.slice(0, 10);
  const total = current.data ? sumSeries(current.data.series, startDate) : undefined;
  const prevTotal = previous.data ? sumSeries(previous.data.series, range.prevFrom.slice(0, 10)) : undefined;

  const perDay: Datum[] = (current.data?.series ?? []).map((s) => ({ key: s.period_start, label: formatDayMonth(s.period_start), value: s.help_conversations }));

  return (
    <>
      <Section title={client ? `${client.display_name} (${client.code})` : "Cliënt"} actions={client && <Link to={`/clienten/${client.id}`}>Naar de cliënt</Link>}>
        <PeriodLine range={range} />
        <LoadGate state={current}>
          {() =>
            total && (
              <>
                <TrendStats current={total} previous={prevTotal} />
                {perDay.length > 1 && (
                  <ColumnChart
                    title="Hulpvragen per dag"
                    data={perDay}
                    unit="gesprekken"
                    labelEvery={Math.max(1, Math.ceil(perDay.length / 8))}
                  />
                )}
                <TrendCharts current={total} previous={prevTotal} activityNames={activityNames} />
              </>
            )
          }
        </LoadGate>
      </Section>
      <Digests clientId={clientId} />
      <QuestionBox clientId={clientId} clientName={client?.display_name} />
    </>
  );
}
