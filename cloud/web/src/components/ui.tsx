// Kleine, toegankelijke bouwstenen die alle pagina's delen.
import { useId, useState, type ReactNode } from "react";
import type { ActionState } from "../api/useApi";

export function PageHeader({ title, intro, actions }: { title: string; intro?: ReactNode; actions?: ReactNode }) {
  return (
    <header className="page-header">
      <div>
        <h1>{title}</h1>
        {intro && <p className="intro">{intro}</p>}
      </div>
      {actions && <div className="actions">{actions}</div>}
    </header>
  );
}

export function Section({ title, children, actions, id }: { title: string; children: ReactNode; actions?: ReactNode; id?: string }) {
  const generated = useId();
  const headingId = id ?? `sectie-${generated}`;
  return (
    <section className="card" aria-labelledby={headingId}>
      <div className="card-header">
        <h2 id={headingId}>{title}</h2>
        {actions && <div className="actions">{actions}</div>}
      </div>
      {children}
    </section>
  );
}

export function Loading({ label = "Bezig met laden…" }: { label?: string }) {
  return (
    <p className="muted" role="status">
      {label}
    </p>
  );
}

export function ErrorMessage({ children }: { children: ReactNode }) {
  if (!children) return null;
  return (
    <p role="alert" className="error">
      {children}
    </p>
  );
}

export function SuccessMessage({ children }: { children: ReactNode }) {
  return (
    <p role="status" className="success">
      {children}
    </p>
  );
}

/** Melding van een actie: fout als alert, bevestiging als status. */
export function ActionFeedback({ action }: { action: Pick<ActionState, "error" | "message"> }) {
  return (
    <div aria-live="polite">
      {action.error && <ErrorMessage>{action.error}</ErrorMessage>}
      {action.message && <SuccessMessage>{action.message}</SuccessMessage>}
    </div>
  );
}

export function LoadGate<T>({
  state,
  children,
  label,
}: {
  state: { data: T | undefined; error: string | null; loading: boolean };
  children: (data: T) => ReactNode;
  label?: string;
}) {
  if (state.error && state.data === undefined) return <ErrorMessage>{state.error}</ErrorMessage>;
  if (state.data === undefined) return <Loading {...(label ? { label } : {})} />;
  return <>{children(state.data)}</>;
}

export function Badge({ tone = "neutraal", children }: { tone?: "neutraal" | "goed" | "let-op" | "fout" | "info"; children: ReactNode }) {
  return <span className={`badge badge-${tone}`}>{children}</span>;
}

/** Naam van het "model" bij opgeslagen demo-analyses (zie internal/trends/demo.go in de API). */
export const DEMO_ANALYSIS = "demo-analyse";

export function isDemoAnalysis(model: string | null | undefined): boolean {
  return model === DEMO_ANALYSIS;
}

/** Label bij een analyse die uit de demo komt en niet van een live AI. */
export function DemoAnalysisLabel() {
  return (
    <p className="demo-note small">
      <span className="demo-label">{DEMO_ANALYSIS}</span>{" "}
      <span className="muted">Voorbeeldanalyse op verzonnen gegevens, zonder live AI.</span>
    </p>
  );
}

export function FieldError({ id, message }: { id: string; message?: string | undefined }) {
  if (!message) return null;
  return (
    <span id={id} className="field-error">
      {message}
    </span>
  );
}

interface FieldProps {
  label: string;
  error?: string | undefined;
  hint?: string;
  children: (props: { id: string; "aria-invalid"?: true; "aria-describedby"?: string }) => ReactNode;
}

/** Label, invoer, hint en foutmelding, netjes gekoppeld voor schermlezers. */
export function Field({ label, error, hint, children }: FieldProps) {
  const id = useId();
  const describedBy = [hint ? `${id}-hint` : null, error ? `${id}-fout` : null].filter(Boolean).join(" ");
  return (
    <div className="field">
      <label htmlFor={id}>{label}</label>
      {children({ id, ...(error ? { "aria-invalid": true as const } : {}), ...(describedBy ? { "aria-describedby": describedBy } : {}) })}
      {hint && (
        <span id={`${id}-hint`} className="hint">
          {hint}
        </span>
      )}
      <FieldError id={`${id}-fout`} message={error} />
    </div>
  );
}

/** Knop die eerst om bevestiging vraagt (voor verwijderen, ontkoppelen, archiveren). */
export function ConfirmButton({
  label,
  confirmLabel,
  question,
  onConfirm,
  disabled,
  className = "danger",
}: {
  label: string;
  confirmLabel: string;
  question: string;
  onConfirm: () => void | Promise<unknown>;
  disabled?: boolean;
  className?: string;
}) {
  const [asking, setAsking] = useState(false);
  if (!asking) {
    return (
      <button type="button" className={`secondary ${className}`} onClick={() => setAsking(true)} disabled={disabled}>
        {label}
      </button>
    );
  }
  return (
    <span className="confirm" role="group" aria-label={question}>
      <span>{question}</span>
      <button
        type="button"
        className={className}
        onClick={async () => {
          setAsking(false);
          await onConfirm();
        }}
      >
        {confirmLabel}
      </button>
      <button type="button" className="secondary" onClick={() => setAsking(false)}>
        Annuleren
      </button>
    </span>
  );
}

export interface TabItem {
  id: string;
  label: string;
  content: ReactNode;
}

/** Tabbladen volgens het WAI-ARIA-patroon (pijltjestoetsen wisselen). */
export function Tabs({ items, label, selected, onSelect }: { items: TabItem[]; label: string; selected: string; onSelect: (id: string) => void }) {
  const base = useId();
  const active = items.find((i) => i.id === selected) ?? items[0]!;
  return (
    <div className="tabs">
      <div role="tablist" aria-label={label} className="tablist">
        {items.map((item, index) => (
          <button
            key={item.id}
            type="button"
            role="tab"
            id={`${base}-tab-${item.id}`}
            aria-selected={item.id === active.id}
            aria-controls={`${base}-panel-${item.id}`}
            tabIndex={item.id === active.id ? 0 : -1}
            className={item.id === active.id ? "tab active" : "tab"}
            onClick={() => onSelect(item.id)}
            onKeyDown={(event) => {
              const delta = event.key === "ArrowRight" ? 1 : event.key === "ArrowLeft" ? -1 : 0;
              if (!delta) return;
              event.preventDefault();
              const next = items[(index + delta + items.length) % items.length]!;
              onSelect(next.id);
              document.getElementById(`${base}-tab-${next.id}`)?.focus();
            }}
          >
            {item.label}
          </button>
        ))}
      </div>
      <div role="tabpanel" id={`${base}-panel-${active.id}`} aria-labelledby={`${base}-tab-${active.id}`} className="tabpanel">
        {active.content}
      </div>
    </div>
  );
}

/** Melding voor alleen-lezen-medewerkers in plaats van bewerkknoppen. */
export function ReadOnlyNote() {
  return <p className="muted read-only-note">Je hebt de rol ‘alleen lezen’: je kunt alles bekijken maar niets wijzigen.</p>;
}
