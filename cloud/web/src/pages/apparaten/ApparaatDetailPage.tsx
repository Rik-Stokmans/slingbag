// Eén slingbag: live status, live bediening, instellingen versturen, opdrachten en gebeurtenissen.
import { useState, type FormEvent } from "react";
import { Link, useNavigate, useParams } from "react-router";
import type { Schemas } from "../../api/client";
import { useLive } from "../../api/LiveContext";
import { unwrap, useAction, useLoad } from "../../api/useApi";
import { useAuth } from "../../auth/AuthContext";
import { usePermissions } from "../../auth/permissions";
import { useBluetooth } from "../../bluetooth/BluetoothContext";
import { ActionFeedback, Badge, ConfirmButton, Field, LoadGate, PageHeader, ReadOnlyNote, Section } from "../../components/ui";
import { commandLabels, formatDateTime, formatRelative, resultLabels, toestandLabels } from "../../lib/format";
import { OnlineBadge } from "./ApparatenPage";
import { LiveControl } from "./LiveControl";

export function ApparaatDetailPage() {
  const { deviceId = "" } = useParams();
  const { api } = useAuth();
  const { canEdit } = usePermissions();
  const navigate = useNavigate();
  const ble = useBluetooth();
  const device = useLoad(() => api.GET("/v1/devices/{deviceId}", { params: { path: { deviceId } } }), [api, deviceId]);
  const status = useLoad(() => api.GET("/v1/devices/{deviceId}/status", { params: { path: { deviceId } } }), [api, deviceId]);
  const commands = useLoad(() => api.GET("/v1/devices/{deviceId}/commands", { params: { path: { deviceId }, query: { limit: 10 } } }), [api, deviceId]);
  const clients = useLoad(() => api.GET("/v1/clients"), [api]);
  const meta = useAction();
  const [name, setName] = useState<string | null>(null);
  const bridge = ble.bridge?.deviceId === deviceId ? ble.bridge : null;

  const liveState = useLive((message) => {
    if (message.device_id !== deviceId) return;
    if (message.t === "device_status") {
      status.setData((current) => ({
        ...(current ?? { device_id: deviceId }),
        online: message.online,
        status: message.status,
        last_seen_at: message.status?.ts ?? current?.last_seen_at ?? null,
      }));
      device.setData((d) => (d ? { ...d, online: message.online, applied_version: message.status?.settings_version ?? d.applied_version } : d));
    } else {
      void commands.reload();
    }
  });

  async function send(request: Schemas["CommandRequest"]) {
    if (bridge) return bridge.sendCommand(request);
    const issued = await unwrap(api.POST("/v1/devices/{deviceId}/commands", { params: { path: { deviceId } }, body: request }));
    void commands.reload();
    return { cmdId: issued.token.cmd_id, delivery: issued.delivery };
  }

  async function rename(event: FormEvent) {
    event.preventDefault();
    const updated = await meta.run(
      () => unwrap(api.PATCH("/v1/devices/{deviceId}", { params: { path: { deviceId } }, body: { name: name ?? "" } })),
      "Naam opgeslagen.",
    );
    if (updated) {
      device.setData(updated);
      setName(null);
    }
  }

  async function revoke() {
    const updated = await meta.run(() => unwrap(api.POST("/v1/devices/{deviceId}/revoke", { params: { path: { deviceId } } })));
    if (updated) navigate("/apparaten");
  }

  return (
    <section className="page">
      <LoadGate state={device}>
        {(d) => {
          const client = clients.data?.items.find((c) => c.id === d.client_id);
          return (
            <>
              <PageHeader
                title={d.name}
                intro={
                  <>
                    <Link to="/apparaten">Alle apparaten</Link>
                    {client && (
                      <>
                        {" "}
                        · <Link to={`/clienten/${client.id}`}>{client.display_name}</Link>
                      </>
                    )}{" "}
                    · sleutel {d.key_fingerprint}
                  </>
                }
                actions={<OnlineBadge device={d} />}
              />
              {!canEdit && <ReadOnlyNote />}

              <Section title="Status" actions={<span className="muted small">Live: {liveState}</span>}>
                <LoadGate state={status}>{(s) => <StatusView record={s} />}</LoadGate>
              </Section>

              {canEdit && !d.revoked_at && (
                <>
                  {!d.online && !bridge && (
                    <p className="warning">
                      Deze slingbag is nu niet via wifi verbonden. Opdrachten worden ondertekend klaargezet; verbind via{" "}
                      <Link to="/apparaten/bluetooth">Bluetooth</Link> om ze door te geven.
                    </p>
                  )}
                  <LiveControl deviceId={d.id} clientId={d.client_id} send={send} bluetoothReady={Boolean(bridge)} />
                  <SettingsPackages device={d} onPublished={() => void device.reload()} />
                </>
              )}

              <Section title="Recente opdrachten">
                <LoadGate state={commands}>
                  {(data) =>
                    data.items.length === 0 ? (
                      <p className="muted">Nog geen opdrachten.</p>
                    ) : (
                      <ul className="list compact">
                        {data.items.map((c) => (
                          <li key={c.cmd_id} className="list-item">
                            <span>
                              {commandLabels[c.command] ?? c.command} <span className="muted">{formatArgs(c.args)}</span>
                            </span>
                            <span className="muted">
                              {c.result ? resultLabels[c.result] : "nog geen antwoord"}
                              {c.delivered_via === "relay" && " · via telefoon"} · {formatDateTime(c.issued_at)}
                            </span>
                          </li>
                        ))}
                      </ul>
                    )
                  }
                </LoadGate>
              </Section>

              <RecentEvents deviceId={d.id} />

              {canEdit && (
                <Section title="Beheer">
                  {name === null ? (
                    <div className="actions">
                      <button type="button" className="secondary" onClick={() => setName(d.name)}>
                        Naam wijzigen
                      </button>
                      {!d.revoked_at && (
                        <ConfirmButton
                          label="Ontkoppelen"
                          confirmLabel="Ja, ontkoppelen"
                          question="Deze slingbag ontkoppelen? Hij krijgt meteen geen toegang meer."
                          onConfirm={revoke}
                        />
                      )}
                    </div>
                  ) : (
                    <form onSubmit={rename} className="inline-form">
                      <Field label="Naam" error={meta.fields.name}>
                        {(p) => <input {...p} value={name} onChange={(e) => setName(e.target.value)} maxLength={60} />}
                      </Field>
                      <div className="actions">
                        <button type="submit">Opslaan</button>
                        <button type="button" className="secondary" onClick={() => setName(null)}>
                          Annuleren
                        </button>
                      </div>
                    </form>
                  )}
                  <ActionFeedback action={meta} />
                </Section>
              )}
            </>
          );
        }}
      </LoadGate>
    </section>
  );
}

function formatArgs(args: Record<string, unknown>): string {
  return Object.entries(args)
    .map(([k, v]) => `${k}: ${String(v)}`)
    .join(", ");
}

export function StatusView({ record }: { record: Schemas["DeviceStatusRecord"] }) {
  const s = record.status;
  if (!s) return <p className="muted">Nog geen status ontvangen.</p>;
  return (
    <>
      <dl className="facts">
        <div className="fact">
          <dt>Toestand</dt>
          <dd>{toestandLabels[s.toestand] ?? s.toestand}</dd>
        </div>
        <div className="fact">
          <dt>Activiteit</dt>
          <dd>
            {s.activiteit ?? "—"}
            {s.stap != null && s.stappen != null && ` (stap ${s.stap + 1} van ${s.stappen})`}
          </dd>
        </div>
        <div className="fact">
          <dt>Profiel</dt>
          <dd>{s.profiel ?? "—"}</dd>
        </div>
        <div className="fact">
          <dt>Volume</dt>
          <dd>{s.volume ?? "—"}%</dd>
        </div>
        <div className="fact">
          <dt>Speaker</dt>
          <dd>{s.speaker_verbonden == null ? "—" : s.speaker_verbonden ? "Verbonden" : "Niet verbonden"}</dd>
        </div>
        <div className="fact">
          <dt>Instellingen</dt>
          <dd>versie {s.settings_version}</dd>
        </div>
      </dl>
      {s.waarschuwingen && s.waarschuwingen.length > 0 && (
        <ul className="warnings">
          {s.waarschuwingen.map((w) => (
            <li key={w}>
              <Badge tone="let-op">Let op</Badge> {w}
            </li>
          ))}
        </ul>
      )}
      <p className="muted small">
        Bijgewerkt {formatRelative(record.last_seen_at ?? s.ts)}
        {record.last_seen_via === "relay" && " via een telefoon"}.
      </p>
    </>
  );
}

function SettingsPackages({ device, onPublished }: { device: Schemas["Device"]; onPublished: () => void }) {
  const { api } = useAuth();
  const packages = useLoad(() => api.GET("/v1/devices/{deviceId}/settings", { params: { path: { deviceId: device.id }, query: { limit: 5 } } }), [api, device.id]);
  const action = useAction();

  async function publish() {
    const summary = await action.run(
      () => unwrap(api.POST("/v1/devices/{deviceId}/settings", { params: { path: { deviceId: device.id } } })),
      device.online
        ? "Instellingen ondertekend; de slingbag haalt ze nu op."
        : "Instellingen ondertekend en klaargezet. De slingbag haalt ze op zodra hij wifi heeft, of geef ze door via Bluetooth.",
    );
    if (summary) {
      await packages.reload();
      onPublished();
    }
  }

  return (
    <Section
      title="Instellingen versturen"
      actions={
        <button type="button" onClick={() => void publish()} disabled={action.busy}>
          Instellingen versturen
        </button>
      }
    >
      <p className="muted">
        Maakt een nieuw, ondertekend pakket uit de huidige activiteiten, planning en profielen van de cliënt. Een lopende
        activiteit wordt niet onderbroken.
      </p>
      <ActionFeedback action={action} />
      <LoadGate state={packages}>
        {(data) =>
          data.items.length === 0 ? (
            <p className="muted">Nog geen pakketten verstuurd.</p>
          ) : (
            <ul className="list compact">
              {data.items.map((p) => (
                <li key={p.version} className="list-item">
                  <span>
                    Versie {p.version} · {formatDateTime(p.issued_at)}
                  </span>
                  {p.rejected_reason ? (
                    <Badge tone="fout">Geweigerd: {p.rejected_reason}</Badge>
                  ) : p.acknowledged_at ? (
                    <Badge tone="goed">Toegepast</Badge>
                  ) : (
                    <Badge tone="let-op">Wacht op de slingbag</Badge>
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

function RecentEvents({ deviceId }: { deviceId: string }) {
  const { api } = useAuth();
  const events = useLoad(() => api.GET("/v1/devices/{deviceId}/events", { params: { path: { deviceId }, query: { limit: 15 } } }), [api, deviceId]);
  return (
    <Section title="Logboek (laatste gebeurtenissen)">
      <LoadGate state={events}>
        {(data) =>
          data.items.length === 0 ? (
            <p className="muted">Nog geen gebeurtenissen ontvangen.</p>
          ) : (
            <div className="table-wrap">
              <table>
                <thead>
                  <tr>
                    <th scope="col">Tijd</th>
                    <th scope="col">Gebeurtenis</th>
                    <th scope="col">Activiteit</th>
                    <th scope="col">Via</th>
                  </tr>
                </thead>
                <tbody>
                  {data.items.map((e) => (
                    <tr key={e.seq}>
                      <td>{formatDateTime(e.ts)}</td>
                      <td>
                        {e.type}
                        {e.detail && <span className="muted"> · {e.detail}</span>}
                      </td>
                      <td>
                        {e.activity || "—"}
                        {e.step != null && ` (stap ${e.step + 1})`}
                      </td>
                      <td>{e.via === "relay" ? "telefoon" : "wifi"}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )
        }
      </LoadGate>
    </Section>
  );
}
