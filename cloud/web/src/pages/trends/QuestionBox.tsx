// Vraagbox: vragen in gewone taal over het gebruik van de hulpknop. Het model gebruikt alleen vaste
// telfuncties van de eigen organisatie; de app toont welke cijfers zijn gebruikt.
import { useState, type FormEvent } from "react";
import { budgetTexts, isBudgetOp, useAiBudget } from "../../api/budget";
import type { Schemas } from "../../api/client";
import { unwrap, useAction, useLoad } from "../../api/useApi";
import { useAuth } from "../../auth/AuthContext";
import { ActionFeedback, Field, LoadGate, Section } from "../../components/ui";
import { formatDateTime } from "../../lib/format";

const toolLabels: Record<string, string> = {
  hulpknop_per_dag: "gesprekken per dag",
  hulpknop_per_uur: "gesprekken per uur",
  categorieen: "onderwerpen",
  uitkomsten: "uitkomsten",
  activiteiten: "activiteiten",
  begeleiderhulp_per_stap: "begeleiderhulp per stap",
};

const examples = ["Op welke tijden wordt de hulpknop het meest gebruikt?", "Waarover gaan de meeste vragen?", "Bij welke stap is het vaakst begeleiderhulp nodig?"];

export function QuestionBox({ clientId, clientName }: { clientId: string | null; clientName?: string | undefined }) {
  const { api } = useAuth();
  const history = useLoad(() => api.GET("/v1/trends/questions", { params: { query: { limit: 20 } } }), [api]);
  const action = useAction();
  const [question, setQuestion] = useState("");
  // Budget op: vooraf bekend uit de budgetstatus, of gemeld door de API (402) bij het stellen van een vraag.
  const budget = useAiBudget();
  const [budgetOp, setBudgetOp] = useState(false);
  const blocked = budgetOp || Boolean(budget.data?.blocked.includes("vraagbox"));

  const items = (history.data?.items ?? []).filter((q) => (clientId ? q.client_id === clientId : !q.client_id));

  async function ask(event: FormEvent) {
    event.preventDefault();
    const text = question.trim();
    if (!text) return;
    const answer = await action.run(async () => {
      try {
        return await unwrap(api.POST("/v1/trends/questions", { body: { question: text, ...(clientId ? { client_id: clientId } : {}) } }));
      } catch (err) {
        if (!isBudgetOp(err)) throw err;
        setBudgetOp(true);
        return undefined;
      }
    });
    if (answer) {
      setQuestion("");
      history.setData((current) => ({ items: [answer, ...(current?.items ?? [])] }));
    }
  }

  return (
    <Section title={clientId ? `Vraag het over ${clientName ?? "deze cliënt"}` : "Vraag het over de organisatie"}>
      <p className="signal-note" role="note">
        Antwoorden zijn <strong>signalen</strong> uit gebruikscijfers, <strong>geen diagnoses</strong>. Bespreek opvallende signalen
        met het team en de cliënt of familie. De AI ziet alleen tellingen, nooit gesprekken.
      </p>
      {blocked && (
        <div className="warning" role="alert" aria-label="Vraagbox staat stil">
          <p>{budgetTexts.vraagbox}</p>
        </div>
      )}
      <form onSubmit={ask} className="question-form">
        <Field label="Je vraag" error={action.fields.question}>
          {(p) => <textarea {...p} rows={2} value={question} onChange={(e) => setQuestion(e.target.value)} maxLength={1000} />}
        </Field>
        <div className="examples" aria-label="Voorbeeldvragen">
          {examples.map((example) => (
            <button key={example} type="button" className="chip" onClick={() => setQuestion(example)}>
              {example}
            </button>
          ))}
        </div>
        <div className="actions">
          <button type="submit" disabled={action.busy || blocked || !question.trim()}>
            {action.busy ? "Even rekenen…" : "Vraag stellen"}
          </button>
        </div>
      </form>
      <ActionFeedback action={action} />
      <LoadGate state={history}>
        {() =>
          items.length === 0 ? (
            <p className="muted">Nog geen vragen gesteld.</p>
          ) : (
            <ol className="chat" aria-label="Eerdere vragen en antwoorden">
              {items.map((q) => (
                <li key={q.id}>
                  <p className="chat-question">
                    <span className="sr-only">Vraag: </span>
                    {q.question}
                  </p>
                  <div className="chat-answer">
                    <span className="sr-only">Antwoord: </span>
                    <p>{q.answer ?? "Er kwam geen antwoord."}</p>
                    <ToolCalls calls={q.tool_calls ?? []} />
                    <p className="muted small">
                      {formatDateTime(q.created_at)}
                      {q.model && ` · ${q.model}`}
                    </p>
                  </div>
                </li>
              ))}
            </ol>
          )
        }
      </LoadGate>
    </Section>
  );
}

function ToolCalls({ calls }: { calls: Schemas["TrendToolCall"][] }) {
  if (!calls.length) return null;
  return (
    <p className="muted small">
      Gebruikte cijfers: {calls.map((c) => toolLabels[c.tool] ?? c.tool).join(", ")}
      {calls[0]?.arguments && typeof calls[0].arguments.dagen === "number" && ` (laatste ${calls[0].arguments.dagen} dagen)`}
    </p>
  );
}
