// Per stap aanpassen voor één cliënt, met zichtbaar wat afwijkt van het sjabloon en een knop om
// een stap terug te zetten.
import { useState, type FormEvent } from "react";
import type { Schemas } from "../../api/client";
import { useLoad } from "../../api/useApi";
import { useAuth } from "../../auth/AuthContext";
import { Badge, Field, LoadGate } from "../../components/ui";
import { buildOverrides, stepDiffers } from "./overrides";

type Activity = Schemas["ClientActivity"];
type Content = Schemas["ActivityContent"];

interface Props {
  activity: Activity;
  onSave: (overrides: Schemas["ActivityOverrides"]) => Promise<boolean>;
  onCancel: () => void;
  fields: Record<string, string>;
}

export function OverrideEditor({ activity, onSave, onCancel, fields }: Props) {
  const { api } = useAuth();
  const base = useLoad(
    () =>
      api.GET("/v1/templates/{templateId}/versions/{version}", {
        params: { path: { templateId: activity.template_id, version: activity.template_version } },
      }),
    [api, activity.template_id, activity.template_version],
  );
  return (
    <LoadGate state={base} label="Sjabloonversie laden…">
      {(version) => <Editor base={version.content} activity={activity} onSave={onSave} onCancel={onCancel} fields={fields} />}
    </LoadGate>
  );
}

function Editor({ base, activity, onSave, onCancel, fields }: Props & { base: Content }) {
  const [draft, setDraft] = useState<Content>(() => structuredClone(activity.content));
  const [busy, setBusy] = useState(false);
  const err = (path: string) => fields[`overrides.${path}`];

  const setStep = (index: number, patch: Partial<Schemas["Step"]>) =>
    setDraft({ ...draft, stappen: draft.stappen.map((s, i) => (i === index ? { ...s, ...patch } : s)) });

  async function submit(event: FormEvent) {
    event.preventDefault();
    setBusy(true);
    await onSave(buildOverrides(base, draft, activity.overrides));
    setBusy(false);
  }

  const differentCount = draft.stappen.length !== base.stappen.length;

  return (
    <form onSubmit={submit} className="override-editor" aria-label={`Aanpassingen voor ${activity.content.naam}`}>
      <p className="muted">
        Wat je hier wijzigt, geldt alleen voor deze cliënt. Het sjabloon zelf blijft hetzelfde. Een aangepaste stap blijft
        ook staan als je later naar een nieuwe sjabloonversie bijwerkt.
      </p>
      <Field label="Uitnodiging" error={err("uitnodiging")}>
        {(p) => (
          <textarea
            {...p}
            rows={2}
            value={draft.uitnodiging.tekst}
            onChange={(e) => setDraft({ ...draft, uitnodiging: { tekst: e.target.value, opname: null } })}
          />
        )}
      </Field>
      {differentCount && (
        <p className="warning">
          Deze cliënt heeft {draft.stappen.length} stappen, het sjabloon (versie {activity.template_version}) heeft er{" "}
          {base.stappen.length}.
        </p>
      )}
      <ol className="step-list">
        {draft.stappen.map((step, index) => {
          const changed = stepDiffers(step, base.stappen[index]);
          const original = base.stappen[index];
          return (
            <li key={index} className={changed ? "step-item changed" : "step-item"}>
              <div className="step-head">
                <strong>Stap {index + 1}</strong>
                {changed && <Badge tone="info">Aangepast</Badge>}
                {changed && original && (
                  <button type="button" className="secondary" onClick={() => setStep(index, { tekst: original.tekst, kort: original.kort ?? null })}>
                    Terug naar het sjabloon<span className="sr-only"> (stap {index + 1})</span>
                  </button>
                )}
              </div>
              <Field label={`Tekst stap ${index + 1}`} error={err(`stappen.${index}.tekst`)}>
                {(p) => <textarea {...p} rows={2} value={step.tekst} onChange={(e) => setStep(index, { tekst: e.target.value })} maxLength={500} />}
              </Field>
              <Field label={`Korte versie stap ${index + 1}`} error={err(`stappen.${index}.kort`)}>
                {(p) => <input {...p} value={step.kort ?? ""} onChange={(e) => setStep(index, { kort: e.target.value })} maxLength={200} />}
              </Field>
              {changed && original && <p className="muted small">Sjabloon: {original.tekst}</p>}
            </li>
          );
        })}
      </ol>
      <Field label="Afsluiting" error={err("afsluiting")}>
        {(p) => (
          <textarea
            {...p}
            rows={2}
            value={draft.afsluiting?.tekst ?? ""}
            onChange={(e) => setDraft({ ...draft, afsluiting: { tekst: e.target.value, opname: null } })}
          />
        )}
      </Field>
      <div className="actions">
        <button type="submit" disabled={busy}>
          Aanpassingen opslaan
        </button>
        <button type="button" className="secondary" onClick={() => setDraft(structuredClone(base))}>
          Alles terug naar het sjabloon
        </button>
        <button type="button" className="secondary" onClick={onCancel}>
          Annuleren
        </button>
      </div>
    </form>
  );
}
