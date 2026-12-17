// AI-weekoverzichten per cliënt: samenvatting en signalen met de cijfers waarop ze rusten.
import { useEffect } from "react";
import type { Schemas } from "../../api/client";
import { budgetTexts, isBudgetOp } from "../../api/budget";
import { unwrap, useAction, useLoad } from "../../api/useApi";
import { useAuth } from "../../auth/AuthContext";
import { usePermissions } from "../../auth/permissions";
import { ActionFeedback, Badge, DemoAnalysisLabel, LoadGate, Section, isDemoAnalysis } from "../../components/ui";
import { formatDate } from "../../lib/format";

const kindLabels: Record<Schemas["Signal"]["kind"], { label: string; tone: "info" | "let-op" | "goed" | "neutraal" }> = {
  meer: { label: "Meer", tone: "info" },
  minder: { label: "Minder", tone: "info" },
  nieuw: { label: "Nieuw", tone: "info" },
  aandacht: { label: "Aandacht", tone: "let-op" },
  positief: { label: "Positief", tone: "goed" },
};

const trendWords: Record<Schemas["DigestPattern"]["trend"], string> = { stijgend: "neemt toe", dalend: "neemt af", gelijk: "gelijk" };

/** Nieuwe patronen en openstaande suggesties in een weekoverzicht (vaste gegevens, niet van de AI). */
function DigestPatterns({ digest }: { digest: Schemas["Digest"] }) {
  const fresh = digest.new_patterns ?? [];
  const open = digest.open_suggestions ?? [];
  if (fresh.length === 0 && open.length === 0) return null;
  return (
    <div className="digest-patterns">
      {fresh.length > 0 && (
        <>
          <h4>Nieuwe patronen</h4>
          <ul>
            {fresh.map((p) => (
              <li key={p.pattern_id}>
                {p.label}: {p.occurrences} keer, {trendWords[p.trend]}
              </li>
            ))}
          </ul>
        </>
      )}
      {open.length > 0 && (
        <>
          <h4>Openstaande suggesties</h4>
          <ul>
            {open.map((s) => (
              <li key={s.suggestion_id}>
                {s.text} <span className="muted small">({s.pattern_label})</span>
              </li>
            ))}
          </ul>
        </>
      )}
    </div>
  );
}

/** Maandag van de vorige week, als datum (JJJJ-MM-DD). */
export function lastMonday(now = new Date()): string {
  const d = new Date(now.getFullYear(), now.getMonth(), now.getDate());
  const day = d.getDay() || 7;
  d.setDate(d.getDate() - (day - 1) - 7);
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
}

export function Digests({ clientId, pollMs = 2000 }: { clientId: string; pollMs?: number }) {
  const { api } = useAuth();
  const { canEdit } = usePermissions();
  const digests = useLoad(() => api.GET("/v1/trends/clients/{clientId}/digests", { params: { path: { clientId } } }), [api, clientId]);
  const action = useAction();
  const busy = digests.data?.items.some((d) => d.status === "bezig");
  const reload = digests.reload;

  // Zolang er een overzicht wordt gemaakt, af en toe opnieuw kijken.
  useEffect(() => {
    if (!busy) return;
    const timer = setInterval(() => void reload(), pollMs);
    return () => clearInterval(timer);
  }, [busy, reload, pollMs]);

  async function generate() {
    const ok = await action.run(async () => {
      try {
        return await unwrap(api.POST("/v1/trends/clients/{clientId}/digests", { params: { path: { clientId } }, body: { period_start: lastMonday() } }));
      } catch (err) {
        // Budget op (402): een duidelijke uitleg in plaats van de technische melding.
        throw isBudgetOp(err) ? new Error(budgetTexts.weekoverzicht) : err;
      }
    }, "Het weekoverzicht van vorige week wordt gemaakt.");
    if (ok) await digests.reload();
  }

  return (
    <Section
      title="Weekoverzichten"
      actions={
        canEdit && (
          <button type="button" className="secondary" onClick={() => void generate()} disabled={action.busy || busy}>
            Overzicht van vorige week maken
          </button>
        )
      }
    >
      <ActionFeedback action={action} />
      <LoadGate state={digests}>
        {(data) =>
          data.items.length === 0 ? (
            <p className="muted">Nog geen weekoverzichten.</p>
          ) : (
            <ul className="stack plain">
              {data.items.map((d) => (
                <li key={d.id} className="digest">
                  <h3>
                    Week van {formatDate(d.period_start)} t/m {formatDate(d.period_end)}
                  </h3>
                  {d.status === "bezig" && <p role="status">Wordt gemaakt…</p>}
                  {d.status === "mislukt" && <p className="error">Maken is mislukt. Probeer het later opnieuw.</p>}
                  {d.status === "klaar" && (
                    <>
                      <p>{d.summary}</p>
                      {d.signals && d.signals.length > 0 && (
                        <ul className="signals">
                          {d.signals.map((s, i) => (
                            <li key={i}>
                              <Badge tone={kindLabels[s.kind].tone}>{kindLabels[s.kind].label}</Badge> {s.text}
                              {s.evidence.length > 0 && <div className="muted small">Op basis van: {s.evidence.join("; ")}</div>}
                            </li>
                          ))}
                        </ul>
                      )}
                      <DigestPatterns digest={d} />
                      {isDemoAnalysis(d.model) ? <DemoAnalysisLabel /> : d.model && <p className="muted small">Gemaakt met {d.model}.</p>}
                    </>
                  )}
                </li>
              ))}
            </ul>
          )
        }
      </LoadGate>
    </Section>
  );
}
