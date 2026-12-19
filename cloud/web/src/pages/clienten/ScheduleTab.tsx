// Planning van een cliënt: op welke dagen en tijden de slingbag een activiteit voorstelt.
import { useState, type FormEvent } from "react";
import type { Schemas } from "../../api/client";
import { unwrap, useAction, useLoad } from "../../api/useApi";
import { useAuth } from "../../auth/AuthContext";
import { usePermissions } from "../../auth/permissions";
import { ActionFeedback, Badge, ConfirmButton, Field, LoadGate } from "../../components/ui";
import { formatDays, weekdayLong } from "../../lib/format";

type Schedule = Schemas["Schedule"];
interface Draft {
  id: string | null;
  client_activity_id: string;
  time: string;
  days: number[];
  active: boolean;
}

export function ScheduleTab({ clientId }: { clientId: string }) {
  const { api } = useAuth();
  const { canEdit } = usePermissions();
  const schedules = useLoad(() => api.GET("/v1/clients/{clientId}/schedules", { params: { path: { clientId } } }), [api, clientId]);
  const activities = useLoad(() => api.GET("/v1/clients/{clientId}/activities", { params: { path: { clientId } } }), [api, clientId]);
  const action = useAction();
  const [draft, setDraft] = useState<Draft | null>(null);
  const activityName = (id: string) => activities.data?.items.find((a) => a.id === id)?.content.naam ?? "Onbekende activiteit";

  async function save(event: FormEvent) {
    event.preventDefault();
    if (!draft) return;
    const body = { client_activity_id: draft.client_activity_id, time: draft.time, days: draft.days, active: draft.active };
    const ok = await action.run(
      () =>
        draft.id
          ? unwrap(api.PATCH("/v1/clients/{clientId}/schedules/{scheduleId}", { params: { path: { clientId, scheduleId: draft.id } }, body }))
          : unwrap(api.POST("/v1/clients/{clientId}/schedules", { params: { path: { clientId } }, body })),
      "Planning opgeslagen.",
    );
    if (ok) {
      setDraft(null);
      await schedules.reload();
    }
  }

  async function toggle(s: Schedule) {
    const ok = await action.run(() =>
      unwrap(api.PATCH("/v1/clients/{clientId}/schedules/{scheduleId}", { params: { path: { clientId, scheduleId: s.id } }, body: { active: !s.active } })),
    );
    if (ok) await schedules.reload();
  }

  async function remove(s: Schedule) {
    const ok = await action.run(
      () => unwrap(api.DELETE("/v1/clients/{clientId}/schedules/{scheduleId}", { params: { path: { clientId, scheduleId: s.id } } })).then(() => true),
      "Planningsmoment verwijderd.",
    );
    if (ok) await schedules.reload();
  }

  const form = draft && (
    <form onSubmit={save} className="inline-form card" aria-label={draft.id ? "Planningsmoment wijzigen" : "Nieuw planningsmoment"}>
      <div className="grid-2">
        <Field label="Activiteit" error={action.fields.client_activity_id}>
          {(p) => (
            <select {...p} value={draft.client_activity_id} onChange={(e) => setDraft({ ...draft, client_activity_id: e.target.value })} required>
              <option value="">Kies een activiteit…</option>
              {activities.data?.items.map((a) => (
                <option key={a.id} value={a.id}>
                  {a.content.naam}
                  {a.enabled ? "" : " (staat uit)"}
                </option>
              ))}
            </select>
          )}
        </Field>
        <Field label="Tijd" error={action.fields.time}>
          {(p) => <input {...p} type="time" value={draft.time} onChange={(e) => setDraft({ ...draft, time: e.target.value })} required />}
        </Field>
      </div>
      <fieldset className="days">
        <legend>Dagen</legend>
        {weekdayLong.map((name, i) => {
          const day = i + 1;
          return (
            <label key={day} className="checkbox">
              <input
                type="checkbox"
                checked={draft.days.includes(day)}
                onChange={(e) =>
                  setDraft({ ...draft, days: e.target.checked ? [...draft.days, day].sort() : draft.days.filter((d) => d !== day) })
                }
              />
              {name}
            </label>
          );
        })}
        {action.fields.days && <span className="field-error">{action.fields.days}</span>}
      </fieldset>
      <label className="checkbox">
        <input type="checkbox" checked={draft.active} onChange={(e) => setDraft({ ...draft, active: e.target.checked })} />
        Actief
      </label>
      <div className="actions">
        <button type="submit" disabled={action.busy}>
          Opslaan
        </button>
        <button type="button" className="secondary" onClick={() => setDraft(null)}>
          Annuleren
        </button>
      </div>
    </form>
  );

  return (
    <div className="stack">
      <ActionFeedback action={action} />
      {canEdit && !draft && (
        <div className="actions">
          <button type="button" onClick={() => setDraft({ id: null, client_activity_id: "", time: "10:30", days: [1, 2, 3, 4, 5], active: true })}>
            Moment toevoegen
          </button>
        </div>
      )}
      {draft && !draft.id && form}
      <LoadGate state={schedules}>
        {(data) =>
          data.items.length === 0 ? (
            <p className="notice">Er staat nog niets in de planning. De cliënt kan activiteiten dan alleen zelf of via de hulpknop starten.</p>
          ) : (
            <ul className="list">
              {[...data.items]
                .sort((a, b) => a.time.localeCompare(b.time))
                .map((s) =>
                  draft?.id === s.id ? (
                    <li key={s.id}>{form}</li>
                  ) : (
                    <li key={s.id} className="list-item">
                      <div>
                        <strong>{s.time}</strong> · {activityName(s.client_activity_id)}
                        <div className="muted">{formatDays(s.days)}</div>
                      </div>
                      <div className="actions">
                        <Badge tone={s.active ? "goed" : "neutraal"}>{s.active ? "Actief" : "Gepauzeerd"}</Badge>
                        {canEdit && (
                          <>
                            <button
                              type="button"
                              className="secondary"
                              onClick={() => setDraft({ id: s.id, client_activity_id: s.client_activity_id, time: s.time, days: s.days, active: s.active })}
                            >
                              Wijzigen<span className="sr-only"> {s.time}</span>
                            </button>
                            <button type="button" className="secondary" onClick={() => void toggle(s)}>
                              {s.active ? "Pauzeren" : "Hervatten"}
                              <span className="sr-only"> {s.time}</span>
                            </button>
                            <ConfirmButton label="Verwijderen" confirmLabel="Ja, verwijderen" question={`Moment van ${s.time} verwijderen?`} onConfirm={() => remove(s)} />
                          </>
                        )}
                      </div>
                    </li>
                  ),
                )}
            </ul>
          )
        }
      </LoadGate>
    </div>
  );
}
