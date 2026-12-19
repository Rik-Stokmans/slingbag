// Instellingen van een cliënt: basis, tijden, hulpknop en begeleider; plus wat de slingbag krijgt.
import { useState, type FormEvent } from "react";
import type { Schemas } from "../../api/client";
import { unwrap, useAction, useLoad } from "../../api/useApi";
import { useAuth } from "../../auth/AuthContext";
import { usePermissions } from "../../auth/permissions";
import { ActionFeedback, ConfirmButton, ErrorMessage, Field, LoadGate, Section } from "../../components/ui";

type Client = Schemas["Client"];

interface Props {
  client: Client;
  onClientChange: (client: Client) => void;
}

const ledLabels: Record<Schemas["LedMode"], string> = { normaal: "Normaal", discreet: "Discreet", uit: "Uit" };

function toDraft(c: Client): Schemas["ClientUpdate"] {
  return {
    display_name: c.display_name,
    code: c.code,
    location_id: c.location_id ?? null,
    language: c.language,
    volume: c.volume,
    led_mode: c.led_mode,
    timing: { ...c.timing },
    help_profile: { ...c.help_profile },
    caretaker: { ...c.caretaker },
    help_settings: { ...c.help_settings },
  };
}

export function SettingsTab({ client, onClientChange }: Props) {
  const { api } = useAuth();
  const { canEdit } = usePermissions();
  const locations = useLoad(() => api.GET("/v1/locations"), [api]);
  const preview = useLoad(() => api.GET("/v1/clients/{clientId}/settings-preview", { params: { path: { clientId: client.id } } }), [api, client.id]);
  const action = useAction();
  const [draft, setDraft] = useState<Schemas["ClientUpdate"]>(() => toDraft(client));

  const timing = draft.timing!;
  const help = draft.help_settings!;
  const helpProfile = draft.help_profile!;
  const caretaker = draft.caretaker!;

  async function save(event: FormEvent) {
    event.preventDefault();
    const updated = await action.run(
      () => unwrap(api.PATCH("/v1/clients/{clientId}", { params: { path: { clientId: client.id } }, body: draft })),
      "Instellingen opgeslagen. Stuur ze via Apparaten naar de slingbag.",
    );
    if (updated) {
      onClientChange(updated);
      setDraft(toDraft(updated));
      await preview.reload();
    }
  }

  async function archive() {
    const updated = await action.run(
      () => unwrap(api.POST("/v1/clients/{clientId}/archive", { params: { path: { clientId: client.id } } })),
      "Cliënt gearchiveerd.",
    );
    if (updated) onClientChange(updated);
  }

  const previewSection = (
    <Section title="Wat de slingbag krijgt">
      <LoadGate state={preview}>
        {(data) => (
          <>
            {data.errors.length > 0 ? (
              <ErrorMessage>Nog niet klaar om te versturen: {data.errors.join(" ")}</ErrorMessage>
            ) : (
              <p className="muted">
                Klaar om te versturen: {data.payload.activiteiten.length} activiteiten, {data.payload.planning.length} momenten in de planning en{" "}
                {data.payload.profielen.length} profielen.
              </p>
            )}
            <details>
              <summary>Instellingenpakket bekijken (zoals config.json op de slingbag)</summary>
              <pre className="code">{JSON.stringify(data.payload, null, 2)}</pre>
            </details>
          </>
        )}
      </LoadGate>
    </Section>
  );

  if (!canEdit) {
    return (
      <div className="stack">
        <Section title="Instellingen">
          <dl className="facts">
            <Fact label="Taal" value={client.language === "nl" ? "Nederlands" : "Engels"} />
            <Fact label="Volume" value={`${client.volume}%`} />
            <Fact label="Lampje" value={ledLabels[client.led_mode]} />
            <Fact label="Uitstel" value={`${client.timing.uitstel_min} min`} />
            <Fact label="Maximale pauze" value={`${client.timing.pauze_max_min} min`} />
            <Fact label="Maximale sessie" value={`${client.timing.sessie_max_min} min`} />
            <Fact label="Hulpknop" value={client.help_settings.actief === false ? "Uit" : "Aan"} />
            <Fact label="Aanspreekvorm" value={client.help_profile.aanspreekvorm ?? "je"} />
            <Fact label="Begeleider" value={client.caretaker.naam || "—"} />
          </dl>
        </Section>
        {previewSection}
      </div>
    );
  }

  return (
    <div className="stack">
      <form onSubmit={save} noValidate className="stack">
        <Section title="Basis">
          <div className="grid-2">
            <Field label="Naam waarmee de slingbag de cliënt aanspreekt" error={action.fields.display_name}>
              {(p) => <input {...p} value={draft.display_name ?? ""} onChange={(e) => setDraft({ ...draft, display_name: e.target.value })} maxLength={120} />}
            </Field>
            <Field label="Code" error={action.fields.code}>
              {(p) => <input {...p} value={draft.code ?? ""} onChange={(e) => setDraft({ ...draft, code: e.target.value })} maxLength={32} />}
            </Field>
            <Field label="Locatie">
              {(p) => (
                <select {...p} value={draft.location_id ?? ""} onChange={(e) => setDraft({ ...draft, location_id: e.target.value || null })}>
                  <option value="">Geen locatie</option>
                  {locations.data?.items.map((l) => (
                    <option key={l.id} value={l.id}>
                      {l.name}
                    </option>
                  ))}
                </select>
              )}
            </Field>
            <Field label="Taal">
              {(p) => (
                <select {...p} value={draft.language} onChange={(e) => setDraft({ ...draft, language: e.target.value as Schemas["Language"] })}>
                  <option value="nl">Nederlands</option>
                  <option value="en">Engels</option>
                </select>
              )}
            </Field>
            <Field label={`Volume: ${draft.volume}%`} error={action.fields.volume}>
              {(p) => (
                <input {...p} type="range" min={0} max={100} step={5} value={draft.volume} onChange={(e) => setDraft({ ...draft, volume: Number(e.target.value) })} />
              )}
            </Field>
            <Field label="Lampje" hint="Discreet: alleen zacht licht als de slingbag iets vraagt.">
              {(p) => (
                <select {...p} value={draft.led_mode} onChange={(e) => setDraft({ ...draft, led_mode: e.target.value as Schemas["LedMode"] })}>
                  {Object.entries(ledLabels).map(([k, v]) => (
                    <option key={k} value={k}>
                      {v}
                    </option>
                  ))}
                </select>
              )}
            </Field>
          </div>
        </Section>

        <Section title="Tijden">
          <div className="grid-3">
            <Field label="Uitstel (minuten)" hint="Na ‘later’ vraagt de slingbag het opnieuw.">
              {(p) => (
                <input {...p} type="number" min={1} max={240} value={timing.uitstel_min} onChange={(e) => setDraft({ ...draft, timing: { ...timing, uitstel_min: Number(e.target.value) } })} />
              )}
            </Field>
            <Field label="Maximale pauze (minuten)">
              {(p) => (
                <input {...p} type="number" min={1} max={240} value={timing.pauze_max_min} onChange={(e) => setDraft({ ...draft, timing: { ...timing, pauze_max_min: Number(e.target.value) } })} />
              )}
            </Field>
            <Field label="Maximale sessie (minuten)">
              {(p) => (
                <input {...p} type="number" min={5} max={480} value={timing.sessie_max_min} onChange={(e) => setDraft({ ...draft, timing: { ...timing, sessie_max_min: Number(e.target.value) } })} />
              )}
            </Field>
          </div>
        </Section>

        <Section title="Hulpknop">
          <div className="field checkbox-group">
            <label className="checkbox">
              <input type="checkbox" checked={help.actief ?? true} onChange={(e) => setDraft({ ...draft, help_settings: { ...help, actief: e.target.checked } })} />
              Hulpknop aan (blauw indrukken in rust start een gesprek)
            </label>
            <label className="checkbox">
              <input
                type="checkbox"
                checked={help.geheugen_bijwerken ?? true}
                onChange={(e) => setDraft({ ...draft, help_settings: { ...help, geheugen_bijwerken: e.target.checked } })}
              />
              Herinneringen bijwerken na een gesprek (blijven op de slingbag)
            </label>
            <label className="checkbox">
              <input
                type="checkbox"
                checked={help.gesprekken_bewaren ?? false}
                onChange={(e) => setDraft({ ...draft, help_settings: { ...help, gesprekken_bewaren: e.target.checked } })}
              />
              Gesprekken tijdelijk bewaren op de slingbag
            </label>
          </div>
          <div className="grid-3">
            <Field label="Bewaartermijn (dagen)">
              {(p) => (
                <input
                  {...p}
                  type="number"
                  min={1}
                  max={90}
                  value={help.bewaartermijn_dagen ?? 7}
                  onChange={(e) => setDraft({ ...draft, help_settings: { ...help, bewaartermijn_dagen: Number(e.target.value) } })}
                />
              )}
            </Field>
            <Field label="Stilte voor einde gesprek (s)">
              {(p) => (
                <input
                  {...p}
                  type="number"
                  min={4}
                  max={60}
                  value={help.stilte_s ?? 10}
                  onChange={(e) => setDraft({ ...draft, help_settings: { ...help, stilte_s: Number(e.target.value) } })}
                />
              )}
            </Field>
            <Field label="Maximale gespreksduur (min)">
              {(p) => (
                <input
                  {...p}
                  type="number"
                  min={2}
                  max={60}
                  value={help.gesprek_max_min ?? 20}
                  onChange={(e) => setDraft({ ...draft, help_settings: { ...help, gesprek_max_min: Number(e.target.value) } })}
                />
              )}
            </Field>
          </div>
          <div className="grid-2">
            <Field label="Aanspreekvorm">
              {(p) => (
                <select
                  {...p}
                  value={helpProfile.aanspreekvorm ?? "je"}
                  onChange={(e) => setDraft({ ...draft, help_profile: { ...helpProfile, aanspreekvorm: e.target.value as "je" | "u" } })}
                >
                  <option value="je">Je</option>
                  <option value="u">U</option>
                </select>
              )}
            </Field>
          </div>
          <Field label="Over de cliënt" hint="Wat de assistent mag weten, bijvoorbeeld hobby's. Geen medische details.">
            {(p) => (
              <textarea {...p} rows={3} maxLength={3000} value={helpProfile.over ?? ""} onChange={(e) => setDraft({ ...draft, help_profile: { ...helpProfile, over: e.target.value } })} />
            )}
          </Field>
          <Field label="Noodplan" hint="Wat de assistent zegt bij gevaar.">
            {(p) => (
              <textarea {...p} rows={2} maxLength={500} value={helpProfile.noodplan ?? ""} onChange={(e) => setDraft({ ...draft, help_profile: { ...helpProfile, noodplan: e.target.value } })} />
            )}
          </Field>
        </Section>

        <Section title="Begeleider">
          <div className="grid-2">
            <Field label="Naam (bijvoorbeeld het team)">
              {(p) => <input {...p} maxLength={60} value={caretaker.naam ?? ""} onChange={(e) => setDraft({ ...draft, caretaker: { ...caretaker, naam: e.target.value } })} />}
            </Field>
            <Field label="Relatie">
              {(p) => <input {...p} maxLength={60} value={caretaker.relatie ?? ""} onChange={(e) => setDraft({ ...draft, caretaker: { ...caretaker, relatie: e.target.value } })} />}
            </Field>
          </div>
          <label className="checkbox">
            <input type="checkbox" checked={caretaker.bereikbaar ?? false} onChange={(e) => setDraft({ ...draft, caretaker: { ...caretaker, bereikbaar: e.target.checked } })} />
            Begeleider is bereikbaar via de hulpknop
          </label>
        </Section>

        <ActionFeedback action={action} />
        <div className="actions">
          <button type="submit" disabled={action.busy}>
            Instellingen opslaan
          </button>
          {!client.archived_at && <ConfirmButton label="Cliënt archiveren" confirmLabel="Ja, archiveren" question="Deze cliënt archiveren?" onConfirm={archive} />}
        </div>
      </form>
      {previewSection}
    </div>
  );
}

function Fact({ label, value }: { label: string; value: string }) {
  return (
    <div className="fact">
      <dt>{label}</dt>
      <dd>{value}</dd>
    </div>
  );
}
