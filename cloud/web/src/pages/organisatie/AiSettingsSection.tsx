// AI-instellingen van de organisatie (modellen per taak, budget) en het gebruik van de afgelopen 30 dagen.
import { useState, type FormEvent } from "react";
import type { Schemas } from "../../api/client";
import { unwrap, useAction, useLoad } from "../../api/useApi";
import { useAuth } from "../../auth/AuthContext";
import { usePermissions } from "../../auth/permissions";
import { ActionFeedback, Field, LoadGate, Section } from "../../components/ui";
import { formatNumber } from "../../lib/format";

type Task = Schemas["AiModel"]["tasks"][number];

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
  const models = useLoad(() => api.GET("/v1/ai/models"), [api]);
  const usage = useLoad(
    () =>
      api.GET("/v1/ai/usage", {
        params: { query: { group_by: "doel", from: new Date(Date.now() - 30 * 86_400_000).toISOString() } },
      }),
    [api],
  );
  const action = useAction();
  const [draft, setDraft] = useState<Schemas["AiSettingsInput"] | null>(null);

  async function save(event: FormEvent) {
    event.preventDefault();
    if (!draft) return;
    const saved = await action.run(() => unwrap(api.PUT("/v1/ai/settings", { body: draft })), "AI-instellingen opgeslagen.");
    if (saved) {
      settings.setData(saved);
      setDraft(null);
    }
  }

  const optionsFor = (task: Task, current: string) => {
    const list = (models.data?.items ?? []).filter((m) => m.tasks.includes(task));
    if (!list.some((m) => m.id === current)) list.unshift({ id: current, tasks: [task] });
    return list;
  };

  return (
    <Section title="AI voor de hulpknop">
      <p className="muted">
        Gesprekken lopen via de AI-gateway van het platform, altijd zonder opslag bij de aanbieder. Transcripties en
        herinneringen blijven op de slingbag; de cloud krijgt per gesprek alleen een korte samenvatting.
      </p>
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
                <Field label="Maandbudget in euro (leeg = geen grens)" error={action.fields.monthly_budget_eur}>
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
              </div>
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
                  <dt>Maandbudget</dt>
                  <dd>{data.monthly_budget_eur == null ? "Geen grens" : `€ ${formatNumber(data.monthly_budget_eur)}`}</dd>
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
