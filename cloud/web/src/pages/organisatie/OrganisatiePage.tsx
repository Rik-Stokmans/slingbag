// Organisatie: naam, locaties, medewerkers met hun rol (en uitnodigen), AI-instellingen en auditlog.
// Iedereen ziet de gegevens; alleen een beheerder kan ze wijzigen.
import { useState, type FormEvent } from "react";
import type { Role, Schemas } from "../../api/client";
import { unwrap, useAction, useLoad, type LoadState } from "../../api/useApi";
import { roleLabels, useAuth } from "../../auth/AuthContext";
import { usePermissions } from "../../auth/permissions";
import { ActionFeedback, Badge, ConfirmButton, Field, LoadGate, PageHeader, Section } from "../../components/ui";
import { formatDate, formatDateTime } from "../../lib/format";
import { AiSettingsSection } from "./AiSettingsSection";

const roles: Role[] = ["admin", "begeleider", "alleen_lezen"];

const roleHelp: Record<Role, string> = {
  admin: "beheert de organisatie, medewerkers en AI-instellingen, en kan alles wat een begeleider kan",
  begeleider: "wijzigt sjablonen, cliënten en apparaten en bedient slingbags",
  alleen_lezen: "kan alles bekijken maar niets wijzigen",
};

export function OrganisatiePage() {
  const { api } = useAuth();
  const { isAdmin } = usePermissions();
  const org = useLoad(() => api.GET("/v1/org"), [api]);
  const locations = useLoad(() => api.GET("/v1/locations"), [api]);

  return (
    <section className="page">
      <PageHeader
        title="Organisatie"
        intro="Gegevens van je zorgorganisatie, de locaties en de medewerkers met hun rol."
      />
      {!isAdmin && <p className="muted read-only-note">Alleen een beheerder kan deze gegevens wijzigen.</p>}
      <OrgSection state={org} />
      <LocationsSection state={locations} />
      <StaffSection locations={locations.data?.items ?? []} />
      <AiSettingsSection />
      {isAdmin && <AuditSection />}
    </section>
  );
}

function OrgSection({ state }: { state: LoadState<Schemas["Organisation"]> }) {
  const { api } = useAuth();
  const { isAdmin } = usePermissions();
  const action = useAction();
  const [name, setName] = useState<string | null>(null);

  async function save(event: FormEvent) {
    event.preventDefault();
    const updated = await action.run(() => unwrap(api.PATCH("/v1/org", { body: { name: name ?? "" } })), "Naam opgeslagen.");
    if (updated) {
      state.setData(updated);
      setName(null);
    }
  }

  return (
    <Section
      title="Gegevens"
      actions={
        isAdmin &&
        name === null &&
        state.data && (
          <button type="button" className="secondary" onClick={() => setName(state.data!.name)}>
            Naam wijzigen
          </button>
        )
      }
    >
      <LoadGate state={state}>
        {(o) =>
          name !== null ? (
            <form onSubmit={save} className="inline-form" aria-label="Naam van de organisatie">
              <Field label="Naam" error={action.fields.name}>
                {(p) => <input {...p} value={name} onChange={(e) => setName(e.target.value)} maxLength={120} />}
              </Field>
              <div className="actions">
                <button type="submit" disabled={action.busy}>
                  Opslaan
                </button>
                <button type="button" className="secondary" onClick={() => setName(null)}>
                  Annuleren
                </button>
              </div>
            </form>
          ) : (
            <dl className="facts">
              <div className="fact">
                <dt>Naam</dt>
                <dd>{o.name}</dd>
              </div>
              <div className="fact">
                <dt>Korte naam</dt>
                <dd>{o.slug}</dd>
              </div>
              <div className="fact">
                <dt>Op het platform sinds</dt>
                <dd>{formatDate(o.created_at)}</dd>
              </div>
            </dl>
          )
        }
      </LoadGate>
      <ActionFeedback action={action} />
    </Section>
  );
}

function LocationsSection({ state }: { state: LoadState<{ items: Schemas["Location"][] }> }) {
  const { api } = useAuth();
  const { isAdmin } = usePermissions();
  const action = useAction();
  const [draft, setDraft] = useState<(Schemas["LocationInput"] & { id?: string }) | null>(null);

  async function save(event: FormEvent) {
    event.preventDefault();
    if (!draft) return;
    const body = { name: draft.name.trim(), address: draft.address?.trim() || null };
    const saved = await action.run(
      () =>
        unwrap(
          draft.id
            ? api.PATCH("/v1/locations/{locationId}", { params: { path: { locationId: draft.id } }, body })
            : api.POST("/v1/locations", { body }),
        ),
      draft.id ? "Locatie opgeslagen." : "Locatie toegevoegd.",
    );
    if (saved) {
      setDraft(null);
      await state.reload();
    }
  }

  async function archive(location: Schemas["Location"]) {
    const ok = await action.run(
      () => unwrap(api.DELETE("/v1/locations/{locationId}", { params: { path: { locationId: location.id } } })).then(() => true),
      `${location.name} is gearchiveerd.`,
    );
    if (ok) await state.reload();
  }

  return (
    <Section
      title="Locaties"
      actions={
        isAdmin &&
        !draft && (
          <button type="button" className="secondary" onClick={() => setDraft({ name: "", address: "" })}>
            Locatie toevoegen
          </button>
        )
      }
    >
      {draft && (
        <form onSubmit={save} className="inline-form" aria-label={draft.id ? "Locatie wijzigen" : "Nieuwe locatie"}>
          <div className="grid-2">
            <Field label="Naam van de locatie" error={action.fields.name}>
              {(p) => <input {...p} value={draft.name} onChange={(e) => setDraft({ ...draft, name: e.target.value })} maxLength={120} required />}
            </Field>
            <Field label="Adres (optioneel)" error={action.fields.address}>
              {(p) => <input {...p} value={draft.address ?? ""} onChange={(e) => setDraft({ ...draft, address: e.target.value })} maxLength={300} />}
            </Field>
          </div>
          <div className="actions">
            <button type="submit" disabled={action.busy}>
              {draft.id ? "Opslaan" : "Toevoegen"}
            </button>
            <button type="button" className="secondary" onClick={() => setDraft(null)}>
              Annuleren
            </button>
          </div>
        </form>
      )}
      <ActionFeedback action={action} />
      <LoadGate state={state}>
        {(data) =>
          data.items.length === 0 ? (
            <p className="muted">Nog geen locaties.</p>
          ) : (
            <ul className="list" aria-label="Locaties">
              {data.items.map((l) => (
                <li key={l.id} className="list-item">
                  <div>
                    <strong>{l.name}</strong>
                    {l.address && <div className="muted small">{l.address}</div>}
                  </div>
                  {isAdmin && (
                    <div className="actions small">
                      <button type="button" className="secondary" onClick={() => setDraft({ id: l.id, name: l.name, address: l.address ?? "" })}>
                        Wijzigen<span className="sr-only"> {l.name}</span>
                      </button>
                      <ConfirmButton label="Archiveren" confirmLabel="Ja, archiveren" question={`${l.name} archiveren?`} onConfirm={() => archive(l)} />
                    </div>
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

function StaffSection({ locations }: { locations: Schemas["Location"][] }) {
  const { api, session } = useAuth();
  const { isAdmin } = usePermissions();
  const staff = useLoad(() => api.GET("/v1/staff"), [api]);
  const action = useAction();
  const [inviting, setInviting] = useState(false);

  async function update(member: Schemas["StaffMember"], body: Schemas["StaffUpdate"], message: string) {
    const updated = await action.run(() => unwrap(api.PATCH("/v1/staff/{userId}", { params: { path: { userId: member.user_id } }, body })), message);
    if (updated) staff.setData((current) => current && { items: current.items.map((s) => (s.user_id === updated.user_id ? updated : s)) });
  }

  async function remove(member: Schemas["StaffMember"]) {
    const ok = await action.run(
      () => unwrap(api.DELETE("/v1/staff/{userId}", { params: { path: { userId: member.user_id } } })).then(() => true),
      `${member.display_name || member.email} is uit de organisatie verwijderd.`,
    );
    if (ok) await staff.reload();
  }

  const locationName = (id: string | null | undefined) => locations.find((l) => l.id === id)?.name;

  return (
    <Section
      title="Medewerkers"
      actions={
        isAdmin &&
        !inviting && (
          <button type="button" className="secondary" onClick={() => setInviting(true)}>
            Medewerker uitnodigen
          </button>
        )
      }
    >
      <details className="muted small">
        <summary>Wat mag elke rol?</summary>
        <ul>
          {roles.map((r) => (
            <li key={r}>
              <strong>{roleLabels[r]}</strong>: {roleHelp[r]}.
            </li>
          ))}
        </ul>
      </details>
      {inviting && (
        <InviteForm
          locations={locations}
          onCancel={() => setInviting(false)}
          onInvited={(member) => {
            setInviting(false);
            staff.setData((current) => ({ items: [...(current?.items ?? []), member] }));
          }}
        />
      )}
      <ActionFeedback action={action} />
      <LoadGate state={staff}>
        {(data) => (
          <div className="table-wrap">
            <table>
              <caption className="sr-only">Medewerkers met rol en locatie</caption>
              <thead>
                <tr>
                  <th scope="col">Naam</th>
                  <th scope="col">Rol</th>
                  <th scope="col">Locatie</th>
                  {isAdmin && (
                    <th scope="col">
                      <span className="sr-only">Acties</span>
                    </th>
                  )}
                </tr>
              </thead>
              <tbody>
                {data.items.map((m) => {
                  const label = m.display_name || m.email || "Onbekend";
                  const isMe = m.user_id === session?.identity.user_id;
                  return (
                    <tr key={m.user_id}>
                      <td>
                        {label}
                        {m.email && m.display_name && <div className="muted small">{m.email}</div>}
                        {m.invited && (
                          <>
                            {" "}
                            <Badge tone="info">Uitgenodigd</Badge>
                          </>
                        )}
                        {isMe && <span className="muted small"> (jij)</span>}
                      </td>
                      <td>
                        {isAdmin ? (
                          <select
                            aria-label={`Rol van ${label}`}
                            value={m.role}
                            onChange={(e) => void update(m, { role: e.target.value as Role }, `Rol van ${label} gewijzigd.`)}
                          >
                            {roles.map((r) => (
                              <option key={r} value={r}>
                                {roleLabels[r]}
                              </option>
                            ))}
                          </select>
                        ) : (
                          roleLabels[m.role]
                        )}
                      </td>
                      <td>
                        {isAdmin ? (
                          <select
                            aria-label={`Locatie van ${label}`}
                            value={m.location_id ?? ""}
                            onChange={(e) => void update(m, { location_id: e.target.value || null }, `Locatie van ${label} gewijzigd.`)}
                          >
                            <option value="">Alle locaties</option>
                            {locations.map((l) => (
                              <option key={l.id} value={l.id}>
                                {l.name}
                              </option>
                            ))}
                          </select>
                        ) : (
                          locationName(m.location_id) ?? "Alle locaties"
                        )}
                      </td>
                      {isAdmin && (
                        <td>
                          {!isMe && (
                            <ConfirmButton
                              label="Verwijderen"
                              confirmLabel="Ja, verwijderen"
                              question={`${label} uit de organisatie verwijderen?`}
                              onConfirm={() => remove(m)}
                            />
                          )}
                        </td>
                      )}
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </LoadGate>
    </Section>
  );
}

function InviteForm({
  locations,
  onCancel,
  onInvited,
}: {
  locations: Schemas["Location"][];
  onCancel: () => void;
  onInvited: (member: Schemas["StaffMember"]) => void;
}) {
  const { api } = useAuth();
  const action = useAction();
  const [form, setForm] = useState<Schemas["StaffInput"]>({ email: "", display_name: "", role: "begeleider", location_id: null });

  async function submit(event: FormEvent) {
    event.preventDefault();
    const member = await action.run(() =>
      unwrap(
        api.POST("/v1/staff", {
          body: {
            email: form.email.trim(),
            role: form.role,
            location_id: form.location_id ?? null,
            ...(form.display_name?.trim() ? { display_name: form.display_name.trim() } : {}),
          },
        }),
      ),
    );
    if (member) onInvited(member);
  }

  return (
    <form onSubmit={submit} noValidate className="inline-form" aria-label="Medewerker uitnodigen">
      <div className="grid-2">
        <Field label="E-mailadres" error={action.fields.email}>
          {(p) => <input {...p} type="email" value={form.email} onChange={(e) => setForm({ ...form, email: e.target.value })} required autoComplete="off" />}
        </Field>
        <Field label="Naam (optioneel)" error={action.fields.display_name}>
          {(p) => <input {...p} value={form.display_name ?? ""} onChange={(e) => setForm({ ...form, display_name: e.target.value })} maxLength={120} />}
        </Field>
        <Field label="Rol" error={action.fields.role}>
          {(p) => (
            <select {...p} value={form.role} onChange={(e) => setForm({ ...form, role: e.target.value as Role })}>
              {roles.map((r) => (
                <option key={r} value={r}>
                  {roleLabels[r]}
                </option>
              ))}
            </select>
          )}
        </Field>
        <Field label="Locatie" error={action.fields.location_id}>
          {(p) => (
            <select {...p} value={form.location_id ?? ""} onChange={(e) => setForm({ ...form, location_id: e.target.value || null })}>
              <option value="">Alle locaties</option>
              {locations.map((l) => (
                <option key={l.id} value={l.id}>
                  {l.name}
                </option>
              ))}
            </select>
          )}
        </Field>
      </div>
      <p className="muted small">
        De medewerker logt in met dit e-mailadres en komt dan direct in jullie organisatie terecht. Tot die tijd staat er
        ‘uitgenodigd’ bij.
      </p>
      <ActionFeedback action={action} />
      <div className="actions">
        <button type="submit" disabled={action.busy}>
          Uitnodigen
        </button>
        <button type="button" className="secondary" onClick={onCancel}>
          Annuleren
        </button>
      </div>
    </form>
  );
}

const actionLabels: Record<string, string> = {
  "org.updated": "Organisatie gewijzigd",
  "location.created": "Locatie toegevoegd",
  "staff.invited": "Medewerker uitgenodigd",
  "staff.updated": "Medewerker gewijzigd",
  "client.created": "Cliënt toegevoegd",
  "template.created": "Sjabloon gemaakt",
  "template.version_created": "Nieuwe sjabloonversie",
  "pairing_code.created": "Koppelcode gemaakt",
  "device.paired": "Slingbag gekoppeld",
  "device.revoked": "Slingbag ontkoppeld",
};

function AuditSection() {
  const { api } = useAuth();
  const log = useLoad(() => api.GET("/v1/audit-log", { params: { query: { limit: 20 } } }), [api]);
  return (
    <Section title="Auditlog (laatste 20)">
      <p className="muted small">Wie wat heeft gewijzigd. Alleen zichtbaar voor beheerders.</p>
      <LoadGate state={log}>
        {(data) =>
          data.items.length === 0 ? (
            <p className="muted">Nog niets vastgelegd.</p>
          ) : (
            <ul className="list compact">
              {data.items.map((e) => (
                <li key={e.id} className="list-item">
                  <span>{actionLabels[e.action] ?? e.action}</span>
                  <span className="muted small">
                    {e.actor_device_id ? "door een slingbag" : "door een medewerker"} · {formatDateTime(e.created_at)}
                  </span>
                </li>
              ))}
            </ul>
          )
        }
      </LoadGate>
    </Section>
  );
}
