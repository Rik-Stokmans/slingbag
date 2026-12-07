// AI-instellingen van de organisatie (modellen per taak, zonder dataopslag, budget, bewaartermijn van
// transcripten) en het gebruik van de afgelopen 30 dagen. De bewaartermijn hoort bij de organisatie
// (PATCH /v1/org); de rest bij de AI-instellingen (PUT /v1/ai/settings).
import { useState, type FormEvent } from "react";
import { notifyBudgetChanged, useAiBudget, type AiBudgetStatus } from "../../api/budget";
import type { Schemas } from "../../api/client";
import { unwrap, useAction, useLoad } from "../../api/useApi";
import { useAuth } from "../../auth/AuthContext";
import { usePermissions } from "../../auth/permissions";
import { ActionFeedback, Field, LoadGate, Section } from "../../components/ui";
import { formatNumber } from "../../lib/format";

type Task = Schemas["AiModel"]["tasks"][number];

/** Concept in het formulier: de AI-instellingen plus de bewaartermijn van de organisatie. */
type Draft = Schemas["AiSettingsInput"] & { transcript_bewaartermijn_dagen: number };

const modelFields: { key: keyof Schemas["AiSettingsInput"]; task: Task; label: string }[] = [
  { key: "chat_model", task: "gesprek", label: "Gesprek (hulpknop)" },
  { key: "memory_model", task: "geheugen", label: "Herinneringen bijwerken" },
  { key: "transcription_model", task: "transcriptie", label: "Spraak naar tekst" },
  { key: "speech_model", task: "spraak", label: "Tekst naar spraak" },
  { key: "trends_model", task: "trends", label: "Trends (weekoverzicht en vragen)" },
];

const usageLabels: Record<string, string> = {
  gesprek: "Gesprek",
  transcriptie: "Spraak naar tekst",
  spraak: "Tekst naar spraak",
  geheugen: "Herinneringen",
  trends: "Trends",
  vulzin: "Vulzinnen",
};

export function AiSettingsSection() {
  const { api } = useAuth();
  const { isAdmin } = usePermissions();
  const settings = useLoad(() => api.GET("/v1/ai/settings"), [api]);
  const org = useLoad(() => api.GET("/v1/org"), [api]);
  const budget = useAiBudget(isAdmin);
  const models = useLoad(() => api.GET("/v1/ai/models"), [api]);
  const usage = useLoad(
    () =>
      api.GET("/v1/ai/usage", {
        params: { query: { group_by: "doel", from: new Date(Date.now() - 30 * 86_400_000).toISOString() } },
      }),
    [api],
  );
  const action = useAction();
  const [draft, setDraft] = useState<Draft | null>(null);
  const retention = org.data?.transcript_bewaartermijn_dagen;

  async function save(event: FormEvent) {
    event.preventDefault();
    if (!draft) return;
    const { transcript_bewaartermijn_dagen: days, ...body } = draft;
    const saved = await action.run(async () => {
      const result = await unwrap(api.PUT("/v1/ai/settings", { body }));
      if (days !== retention) {
        const updated = await unwrap(api.PATCH("/v1/org", { body: { transcript_bewaartermijn_dagen: days } }));
        org.setData(updated);
      }
      return result;
    }, "AI-instellingen opgeslagen.");
    if (saved) {
      settings.setData(saved);
      setDraft(null);
      notifyBudgetChanged();
    }
  }

  const optionsFor = (task: Task, current: string) => {
    const list = (models.data?.items ?? []).filter((m) => m.tasks.includes(task));
    if (!list.some((m) => m.id === current)) list.unshift({ id: current, tasks: [task] });
    return list;
  };

  return (
    <Section title="AI voor de hulpknop" id="ai-instellingen">
      <p className="muted">
        Zodra een slingbag gekoppeld is, lopen de gesprekken van de hulpknop via de AI-gateway van het platform. De gateway
        gebruikt alleen aanbieders die niets bewaren en logt of bewaart de inhoud van gesprekken niet. Herinneringen blijven op
        de slingbag. De cloud krijgt per gesprek een korte samenvatting; letterlijke transcripten alleen bij cliënten waarvoor
        een beheerder ‘Transcripten delen’ heeft aangezet.
      </p>
      {isAdmin && budget.data && <BudgetStatus status={budget.data} />}
      <LoadGate state={settings}>
        {(data) =>
          draft ? (
            <form onSubmit={save} className="inline-form" aria-label="AI-instellingen wijzigen">
              <div className="grid-2">
                {modelFields.map((f) => (
                  <Field key={f.key} label={f.label} error={action.fields[f.key]}>
                    {(p) => (
                      <select
                        {...p}
                        value={String(draft[f.key] ?? "")}
                        onChange={(e) => setDraft({ ...draft, [f.key]: e.target.value })}
                      >
                        {optionsFor(f.task, String(draft[f.key] ?? "")).map((m) => (
                          <option key={m.id} value={m.id}>
                            {m.label ?? m.id}
                          </option>
                        ))}
                      </select>
                    )}
                  </Field>
                ))}
                <Field label="Denkniveau" hint="Hoger is soms beter, maar trager en duurder.">
                  {(p) => (
                    <select
                      {...p}
                      value={draft.reasoning_effort}
                      onChange={(e) => setDraft({ ...draft, reasoning_effort: e.target.value as Schemas["AiSettings"]["reasoning_effort"] })}
                    >
                      <option value="minimal">Minimaal</option>
                      <option value="low">Laag</option>
                      <option value="medium">Gemiddeld</option>
                      <option value="high">Hoog</option>
                    </select>
                  )}
                </Field>
                <Field
                  label="Maandbudget in euro (leeg = geen grens)"
                  hint="Is het budget op, dan stoppen alleen de vraagbox en de automatische weekoverzichten. De hulpknop werkt door."
                  error={action.fields.monthly_budget_eur}
                >
                  {(p) => (
                    <input
                      {...p}
                      type="number"
                      min={0}
                      step={1}
                      value={draft.monthly_budget_eur ?? ""}
                      onChange={(e) => setDraft({ ...draft, monthly_budget_eur: e.target.value === "" ? null : Number(e.target.value) })}
                    />
                  )}
                </Field>
                <Field
                  label="Bewaartermijn transcripten (dagen)"
                  hint="Gedeelde transcripten worden daarna automatisch verwijderd. Tussen 1 en 90 dagen."
                  error={action.fields.transcript_bewaartermijn_dagen}
                >
                  {(p) => (
                    <input
                      {...p}
                      type="number"
                      min={1}
                      max={90}
                      step={1}
                      value={draft.transcript_bewaartermijn_dagen}
                      onChange={(e) => setDraft({ ...draft, transcript_bewaartermijn_dagen: Number(e.target.value) })}
                    />
                  )}
                </Field>
              </div>
              <label className="checkbox">
                <input
                  type="checkbox"
                  checked={draft.zdr_only ?? true}
                  onChange={(e) => setDraft({ ...draft, zdr_only: e.target.checked })}
                />
                Alleen aanbieders zonder dataopslag (ZDR)
              </label>
              {draft.zdr_only === false && (
                <p className="warning small" role="note">
                  Zonder deze instelling mogen aanbieders gesprekken van de hulpknop tijdelijk bewaren. Aanbieders die
                  gesprekken gebruiken om te trainen blijven uitgesloten. Deze wijziging komt apart in het auditlog.
                </p>
              )}
              <div className="actions">
                <button type="submit" disabled={action.busy}>
                  Opslaan
                </button>
                <button type="button" className="secondary" onClick={() => setDraft(null)}>
                  Annuleren
                </button>
              </div>
            </form>
          ) : (
            <div>
              <dl className="facts">
                {modelFields.map((f) => (
                  <div key={f.key} className="fact">
                    <dt>{f.label}</dt>
                    <dd>{models.data?.items.find((m) => m.id === data[f.key as keyof Schemas["AiSettings"]])?.label ?? String(data[f.key as keyof Schemas["AiSettings"]])}</dd>
                  </div>
                ))}
                <div className="fact">
                  <dt>Alleen aanbieders zonder dataopslag (ZDR)</dt>
                  <dd>{data.zdr_only ? "Aan" : "Uit: aanbieders mogen gesprekken tijdelijk bewaren"}</dd>
                </div>
                <div className="fact">
                  <dt>Maandbudget</dt>
                  <dd>{data.monthly_budget_eur == null ? "Geen grens" : `€ ${formatNumber(data.monthly_budget_eur, 2)}`}</dd>
                </div>
                <div className="fact">
                  <dt>Bewaartermijn transcripten</dt>
                  <dd>{retention == null ? "—" : `${retention} dagen`}</dd>
                </div>
              </dl>
              {isAdmin && (
                <button
                  type="button"
                  className="secondary"
                  onClick={() =>
                    setDraft({
                      chat_model: data.chat_model,
                      memory_model: data.memory_model,
                      transcription_model: data.transcription_model,
                      speech_model: data.speech_model,
                      trends_model: data.trends_model,
                      reasoning_effort: data.reasoning_effort,
                      monthly_budget_eur: data.monthly_budget_eur ?? null,
                      zdr_only: data.zdr_only,
                      transcript_bewaartermijn_dagen: retention ?? 30,
                    })
                  }
                >
                  AI-instellingen wijzigen
                </button>
              )}
            </div>
          )
        }
      </LoadGate>
      <ActionFeedback action={action} />
      <h3>Gebruik in de afgelopen 30 dagen</h3>
      <LoadGate state={usage}>
        {(data) => (
          <div className="table-wrap">
            <table>
              <thead>
                <tr>
                  <th scope="col">Onderdeel</th>
                  <th scope="col" className="num">
                    Aanroepen
                  </th>
                  <th scope="col" className="num">
                    Gem. wachttijd
                  </th>
                  <th scope="col" className="num">
                    Kosten (USD)
                  </th>
                </tr>
              </thead>
              <tbody>
                {data.rows.map((row) => (
                  <tr key={row.key}>
                    <th scope="row">{usageLabels[row.key] ?? row.key}</th>
                    <td className="num">{formatNumber(row.calls)}</td>
                    <td className="num">{row.avg_latency_ms == null ? "—" : `${formatNumber(row.avg_latency_ms / 1000, 1)} s`}</td>
                    <td className="num">{formatNumber(row.cost_usd, 2)}</td>
                  </tr>
                ))}
              </tbody>
              <tfoot>
                <tr>
                  <th scope="row">Totaal</th>
                  <td />
                  <td />
                  <td className="num">{formatNumber(data.total_cost_usd, 2)}</td>
                </tr>
              </tfoot>
            </table>
          </div>
        )}
      </LoadGate>
    </Section>
  );
}

function BudgetStatus({ status }: { status: AiBudgetStatus }) {
  const spent = status.spent_eur ?? 0;
  if (status.limit_eur == null) {
    return <p className="small">Deze maand uitgegeven: € {formatNumber(spent, 2)}. Er is geen maandbudget ingesteld.</p>;
  }
  return (
    <p className={status.exceeded ? "warning" : "small"} role={status.exceeded ? "status" : undefined}>
      Deze maand uitgegeven: € {formatNumber(spent, 2)} van € {formatNumber(status.limit_eur, 2)}.
      {status.exceeded && " Het budget is op: de vraagbox, de automatische weekoverzichten en nieuwe suggesties bij patronen staan stil. De hulpknop werkt door."}
    </p>
  );
}
