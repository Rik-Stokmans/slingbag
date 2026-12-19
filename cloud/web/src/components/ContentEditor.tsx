// Editor voor de inhoud van een activiteit: naam, uitnodiging, stappen (met korte versie en Engelse
// tekst) en afsluiting. Gebruikt door sjablonen; de vorm is die van config.json op de Pi.
import type { Writable } from "openapi-typescript-helpers";
import type { Schemas } from "../api/client";
import { Field } from "./ui";

type Content = Schemas["ActivityContent"];
type Step = Schemas["Step"];

export function emptyContent(): Content {
  return {
    naam: "",
    uitnodiging: { tekst: "", opname: null },
    stappen: [{ tekst: "", kort: null, opname: null }],
    afsluiting: { tekst: "", opname: null },
    en: null,
  };
}

/** Maakt de inhoud klaar om te versturen: witruimte weg, lege optionele delen weg. */
export function cleanContent(content: Content): Content {
  const spoken = (tekst: string | undefined) => ({ tekst: (tekst ?? "").trim(), opname: null });
  const stappen: Step[] = content.stappen.map((s) => {
    const kort = s.kort?.trim();
    return { tekst: s.tekst.trim(), opname: null, ...(kort ? { kort } : {}) };
  });
  const en = content.en;
  const enSteps = (en?.stappen ?? []).slice(0, stappen.length).map((s) => spoken(s?.tekst));
  const hasEn = Boolean(en && (en.naam?.trim() || en.uitnodiging?.tekst?.trim() || en.afsluiting?.tekst?.trim() || enSteps.some((s) => s.tekst)));
  const afsluiting = content.afsluiting?.tekst?.trim() ? spoken(content.afsluiting.tekst) : null;
  return {
    naam: content.naam.trim(),
    uitnodiging: spoken(content.uitnodiging.tekst),
    stappen,
    afsluiting,
    en: hasEn
      ? {
          ...(en!.naam?.trim() ? { naam: en!.naam.trim() } : {}),
          ...(en!.uitnodiging?.tekst?.trim() ? { uitnodiging: spoken(en!.uitnodiging.tekst) } : {}),
          stappen: enSteps,
          ...(en!.afsluiting?.tekst?.trim() ? { afsluiting: spoken(en!.afsluiting.tekst) } : {}),
        }
      : null,
  };
}

/**
 * Haalt de (altijd lege) opname-velden weg voor een verzoek aan de API. Opnames zijn in de cloud
 * nog niet mogelijk; de API zet zelf `opname: null` in het pakket voor de slingbag.
 */
export function withoutRecordings<T>(value: T): Writable<T> {
  return JSON.parse(JSON.stringify(value, (key, v: unknown) => (key === "opname" ? undefined : v))) as Writable<T>;
}

interface Props {
  value: Content;
  onChange: (next: Content) => void;
  errors?: Record<string, string>;
  /** Voorvoegsel van veldnamen in foutmeldingen van de API, bijvoorbeeld "content". */
  errorPrefix?: string;
}

export function ContentEditor({ value, onChange, errors = {}, errorPrefix = "content" }: Props) {
  const err = (path: string) => errors[`${errorPrefix}.${path}`];
  const en = value.en ?? { stappen: [] };
  const setEn = (next: NonNullable<Content["en"]>) => onChange({ ...value, en: next });
  const enStep = (i: number) => en.stappen?.[i]?.tekst ?? "";

  function updateStep(index: number, patch: Partial<Step>) {
    onChange({ ...value, stappen: value.stappen.map((s, i) => (i === index ? { ...s, ...patch } : s)) });
  }

  function updateEnStep(index: number, tekst: string) {
    const steps = value.stappen.map((_, i) => ({ tekst: i === index ? tekst : enStep(i), opname: null }));
    setEn({ ...en, stappen: steps });
  }

  function move(index: number, delta: number) {
    const target = index + delta;
    if (target < 0 || target >= value.stappen.length) return;
    const swap = <T,>(list: T[]) => {
      const copy = [...list];
      [copy[index], copy[target]] = [copy[target]!, copy[index]!];
      return copy;
    };
    const enSteps = value.stappen.map((_, i) => ({ tekst: enStep(i), opname: null }));
    onChange({ ...value, stappen: swap(value.stappen), en: value.en ? { ...en, stappen: swap(enSteps) } : value.en });
  }

  function remove(index: number) {
    const enSteps = value.stappen.map((_, i) => ({ tekst: enStep(i), opname: null })).filter((_, i) => i !== index);
    onChange({
      ...value,
      stappen: value.stappen.filter((_, i) => i !== index),
      en: value.en ? { ...en, stappen: enSteps } : value.en,
    });
  }

  function add() {
    onChange({ ...value, stappen: [...value.stappen, { tekst: "", kort: null, opname: null }] });
  }

  return (
    <div className="content-editor">
      <Field label="Naam van de activiteit" error={err("naam")}>
        {(p) => <input {...p} value={value.naam} onChange={(e) => onChange({ ...value, naam: e.target.value })} maxLength={80} />}
      </Field>
      <Field label="Uitnodiging" hint="Dit zegt de slingbag als de activiteit begint." error={err("uitnodiging")}>
        {(p) => (
          <textarea
            {...p}
            rows={2}
            value={value.uitnodiging.tekst}
            onChange={(e) => onChange({ ...value, uitnodiging: { tekst: e.target.value, opname: null } })}
            maxLength={500}
          />
        )}
      </Field>

      <fieldset className="steps">
        <legend>Stappen</legend>
        {err("stappen") && <p className="field-error">{err("stappen")}</p>}
        <ol className="step-list">
          {value.stappen.map((step, index) => (
            <li key={index} className="step-item">
              <div className="step-head">
                <strong>Stap {index + 1}</strong>
                <div className="actions small">
                  <button type="button" className="secondary" onClick={() => move(index, -1)} disabled={index === 0}>
                    Omhoog<span className="sr-only"> stap {index + 1}</span>
                  </button>
                  <button type="button" className="secondary" onClick={() => move(index, 1)} disabled={index === value.stappen.length - 1}>
                    Omlaag<span className="sr-only"> stap {index + 1}</span>
                  </button>
                  <button type="button" className="secondary danger" onClick={() => remove(index)} disabled={value.stappen.length === 1}>
                    Verwijderen<span className="sr-only"> stap {index + 1}</span>
                  </button>
                </div>
              </div>
              <Field label={`Tekst stap ${index + 1}`} error={err(`stappen.${index}.tekst`)}>
                {(p) => <textarea {...p} rows={2} value={step.tekst} onChange={(e) => updateStep(index, { tekst: e.target.value })} maxLength={500} />}
              </Field>
              <Field
                label={`Korte versie stap ${index + 1}`}
                hint="Voor profielen met korte stappen. Leeg = de gewone tekst."
                error={err(`stappen.${index}.kort`)}
              >
                {(p) => <input {...p} value={step.kort ?? ""} onChange={(e) => updateStep(index, { kort: e.target.value })} maxLength={200} />}
              </Field>
              <Field label={`Engelse tekst stap ${index + 1}`} hint="Optioneel; leeg = Nederlands.">
                {(p) => <input {...p} lang="en" value={enStep(index)} onChange={(e) => updateEnStep(index, e.target.value)} maxLength={500} />}
              </Field>
            </li>
          ))}
        </ol>
        <button type="button" className="secondary" onClick={add} disabled={value.stappen.length >= 40}>
          Stap toevoegen
        </button>
      </fieldset>

      <Field label="Afsluiting (optioneel)" hint="Dit zegt de slingbag als de activiteit klaar is.">
        {(p) => (
          <textarea
            {...p}
            rows={2}
            value={value.afsluiting?.tekst ?? ""}
            onChange={(e) => onChange({ ...value, afsluiting: { tekst: e.target.value, opname: null } })}
            maxLength={500}
          />
        )}
      </Field>

      <details className="english">
        <summary>Engelse versie van naam, uitnodiging en afsluiting</summary>
        <Field label="Engelse naam">
          {(p) => <input {...p} lang="en" value={en.naam ?? ""} onChange={(e) => setEn({ ...en, naam: e.target.value })} />}
        </Field>
        <Field label="Engelse uitnodiging">
          {(p) => (
            <textarea
              {...p}
              lang="en"
              rows={2}
              value={en.uitnodiging?.tekst ?? ""}
              onChange={(e) => setEn({ ...en, uitnodiging: { tekst: e.target.value, opname: null } })}
            />
          )}
        </Field>
        <Field label="Engelse afsluiting">
          {(p) => (
            <textarea
              {...p}
              lang="en"
              rows={2}
              value={en.afsluiting?.tekst ?? ""}
              onChange={(e) => setEn({ ...en, afsluiting: { tekst: e.target.value, opname: null } })}
            />
          )}
        </Field>
      </details>
    </div>
  );
}

/** Alleen-lezen weergave van de inhoud. */
export function ContentView({ content, highlight }: { content: Content; highlight?: (index: number) => boolean }) {
  return (
    <div className="content-view">
      <p>
        <span className="muted">Uitnodiging:</span> {content.uitnodiging.tekst}
      </p>
      <ol className="step-view">
        {content.stappen.map((step, i) => (
          <li key={i} className={highlight?.(i) ? "changed" : undefined}>
            {step.tekst}
            {step.kort && <span className="muted"> (kort: {step.kort})</span>}
            {content.en?.stappen?.[i]?.tekst && (
              <span className="muted" lang="en">
                {" "}
                · EN: {content.en.stappen[i]!.tekst}
              </span>
            )}
          </li>
        ))}
      </ol>
      {content.afsluiting?.tekst && (
        <p>
          <span className="muted">Afsluiting:</span> {content.afsluiting.tekst}
        </p>
      )}
    </div>
  );
}
