// Alle slingbags van de organisatie: status, instellingenversie en een nieuwe slingbag koppelen.
import { useEffect, useState, type FormEvent } from "react";
import { Link, useSearchParams } from "react-router";
import type { Schemas } from "../../api/client";
import { useLive } from "../../api/LiveContext";
import { unwrap, useAction, useLoad } from "../../api/useApi";
import { useAuth } from "../../auth/AuthContext";
import { usePermissions } from "../../auth/permissions";
import { ActionFeedback, Badge, Field, LoadGate, PageHeader, ReadOnlyNote, Section } from "../../components/ui";
import { formatDateTime, formatRelative } from "../../lib/format";

type Device = Schemas["Device"];

/** Verbonden, alleen via een telefoon gezien, offline of ontkoppeld. */
export function OnlineBadge({ device }: { device: Pick<Device, "online" | "revoked_at" | "last_seen_via"> }) {
  if (device.revoked_at) return <Badge tone="fout">Ontkoppeld</Badge>;
  if (device.online) return <Badge tone="goed">Online</Badge>;
  if (device.last_seen_via === "relay") return <Badge tone="info">Offline, via telefoon gezien</Badge>;
  return <Badge tone="neutraal">Offline</Badge>;
}

/** Heeft de slingbag de nieuwste instellingen al toegepast? */
export function SettingsState({ device }: { device: Pick<Device, "settings_version" | "applied_version"> }) {
  if (device.settings_version === 0) return <span className="muted">Nog geen instellingen verstuurd</span>;
  if (device.applied_version >= device.settings_version) return <span>Instellingen bijgewerkt (versie {device.applied_version})</span>;
  return (
    <span>
      <Badge tone="let-op">Wacht op versie {device.settings_version}</Badge> <span className="muted">nu {device.applied_version}</span>
    </span>
  );
}

export function ApparatenPage() {
  const { api } = useAuth();
  const { canEdit } = usePermissions();
  const [search, setSearch] = useSearchParams();
  const clientFilter = search.get("client") ?? "";
  const [showRevoked, setShowRevoked] = useState(false);
  const clients = useLoad(() => api.GET("/v1/clients"), [api]);
  const devices = useLoad(
    () =>
      api.GET("/v1/devices", {
        params: { query: { ...(clientFilter ? { client_id: clientFilter } : {}), ...(showRevoked ? { include_revoked: true } : {}) } },
      }),
    [api, clientFilter, showRevoked],
  );

  // Online/offline live bijwerken zonder de lijst opnieuw te laden.
  useLive((message) => {
    if (message.t !== "device_status") return;
    devices.setData((current) =>
      current
        ? {
            items: current.items.map((d) =>
              d.id === message.device_id
                ? { ...d, online: message.online, applied_version: message.status?.settings_version ?? d.applied_version, last_seen_at: message.status?.ts ?? d.last_seen_at }
                : d,
            ),
          }
        : current,
    );
  });

  const clientName = (id: string | null | undefined) => clients.data?.items.find((c) => c.id === id)?.display_name;

  return (
    <section className="page">
      <PageHeader
        title="Apparaten"
        intro="De slingbags van je organisatie. Ze halen hun instellingen zelf op via de thuiswifi; lukt dat niet, dan kan een telefoon via Bluetooth helpen."
        actions={
          <Link to="/apparaten/bluetooth" className="button secondary">
            Bluetooth
          </Link>
        }
      />
      {!canEdit && <ReadOnlyNote />}

      <Section title="Slingbags">
        <div className="filters">
          <Field label="Cliënt">
            {(p) => (
              <select
                {...p}
                value={clientFilter}
                onChange={(e) => setSearch(e.target.value ? { client: e.target.value } : {}, { replace: true })}
              >
                <option value="">Alle cliënten</option>
                {clients.data?.items.map((c) => (
                  <option key={c.id} value={c.id}>
                    {c.display_name} ({c.code})
                  </option>
                ))}
              </select>
            )}
          </Field>
          <label className="checkbox">
            <input type="checkbox" checked={showRevoked} onChange={(e) => setShowRevoked(e.target.checked)} /> Ook ontkoppelde tonen
          </label>
        </div>
        <LoadGate state={devices}>
          {(data) =>
            data.items.length === 0 ? (
              <p className="muted">{clientFilter ? "Deze cliënt heeft nog geen slingbag." : "Nog geen slingbags gekoppeld."}</p>
            ) : (
              <ul className="list" aria-label="Slingbags">
                {data.items.map((d) => (
                  <li key={d.id} className="list-item">
                    <div>
                      <Link to={`/apparaten/${d.id}`}>
                        <strong>{d.name}</strong>
                      </Link>
                      <div className="muted small">
                        {clientName(d.client_id) ?? "Geen cliënt"} · <SettingsState device={d} />
                      </div>
                    </div>
                    <div className="meta">
                      <OnlineBadge device={d} />
                      <span className="muted small">Laatst gezien {formatRelative(d.last_seen_at)}</span>
                    </div>
                  </li>
                ))}
              </ul>
            )
          }
        </LoadGate>
      </Section>

      {canEdit && <PairingSection clients={clients.data?.items ?? []} preselect={clientFilter} onDone={() => void devices.reload()} />}
    </section>
  );
}

/** Seconden tot het moment, elke seconde bijgewerkt. */
function useCountdown(until: string | null): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!until) return;
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [until]);
  return until ? Math.max(0, Math.round((Date.parse(until) - now) / 1000)) : 0;
}

function PairingSection({ clients, preselect, onDone }: { clients: Schemas["Client"][]; preselect: string; onDone: () => void }) {
  const { api } = useAuth();
  const action = useAction();
  const [clientId, setClientId] = useState(preselect);
  const [code, setCode] = useState<Schemas["PairingCode"] | null>(null);
  const left = useCountdown(code?.expires_at ?? null);

  useEffect(() => setClientId((current) => current || preselect), [preselect]);

  async function create(event: FormEvent) {
    event.preventDefault();
    if (!clientId) return;
    const created = await action.run(() => unwrap(api.POST("/v1/clients/{clientId}/pairing-codes", { params: { path: { clientId } } })));
    if (created) setCode(created);
  }

  const expired = code !== null && left === 0;
  const client = clients.find((c) => c.id === (code?.client_id ?? clientId));

  return (
    <Section title="Slingbag koppelen">
      <p className="muted">
        Maak een koppelcode voor de cliënt. De code werkt één keer en is kort geldig. Zet de slingbag in koppelmodus (een nieuwe
        slingbag staat daar vanzelf in; anders geel en blauw samen 5 seconden vasthouden).
      </p>
      <form onSubmit={create} className="inline-form" aria-label="Koppelcode maken">
        <Field label="Voor cliënt" error={action.fields.client_id}>
          {(p) => (
            <select {...p} value={clientId} onChange={(e) => setClientId(e.target.value)} required>
              <option value="">Kies een cliënt</option>
              {clients
                .filter((c) => !c.archived_at)
                .map((c) => (
                  <option key={c.id} value={c.id}>
                    {c.display_name} ({c.code})
                  </option>
                ))}
            </select>
          )}
        </Field>
        <div className="actions">
          <button type="submit" disabled={!clientId || action.busy}>
            {code ? "Nieuwe code maken" : "Koppelcode maken"}
          </button>
        </div>
      </form>
      <ActionFeedback action={action} />
      {code && (
        <div className="pairing-code" aria-live="polite">
          <p>
            Koppelcode voor {client?.display_name ?? "de cliënt"}:
          </p>
          <p className="code-display" aria-label={`Koppelcode ${code.code.split("").join(" ")}`}>
            {code.code}
          </p>
          {expired ? (
            <p className="error" role="alert">
              Deze code is verlopen. Maak een nieuwe.
            </p>
          ) : (
            <p className="muted">
              Nog {Math.floor(left / 60)}:{String(left % 60).padStart(2, "0")} minuten geldig (tot {formatDateTime(code.expires_at)}).
            </p>
          )}
          <h3>Hoe vul je de code in?</h3>
          <ul>
            <li>
              <strong>Android-telefoon of computer (Chrome of Edge):</strong> ga naar{" "}
              <Link to={`/apparaten/bluetooth?code=${encodeURIComponent(code.code)}`}>Bluetooth</Link>, kies de slingbag en vul de
              thuiswifi en deze code in.
            </li>
            <li>
              <strong>iPhone:</strong> verbind met het wifinetwerk ‘Slingbag’ (wachtwoord slingbag-demo), open http://10.42.0.1/koppelen
              en vul daar de thuiswifi en deze code in.
            </li>
          </ul>
          <button type="button" className="secondary" onClick={onDone}>
            Lijst verversen
          </button>
        </div>
      )}
    </Section>
  );
}
