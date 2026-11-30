// Gebruikersprofielen van een cliënt (config.json profielen[]) en de spreekpauze van de hulpknop.
import { useState, type FormEvent } from "react";
import type { Schemas } from "../../api/client";
import { unwrap, useAction, useLoad } from "../../api/useApi";
import { useAuth } from "../../auth/AuthContext";
import { usePermissions } from "../../auth/permissions";
import { ActionFeedback, Badge, ConfirmButton, Field, LoadGate, Section } from "../../components/ui";
import { formatNumber } from "../../lib/format";

type Profile = Schemas["Profile"];
type ProfileForm = Pick<Profile, "name" | "speech_rate" | "answer_wait_s" | "button_explanation" | "short_steps">;

const newProfile: ProfileForm = { name: "", speech_rate: 1, answer_wait_s: 60, button_explanation: true, short_steps: false };

interface Props {
  client: Schemas["Client"];
  onClientChange: (client: Schemas["Client"]) => void;
}

export function ProfilesTab({ client, onClientChange }: Props) {
  const { api } = useAuth();
  const { canEdit } = usePermissions();
  const profiles = useLoad(() => api.GET("/v1/clients/{clientId}/profiles", { params: { path: { clientId: client.id } } }), [api, client.id]);
  const action = useAction();
  const [adding, setAdding] = useState(false);

  async function activate(profile: Profile) {
    const updated = await action.run(
      () => unwrap(api.PATCH("/v1/clients/{clientId}", { params: { path: { clientId: client.id } }, body: { active_profile_id: profile.id } })),
      `${profile.name} is nu het actieve profiel. Stuur de instellingen naar de slingbag of wissel live via Apparaten.`,
    );
    if (updated) {
      onClientChange(updated);
      await profiles.reload();
    }
  }

  async function remove(profile: Profile) {
    const ok = await action.run(
      () => unwrap(api.DELETE("/v1/clients/{clientId}/profiles/{profileId}", { params: { path: { clientId: client.id, profileId: profile.id } } })).then(() => true),
      `Profiel ${profile.name} verwijderd.`,
    );
    if (ok) await profiles.reload();
  }

  return (
    <div className="stack">
      <p className="muted">
        Met profielen past de slingbag zich aan per dag of situatie, bijvoorbeeld een rustige dag met langzamer spreken en
        korte stappen. Er is altijd één profiel actief.
      </p>
      <ActionFeedback action={action} />
      <LoadGate state={profiles}>
        {(data) => (
          <ul className="cards">
            {data.items.map((profile) => (
              <li key={profile.id} className="card">
                <ProfileCard
                  profile={profile}
                  clientId={client.id}
                  active={profile.id === client.active_profile_id}
                  canEdit={canEdit}
                  onSaved={() => void profiles.reload()}
                />
                {canEdit && (
                  <div className="actions">
                    {profile.id !== client.active_profile_id && (
                      <button type="button" className="secondary" onClick={() => void activate(profile)}>
                        Maak actief<span className="sr-only"> ({profile.name})</span>
                      </button>
                    )}
                    {profile.id !== client.active_profile_id && data.items.length > 1 && (
                      <ConfirmButton
                        label="Verwijderen"
                        confirmLabel="Ja, verwijderen"
                        question={`Profiel ${profile.name} verwijderen?`}
                        onConfirm={() => remove(profile)}
                      />
                    )}
                  </div>
                )}
              </li>
            ))}
          </ul>
        )}
      </LoadGate>
      {canEdit &&
        (adding ? (
          <NewProfile
            clientId={client.id}
            onDone={async () => {
              setAdding(false);
              await profiles.reload();
            }}
            onCancel={() => setAdding(false)}
          />
        ) : (
          <div className="actions">
            <button type="button" onClick={() => setAdding(true)}>
              Profiel toevoegen
            </button>
          </div>
        ))}
      <SpeakPause client={client} onClientChange={onClientChange} />
    </div>
  );
}

function ProfileFields({ value, onChange, errors }: { value: ProfileForm; onChange: (v: ProfileForm) => void; errors: Record<string, string> }) {
  return (
    <div className="grid-2">
      <Field label="Naam" error={errors.name}>
        {(p) => <input {...p} value={value.name} onChange={(e) => onChange({ ...value, name: e.target.value })} required maxLength={40} />}
      </Field>
      <Field label={`Spreeksnelheid: ${formatNumber(value.speech_rate, 2)}×`} hint="0,7 is langzaam, 1,0 normaal, 1,3 snel." error={errors.speech_rate}>
        {(p) => (
          <input
            {...p}
            type="range"
            min={0.7}
            max={1.3}
            step={0.05}
            value={value.speech_rate}
            aria-valuetext={`${formatNumber(value.speech_rate, 2)} keer`}
            onChange={(e) => onChange({ ...value, speech_rate: Number(e.target.value) })}
          />
        )}
      </Field>
      <Field label="Antwoord wachttijd (seconden)" hint="Zo lang wacht de slingbag op een knop voordat hij het opnieuw vraagt (10–600)." error={errors.answer_wait_s}>
        {(p) => (
          <input
            {...p}
            type="number"
            min={10}
            max={600}
            step={5}
            value={value.answer_wait_s}
            onChange={(e) => onChange({ ...value, answer_wait_s: Number(e.target.value) })}
          />
        )}
      </Field>
      <div className="field checkbox-group">
        <label className="checkbox">
          <input type="checkbox" checked={value.button_explanation} onChange={(e) => onChange({ ...value, button_explanation: e.target.checked })} />
          Knopuitleg: de slingbag zegt welke knop wat doet
        </label>
        <label className="checkbox">
          <input type="checkbox" checked={value.short_steps} onChange={(e) => onChange({ ...value, short_steps: e.target.checked })} />
          Korte stappen: de korte versie van elke stap gebruiken
        </label>
      </div>
    </div>
  );
}

function ProfileCard({ profile, clientId, active, canEdit, onSaved }: { profile: Profile; clientId: string; active: boolean; canEdit: boolean; onSaved: () => void }) {
  const { api } = useAuth();
  const action = useAction();
  const [draft, setDraft] = useState<ProfileForm | null>(null);

  async function save(event: FormEvent) {
    event.preventDefault();
    if (!draft) return;
    const ok = await action.run(
      () => unwrap(api.PATCH("/v1/clients/{clientId}/profiles/{profileId}", { params: { path: { clientId, profileId: profile.id } }, body: draft })),
      "Profiel opgeslagen.",
    );
    if (ok) {
      setDraft(null);
      onSaved();
    }
  }

  return (
    <div>
      <div className="card-header">
        <h3>{profile.name}</h3>
        {active && <Badge tone="goed">Actief</Badge>}
      </div>
      {draft ? (
        <form onSubmit={save} className="inline-form" aria-label={`Profiel ${profile.name} wijzigen`}>
          <ProfileFields value={draft} onChange={setDraft} errors={action.fields} />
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
        <>
          <dl className="facts">
            <div className="fact">
              <dt>Spreeksnelheid</dt>
              <dd>{formatNumber(profile.speech_rate, 2)}×</dd>
            </div>
            <div className="fact">
              <dt>Antwoord wachttijd</dt>
              <dd>{profile.answer_wait_s} s</dd>
            </div>
            <div className="fact">
              <dt>Knopuitleg</dt>
              <dd>{profile.button_explanation ? "Aan" : "Uit"}</dd>
            </div>
            <div className="fact">
              <dt>Korte stappen</dt>
              <dd>{profile.short_steps ? "Aan" : "Uit"}</dd>
            </div>
          </dl>
          {canEdit && (
            <button
              type="button"
              className="secondary"
              onClick={() =>
                setDraft({
                  name: profile.name,
                  speech_rate: profile.speech_rate,
                  answer_wait_s: profile.answer_wait_s,
                  button_explanation: profile.button_explanation,
                  short_steps: profile.short_steps,
                })
              }
            >
              Wijzigen<span className="sr-only"> ({profile.name})</span>
            </button>
          )}
        </>
      )}
      <ActionFeedback action={action} />
    </div>
  );
}

function NewProfile({ clientId, onDone, onCancel }: { clientId: string; onDone: () => Promise<void>; onCancel: () => void }) {
  const { api } = useAuth();
  const action = useAction();
  const [draft, setDraft] = useState<ProfileForm>(newProfile);

  async function save(event: FormEvent) {
    event.preventDefault();
    const ok = await action.run(() => unwrap(api.POST("/v1/clients/{clientId}/profiles", { params: { path: { clientId } }, body: draft })));
    if (ok) await onDone();
  }

  return (
    <Section title="Nieuw profiel">
      <form onSubmit={save} className="inline-form">
        <ProfileFields value={draft} onChange={setDraft} errors={action.fields} />
        <ActionFeedback action={action} />
        <div className="actions">
          <button type="submit" disabled={action.busy}>
            Profiel toevoegen
          </button>
          <button type="button" className="secondary" onClick={onCancel}>
            Annuleren
          </button>
        </div>
      </form>
    </Section>
  );
}

function SpeakPause({ client, onClientChange }: Props) {
  const { api } = useAuth();
  const { canEdit } = usePermissions();
  const action = useAction();
  const current = client.help_settings.spreekpauze_s ?? 1.6;
  const [value, setValue] = useState(current);

  async function save(event: FormEvent) {
    event.preventDefault();
    const updated = await action.run(
      () =>
        unwrap(
          api.PATCH("/v1/clients/{clientId}", {
            params: { path: { clientId: client.id } },
            body: { help_settings: { ...client.help_settings, spreekpauze_s: value } },
          }),
        ),
      "Spreekpauze opgeslagen.",
    );
    if (updated) onClientChange(updated);
  }

  return (
    <Section title="Spreekpauze van de hulpknop">
      <p className="muted">
        Zo lang mag de cliënt stil zijn tijdens het praten met de hulpknop voordat de slingbag antwoordt. Iemand die
        langzaam praat of zoekt naar woorden heeft een langere pauze nodig. Dit geldt voor alle profielen.
      </p>
      {canEdit ? (
        <form onSubmit={save} className="inline-form">
          <Field label={`Spreekpauze: ${formatNumber(value, 1)} seconden`} hint="Tussen 0,6 en 5 seconden." error={action.fields["help_settings.spreekpauze_s"]}>
            {(p) => (
              <input
                {...p}
                type="range"
                min={0.6}
                max={5}
                step={0.1}
                value={value}
                aria-valuetext={`${formatNumber(value, 1)} seconden`}
                onChange={(e) => setValue(Number(e.target.value))}
              />
            )}
          </Field>
          <div className="actions">
            <button type="submit" disabled={action.busy || value === current}>
              Opslaan
            </button>
          </div>
          <ActionFeedback action={action} />
        </form>
      ) : (
        <p>{formatNumber(current, 1)} seconden</p>
      )}
    </Section>
  );
}
