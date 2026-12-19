// Patronen en suggesties: vragen en hulpvragen die bij een cliënt steeds terugkomen, met praktische
// suggesties voor de begeleider. De begeleider markeert een suggestie als gedaan of niet nuttig; na
// "gedaan" laat de app zien of het patroon daarna minder vaak voorkwam. Signalen, geen diagnoses.
import { useId, useState } from "react";
import { Link } from "react-router";
import type { Schemas } from "../../api/client";
import { unwrap, useAction, useLoad, type LoadState } from "../../api/useApi";
import { useAuth } from "../../auth/AuthContext";
import { usePermissions } from "../../auth/permissions";
import { ActionFeedback, Badge, LoadGate, Section, SuccessMessage } from "../../components/ui";
import { formatDate } from "../../lib/format";

type Pattern = Schemas["Pattern"];
type Suggestion = Schemas["PatternSuggestion"];
type PatternList = Schemas["PatternList"];

const kindLabels: Record<Suggestion["kind"], string> = {
  label_foto: "Label of foto",
  vaste_plek: "Vaste plek",
  herinnering: "Herinnering in de planning",
  activiteit: "Stap-voor-stap-activiteit",
  zorgteam: "Bespreken met het zorgteam",
  overig: "Overig",
};

const trendLabels: Record<Pattern["trend"], { label: string; tone: "let-op" | "goed" | "neutraal" }> = {
  stijgend: { label: "Neemt toe", tone: "let-op" },
  dalend: { label: "Neemt af", tone: "goed" },
  gelijk: { label: "Gelijk", tone: "neutraal" },
};

export function PatternsNote() {
  return (
    <p className="signal-note" role="note">
      Dit zijn <strong>signalen, geen diagnoses</strong>. Een patroon laat zien dat dezelfde vraag vaak terugkomt; de suggesties zijn
      praktische ideeën om uit te proberen. Gaat het over gezondheid, bespreek het dan met het zorgteam of de huisarts.
    </p>
  );
}

function times(n: number): string {
  return n === 1 ? "1 keer" : `${n} keer`;
}

/** Werkt één suggestie bij in een geladen lijst met patronen. */
function replaceSuggestion(list: PatternList | undefined, next: Suggestion): PatternList | undefined {
  if (!list) return list;
  return {
    ...list,
    items: list.items.map((p) =>
      p.id === next.pattern_id ? { ...p, suggestions: p.suggestions.map((s) => (s.id === next.id ? next : s)) } : p,
    ),
  };
}

/** Sectie op de pagina van een cliënt. */
export function ClientPatterns({ clientId }: { clientId: string }) {
  const { api } = useAuth();
  const { canEdit } = usePermissions();
  const patterns = useLoad(() => api.GET("/v1/trends/clients/{clientId}/patterns", { params: { path: { clientId } } }), [api, clientId]);
  const action = useAction();
  const [result, setResult] = useState<string | null>(null);

  async function analyse() {
    setResult(null);
    const res = await action.run(async () => {
      const r = await unwrap(api.POST("/v1/trends/patterns/analyse", { body: { client_id: clientId } }));
      await patterns.reload();
      return r;
    });
    if (!res) return;
    setResult(
      res.budget_exceeded
        ? "Patronen bijgewerkt. Het AI-budget van deze maand is bereikt; nieuwe suggesties volgen later."
        : res.new_patterns === 0
          ? "Patronen bijgewerkt. Er zijn geen nieuwe patronen."
          : `Patronen bijgewerkt: ${res.new_patterns === 1 ? "1 nieuw patroon" : `${res.new_patterns} nieuwe patronen`}.`,
    );
  }

  return (
    <Section
      title="Patronen en suggesties"
      actions={
        canEdit && (
          <button type="button" className="secondary" onClick={() => void analyse()} disabled={action.busy}>
            Nu opnieuw bekijken
          </button>
        )
      }
    >
      <PatternsNote />
      <ActionFeedback action={action} />
      {result && <SuccessMessage>{result}</SuccessMessage>}
      <PatternListView state={patterns} showClient={false} />
    </Section>
  );
}

/** Overzicht voor de hele organisatie (op de pagina Trends). */
export function OrgPatterns() {
  const { api } = useAuth();
  const patterns = useLoad(() => api.GET("/v1/trends/patterns"), [api]);
  return (
    <Section title="Patronen en suggesties">
      <PatternsNote />
      <PatternListView state={patterns} showClient />
    </Section>
  );
}

function PatternListView({ state, showClient }: { state: LoadState<PatternList>; showClient: boolean }) {
  return (
    <LoadGate state={state}>
      {(data) =>
        data.items.length === 0 ? (
          <p className="muted">
            Nog geen patronen. Een patroon verschijnt als dezelfde vraag minstens {data.settings.min_count} keer in{" "}
            {data.settings.window_days} dagen terugkomt.
          </p>
        ) : (
          <ul className="stack plain" aria-label="Patronen">
            {data.items.map((p) => (
              <li key={p.id}>
                <PatternCard pattern={p} showClient={showClient} onChange={(s) => state.setData((cur) => replaceSuggestion(cur, s))} />
              </li>
            ))}
          </ul>
        )
      }
    </LoadGate>
  );
}

function PatternCard({ pattern: p, showClient, onChange }: { pattern: Pattern; showClient: boolean; onChange: (s: Suggestion) => void }) {
  const headingId = useId();
  const trend = trendLabels[p.trend];
  const half = Math.floor(p.window_days / 2);
  return (
    <article className="pattern" aria-labelledby={headingId}>
      <h3 id={headingId}>
        {p.label} {p.is_new && <Badge tone="info">Nieuw</Badge>} {p.status === "afgenomen" && <Badge>Afgenomen</Badge>}
      </h3>
      {showClient && (
        <p className="small">
          <Link to={`/clienten/${p.client_id}?tab=patronen`}>{p.client_name ?? p.client_code}</Link> <span className="muted">{p.client_code}</span>
        </p>
      )}
      <p className="pattern-meta">
        <strong>{times(p.occurrences)}</strong> in de laatste {p.window_days} dagen · sinds {formatDate(p.first_seen_at)} · laatst op{" "}
        {formatDate(p.last_seen_at)} · <Badge tone={trend.tone}>{trend.label}</Badge>
      </p>
      <p className="muted small">
        Laatste {half} dagen: {times(p.recent_count)}, de {half} dagen daarvoor: {times(p.previous_count)}.
      </p>
      {p.examples.length > 0 && (
        <div className="pattern-examples">
          <h4>Voorbeelden</h4>
          <ul>
            {p.examples.map((e, i) => (
              <li key={i}>“{e}”</li>
            ))}
          </ul>
        </div>
      )}
      <h4>Suggesties</h4>
      {p.suggestions.length === 0 ? (
        <p className="muted small">
          {p.suggestion_state === "budget_bereikt"
            ? "Het AI-budget van deze maand is bereikt. Suggesties volgen zodra er weer budget is."
            : "Suggesties worden nog gemaakt."}
        </p>
      ) : (
        <ul className="suggestions plain" aria-label={`Suggesties bij ${p.label}`}>
          {p.suggestions.map((s) => (
            <SuggestionItem key={s.id} suggestion={s} onChange={onChange} />
          ))}
        </ul>
      )}
    </article>
  );
}

function SuggestionItem({ suggestion: s, onChange }: { suggestion: Suggestion; onChange: (s: Suggestion) => void }) {
  const { api } = useAuth();
  const { canEdit } = usePermissions();
  const action = useAction();
  const [note, setNote] = useState("");
  const textId = useId();
  const noteId = useId();

  async function mark(status: "gedaan" | "niet_nuttig") {
    const next = await action.run(
      () =>
        unwrap(
          api.POST("/v1/trends/suggestions/{suggestionId}/feedback", {
            params: { path: { suggestionId: s.id } },
            body: { status, note: note.trim() || null },
          }),
        ),
      status === "gedaan" ? "Gemarkeerd als gedaan." : "Gemarkeerd als niet nuttig.",
    );
    if (next) {
      setNote("");
      onChange(next);
    }
  }

  return (
    <li className="suggestion">
      <p id={textId}>{s.text}</p>
      <p className="muted small">
        {kindLabels[s.kind]} · {s.source === "ai" ? "voorstel van de AI" : "vaste suggestie"}
      </p>
      {s.status === "gedaan" && (
        <p>
          <Badge tone="goed">Gedaan{s.done_at ? ` op ${formatDate(s.done_at)}` : ""}</Badge>
          {s.note && <span className="small"> {s.note}</span>}
        </p>
      )}
      {s.status === "niet_nuttig" && (
        <p>
          <Badge>Niet nuttig</Badge>
          {s.note && <span className="small"> {s.note}</span>}
        </p>
      )}
      {s.effect && <EffectView effect={s.effect} />}
      {canEdit && s.status !== "gedaan" && (
        <div className="suggestion-actions">
          <label htmlFor={noteId} className="small">
            Notitie (optioneel)
          </label>
          <input id={noteId} type="text" maxLength={500} value={note} onChange={(e) => setNote(e.target.value)} />
          <button type="button" onClick={() => void mark("gedaan")} disabled={action.busy} aria-describedby={textId}>
            Gedaan
          </button>
          {s.status === "open" && (
            <button type="button" className="secondary" onClick={() => void mark("niet_nuttig")} disabled={action.busy} aria-describedby={textId}>
              Niet nuttig
            </button>
          )}
        </div>
      )}
      <ActionFeedback action={action} />
    </li>
  );
}

function EffectView({ effect: e }: { effect: Schemas["SuggestionEffect"] }) {
  const verdict: Record<Schemas["SuggestionEffect"]["change"], string> = {
    minder: "Daarna kwam de vraag minder vaak voor.",
    meer: "Daarna kwam de vraag vaker voor.",
    gelijk: "Daarna kwam de vraag ongeveer even vaak voor.",
    te_vroeg: "Het is nog te kort geleden om te vergelijken.",
  };
  return (
    <div className="effect" role="group" aria-label="Vóór en na">
      <h5>Vóór en na</h5>
      <dl>
        <dt>{e.period_days} dagen ervoor</dt>
        <dd>{times(e.before)}</dd>
        <dt>Sinds de aanpassing ({e.after_days === 1 ? "1 dag" : `${e.after_days} dagen`})</dt>
        <dd>{times(e.after)}</dd>
      </dl>
      <p className="small">
        {verdict[e.change]} {e.change !== "te_vroeg" && "Ook andere dingen kunnen meespelen."}
      </p>
    </div>
  );
}
