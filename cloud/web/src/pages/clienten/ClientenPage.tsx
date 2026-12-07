// Alle cliënten: zoeken, filteren op locatie en een nieuwe cliënt toevoegen.
import { useEffect, useState, type FormEvent } from "react";
import { Link, useNavigate } from "react-router";
import type { Schemas } from "../../api/client";
import { unwrap, useAction, useLoad } from "../../api/useApi";
import { useAuth } from "../../auth/AuthContext";
import { usePermissions } from "../../auth/permissions";
import { ActionFeedback, Badge, Field, LoadGate, PageHeader, ReadOnlyNote, Section } from "../../components/ui";

/** Stelt het zoeken even uit zodat niet elke toetsaanslag een verzoek wordt. */
function useDebounced<T>(value: T, ms = 250): T {
  const [current, setCurrent] = useState(value);
  useEffect(() => {
    const timer = setTimeout(() => setCurrent(value), ms);
    return () => clearTimeout(timer);
  }, [value, ms]);
  return current;
}

export function ClientenPage() {
  const { api } = useAuth();
  const { canEdit } = usePermissions();
  const [query, setQuery] = useState("");
  const [location, setLocation] = useState("");
  const [archived, setArchived] = useState(false);
  const [adding, setAdding] = useState(false);
  const q = useDebounced(query.trim());
  const locations = useLoad(() => api.GET("/v1/locations"), [api]);
  const clients = useLoad(
    () =>
      api.GET("/v1/clients", {
        params: { query: { ...(q ? { q } : {}), ...(location ? { location_id: location } : {}), ...(archived ? { include_archived: true } : {}) } },
      }),
    [api, q, location, archived],
  );
  const locationName = (id: string | null | undefined) => locations.data?.items.find((l) => l.id === id)?.name;

  return (
    <section className="page">
      <PageHeader
        title="Cliënten"
        intro="Per cliënt de activiteiten, profielen, planning en de gekoppelde slingbag. Namen blijven binnen je organisatie; de slingbag kent alleen wat hij nodig heeft."
        actions={
          canEdit &&
          !adding && (
            <button type="button" onClick={() => setAdding(true)}>
              Cliënt toevoegen
            </button>
          )
        }
      />
      {!canEdit && <ReadOnlyNote />}
      {adding && <NewClientForm locations={locations.data?.items ?? []} onCancel={() => setAdding(false)} />}
      <Section title="Overzicht">
        <div className="filters" role="search">
          <Field label="Zoeken op naam of code">
            {(p) => <input {...p} type="search" value={query} onChange={(e) => setQuery(e.target.value)} maxLength={60} />}
          </Field>
          <Field label="Locatie">
            {(p) => (
              <select {...p} value={location} onChange={(e) => setLocation(e.target.value)}>
                <option value="">Alle locaties</option>
                {locations.data?.items
                  .filter((l) => !l.archived_at)
                  .map((l) => (
                    <option key={l.id} value={l.id}>
                      {l.name}
                    </option>
                  ))}
              </select>
            )}
          </Field>
          <label className="checkbox">
            <input type="checkbox" checked={archived} onChange={(e) => setArchived(e.target.checked)} /> Ook gearchiveerde tonen
          </label>
        </div>
        <LoadGate state={clients}>
          {(data) =>
            data.items.length === 0 ? (
              <p className="muted">{q || location ? "Geen cliënten gevonden." : "Nog geen cliënten."}</p>
            ) : (
              <ul className="list" aria-label="Cliënten">
                {data.items.map((c) => (
                  <li key={c.id} className="list-item">
                    <div>
                      <Link to={`/clienten/${c.id}`}>
                        <strong>{c.display_name}</strong>
                      </Link>
                      <div className="muted small">
                        {c.code}
                        {c.location_id && <> · {locationName(c.location_id)}</>}
                        {c.language === "en" && <> · Engels</>}
                      </div>
                    </div>
                    <div className="meta">
                      {c.archived_at && <Badge tone="let-op">Gearchiveerd</Badge>}
                      {c.devices?.length ? (
                        <Badge tone="goed">{c.devices.length === 1 ? "Slingbag gekoppeld" : `${c.devices.length} slingbags`}</Badge>
                      ) : (
                        <Badge tone="neutraal">Geen slingbag</Badge>
                      )}
                    </div>
                  </li>
                ))}
              </ul>
            )
          }
        </LoadGate>
      </Section>
    </section>
  );
}

function NewClientForm({ locations, onCancel }: { locations: Schemas["Location"][]; onCancel: () => void }) {
  const { api } = useAuth();
  const navigate = useNavigate();
  const action = useAction();
  const [form, setForm] = useState<Schemas["ClientInput"]>({ code: "", display_name: "", location_id: null, language: "nl" });

  async function submit(event: FormEvent) {
    event.preventDefault();
    const created = await action.run(() =>
      unwrap(api.POST("/v1/clients", { body: { ...form, code: form.code.trim(), display_name: form.display_name.trim() } })),
    );
    if (created) navigate(`/clienten/${created.id}`);
  }

  return (
    <Section title="Nieuwe cliënt">
      <form onSubmit={submit} noValidate aria-label="Nieuwe cliënt">
        <div className="grid-2">
          <Field label="Naam (zoals collega's de cliënt kennen)" error={action.fields.display_name}>
            {(p) => <input {...p} value={form.display_name} onChange={(e) => setForm({ ...form, display_name: e.target.value })} maxLength={120} required />}
          </Field>
          <Field label="Code" hint="Een pseudoniem, bijvoorbeeld C-0042. Komt in trends en logboeken." error={action.fields.code}>
            {(p) => <input {...p} value={form.code} onChange={(e) => setForm({ ...form, code: e.target.value })} maxLength={32} required />}
          </Field>
          <Field label="Locatie" error={action.fields.location_id}>
            {(p) => (
              <select {...p} value={form.location_id ?? ""} onChange={(e) => setForm({ ...form, location_id: e.target.value || null })}>
                <option value="">Geen locatie</option>
                {locations
                  .filter((l) => !l.archived_at)
                  .map((l) => (
                    <option key={l.id} value={l.id}>
                      {l.name}
                    </option>
                  ))}
              </select>
            )}
          </Field>
          <Field label="Taal van de slingbag" error={action.fields.language}>
            {(p) => (
              <select {...p} value={form.language ?? "nl"} onChange={(e) => setForm({ ...form, language: e.target.value as Schemas["Language"] })}>
                <option value="nl">Nederlands</option>
                <option value="en">Engels</option>
              </select>
            )}
          </Field>
        </div>
        <p className="muted small">De cliënt krijgt meteen het profiel ‘standaard’. Activiteiten en planning voeg je daarna toe.</p>
        <ActionFeedback action={action} />
        <div className="actions">
          <button type="submit" disabled={action.busy}>
            Toevoegen
          </button>
          <button type="button" className="secondary" onClick={onCancel}>
            Annuleren
          </button>
        </div>
      </form>
    </Section>
  );
}
