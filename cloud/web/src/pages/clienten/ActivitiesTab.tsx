// Activiteiten van een cliënt: toevoegen vanuit een sjabloon, aan/uit, bijwerken naar een nieuwe
// sjabloonversie en per stap aanpassen.
import { useState, type FormEvent } from "react";
import type { Schemas } from "../../api/client";
import { unwrap, useAction, useLoad } from "../../api/useApi";
import { useAuth } from "../../auth/AuthContext";
import { usePermissions } from "../../auth/permissions";
import { ContentView, withoutRecordings } from "../../components/ContentEditor";
import { ActionFeedback, Badge, ConfirmButton, Field, LoadGate, Section } from "../../components/ui";
import { OverrideEditor } from "./OverrideEditor";

type Activity = Schemas["ClientActivity"];

export function ActivitiesTab({ clientId }: { clientId: string }) {
  const { api } = useAuth();
  const { canEdit } = usePermissions();
  const activities = useLoad(() => api.GET("/v1/clients/{clientId}/activities", { params: { path: { clientId } } }), [api, clientId]);
  const templates = useLoad(() => api.GET("/v1/templates"), [api]);
  const action = useAction();
  const [adding, setAdding] = useState(false);
  const [templateId, setTemplateId] = useState("");
  const [editing, setEditing] = useState<string | null>(null);
  const [upgrading, setUpgrading] = useState<string | null>(null);

  const path = (activityId: string) => ({ params: { path: { clientId, activityId } } });

  async function add(event: FormEvent) {
    event.preventDefault();
    const created = await action.run(
      () => unwrap(api.POST("/v1/clients/{clientId}/activities", { params: { path: { clientId } }, body: { template_id: templateId, enabled: true } })),
      "Activiteit toegevoegd. Vergeet niet de instellingen naar de slingbag te sturen.",
    );
    if (created) {
      setAdding(false);
      setTemplateId("");
      await activities.reload();
    }
  }

  async function toggle(activity: Activity) {
    const updated = await action.run(
      () => unwrap(api.PATCH("/v1/clients/{clientId}/activities/{activityId}", { ...path(activity.id), body: { enabled: !activity.enabled } })),
      activity.enabled ? `${activity.content.naam} staat uit.` : `${activity.content.naam} staat aan.`,
    );
    if (updated) await activities.reload();
  }

  async function remove(activity: Activity) {
    const ok = await action.run(
      () => unwrap(api.DELETE("/v1/clients/{clientId}/activities/{activityId}", path(activity.id))).then(() => true),
      `${activity.content.naam} is verwijderd, inclusief de planning.`,
    );
    if (ok) await activities.reload();
  }

  return (
    <div className="stack">
      <ActionFeedback action={action} />
      {canEdit && (
        <div className="actions">
          {!adding && (
            <button type="button" onClick={() => setAdding(true)}>
              Activiteit toevoegen
            </button>
          )}
        </div>
      )}
      {adding && (
        <Section title="Activiteit toevoegen vanuit een sjabloon">
          <form onSubmit={add} className="inline-form">
            <Field label="Sjabloon" error={action.fields.template_id}>
              {(p) => (
                <select {...p} value={templateId} onChange={(e) => setTemplateId(e.target.value)} required>
                  <option value="">Kies een sjabloon…</option>
                  {templates.data?.items.map((t) => (
                    <option key={t.id} value={t.id}>
                      {t.title} (versie {t.latest_version})
                    </option>
                  ))}
                </select>
              )}
            </Field>
            <div className="actions">
              <button type="submit" disabled={action.busy || !templateId}>
                Toevoegen
              </button>
              <button type="button" className="secondary" onClick={() => setAdding(false)}>
                Annuleren
              </button>
            </div>
          </form>
        </Section>
      )}
      <LoadGate state={activities}>
        {(data) =>
          data.items.length === 0 ? (
            <p className="notice">Deze cliënt heeft nog geen activiteiten.</p>
          ) : (
            <ul className="stack plain">
              {data.items.map((activity) => {
                const customised = Object.keys(activity.overrides ?? {}).length > 0;
                return (
                  <li key={activity.id} className="card">
                    <div className="card-header">
                      <h3>{activity.content.naam}</h3>
                      <div className="meta">
                        <Badge tone={activity.enabled ? "goed" : "neutraal"}>{activity.enabled ? "Aan" : "Uit"}</Badge>
                        <span className="muted">
                          {activity.template_title} · versie {activity.template_version}
                        </span>
                        {customised && <Badge tone="info">Aangepast voor deze cliënt</Badge>}
                        {activity.update_available && <Badge tone="let-op">Update beschikbaar: versie {activity.latest_version}</Badge>}
                      </div>
                    </div>

                    {editing === activity.id ? (
                      <OverrideEditor
                        activity={activity}
                        onCancel={() => setEditing(null)}
                        onSave={async (overrides) => {
                          const updated = await action.run(
                            () => unwrap(api.PATCH("/v1/clients/{clientId}/activities/{activityId}", { ...path(activity.id), body: { overrides: withoutRecordings(overrides) } })),
                            "Aanpassingen opgeslagen.",
                          );
                          if (updated) {
                            setEditing(null);
                            await activities.reload();
                          }
                          return Boolean(updated);
                        }}
                        fields={action.fields}
                      />
                    ) : upgrading === activity.id ? (
                      <UpgradePanel
                        activity={activity}
                        onDone={async () => {
                          setUpgrading(null);
                          await activities.reload();
                        }}
                        onCancel={() => setUpgrading(null)}
                      />
                    ) : (
                      <ContentView content={activity.content} />
                    )}

                    {canEdit && editing !== activity.id && upgrading !== activity.id && (
                      <div className="actions">
                        {activity.update_available && (
                          <button type="button" onClick={() => setUpgrading(activity.id)}>
                            Update bekijken<span className="sr-only"> voor {activity.content.naam}</span>
                          </button>
                        )}
                        <button type="button" className="secondary" onClick={() => setEditing(activity.id)}>
                          Per stap aanpassen<span className="sr-only"> {activity.content.naam}</span>
                        </button>
                        <button type="button" className="secondary" onClick={() => void toggle(activity)}>
                          {activity.enabled ? "Uitzetten" : "Aanzetten"}
                          <span className="sr-only"> {activity.content.naam}</span>
                        </button>
                        <ConfirmButton
                          label="Verwijderen"
                          confirmLabel="Ja, verwijderen"
                          question={`${activity.content.naam} en de planning ervan verwijderen?`}
                          onConfirm={() => remove(activity)}
                        />
                      </div>
                    )}
                  </li>
                );
              })}
            </ul>
          )
        }
      </LoadGate>
    </div>
  );
}

function UpgradePanel({ activity, onDone, onCancel }: { activity: Activity; onDone: () => Promise<void>; onCancel: () => void }) {
  const { api } = useAuth();
  const action = useAction();
  const [keep, setKeep] = useState(true);
  const versions = useLoad(
    () => api.GET("/v1/templates/{templateId}/versions", { params: { path: { templateId: activity.template_id } } }),
    [api, activity.template_id],
  );
  const latest = versions.data?.items.find((v) => v.version === activity.latest_version);
  const newer = versions.data?.items.filter((v) => v.version > activity.template_version) ?? [];
  const preview = latest ? { ...latest.content, ...(keep ? activity.overrides : {}) } : null;
  const overrideStepsOutdated = keep && activity.overrides.stappen && latest && activity.overrides.stappen.length !== latest.content.stappen.length;

  async function accept() {
    const updated = await action.run(() =>
      unwrap(
        api.POST("/v1/clients/{clientId}/activities/{activityId}/upgrade", {
          params: { path: { clientId: activity.client_id, activityId: activity.id } },
          body: { keep_overrides: keep },
        }),
      ),
    );
    if (updated) await onDone();
  }

  return (
    <div className="upgrade" aria-label={`Update voor ${activity.content.naam}`} role="region">
      <h4>
        Van versie {activity.template_version} naar versie {activity.latest_version}
      </h4>
      <LoadGate state={versions}>
        {() => (
          <>
            <ul>
              {newer.map((v) => (
                <li key={v.version}>
                  Versie {v.version}: {v.change_note || "geen toelichting"}
                </li>
              ))}
            </ul>
            <label className="checkbox">
              <input type="checkbox" checked={keep} onChange={(e) => setKeep(e.target.checked)} />
              Aanpassingen voor deze cliënt behouden
            </label>
            {overrideStepsOutdated && (
              <p className="warning">
                Let op: de aangepaste stappen van deze cliënt vervangen alle stappen van de nieuwe versie (die heeft{" "}
                {latest!.content.stappen.length} stappen). Controleer de stappen na het bijwerken.
              </p>
            )}
            {preview && (
              <>
                <h5>Zo wordt het</h5>
                <ContentView content={preview} />
              </>
            )}
          </>
        )}
      </LoadGate>
      <ActionFeedback action={action} />
      <div className="actions">
        <button type="button" onClick={() => void accept()} disabled={action.busy || !latest}>
          Bijwerken naar versie {activity.latest_version}
        </button>
        <button type="button" className="secondary" onClick={onCancel}>
          Annuleren
        </button>
      </div>
    </div>
  );
}

