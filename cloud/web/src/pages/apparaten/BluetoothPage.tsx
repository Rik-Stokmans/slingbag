// Bluetooth: eerste installatie (wifi + koppelcode), bediening dichtbij en de telefoon als brug
// tussen cloud en slingbag (docs/protocol.md, paragraaf 8).
import { useEffect, useState, type FormEvent } from "react";
import { Link, useSearchParams } from "react-router";
import { unwrap, useAction, useLoad } from "../../api/useApi";
import { useAuth } from "../../auth/AuthContext";
import { usePermissions } from "../../auth/permissions";
import { useBluetooth } from "../../bluetooth/BluetoothContext";
import type { BridgeLogEntry } from "../../bluetooth/bridge";
import type { SetupStage } from "../../bluetooth/protocol";
import { runSetup, stageLabels } from "../../bluetooth/setup";
import { ActionFeedback, Badge, ErrorMessage, Field, PageHeader, ReadOnlyNote, Section, SuccessMessage } from "../../components/ui";
import { formatDateTime } from "../../lib/format";
import { LiveControl } from "./LiveControl";

export function BluetoothPage() {
  const ble = useBluetooth();
  const { canEdit } = usePermissions();
  const support = ble.support;

  return (
    <section className="page">
      <PageHeader
        title="Bluetooth"
        intro={
          <>
            <Link to="/apparaten">Apparaten</Link> · Verbind je telefoon of computer met een slingbag in de buurt: voor de eerste
            installatie, als de wifi hapert, of om dichtbij te bedienen. Alles wat je doorgeeft is ondertekend door de cloud of
            de slingbag; de telefoon kan niets veranderen.
          </>
        }
      />
      {!canEdit && <ReadOnlyNote />}

      {support === null && <p className="muted">Controleren of deze browser Bluetooth ondersteunt…</p>}
      {support && !support.ok && (
        <div className="notice notice-info" role="note" aria-label={support.title}>
          <h2>{support.title}</h2>
          <p>{support.message}</p>
        </div>
      )}

      {ble.status !== "verbonden" && (
        <Section title="Slingbag kiezen">
          <ErrorMessage>{ble.error}</ErrorMessage>
          <div className="actions">
            {support?.ok && (
              <button type="button" onClick={() => void ble.connect()} disabled={ble.status === "verbinden"}>
                {ble.status === "verbinden" ? "Verbinden…" : "Slingbag zoeken"}
              </button>
            )}
            {ble.demoAvailable && (
              <>
                <button type="button" className="secondary" onClick={() => void ble.connectDemo("gekoppeld")} disabled={ble.status === "verbinden"}>
                  Demo: slingbag van Riet (zonder wifi)
                </button>
                <button type="button" className="secondary" onClick={() => void ble.connectDemo("nieuw")} disabled={ble.status === "verbinden"}>
                  Demo: nieuwe slingbag in koppelmodus
                </button>
              </>
            )}
          </div>
          {support?.ok && (
            <p className="muted small">
              Je browser toont een lijst met slingbags in de buurt (naam Slingbag-XXXX). De eerste keer vraagt je telefoon om te
              koppelen; kies ‘Koppelen’.
            </p>
          )}
        </Section>
      )}

      {ble.status === "verbonden" && ble.info && <Connected />}
    </section>
  );
}

function Connected() {
  const ble = useBluetooth();
  const { canEdit } = usePermissions();
  const info = ble.info!;
  // Na een gelukte installatie verdwijnt het installatieformulier (koppelmodus is uit); de melding blijft.
  const [setupDone, setSetupDone] = useState<string | null>(null);
  return (
    <>
      <Section
        title={`Verbonden met ${ble.deviceName}`}
        actions={
          <button type="button" className="secondary" onClick={ble.disconnect}>
            Verbinding verbreken
          </button>
        }
      >
        <dl className="facts">
          <div className="fact">
            <dt>Gekoppeld</dt>
            <dd>{info.gekoppeld ? "Ja" : "Nee"}</dd>
          </div>
          <div className="fact">
            <dt>Koppelmodus</dt>
            <dd>{info.koppelmodus ? "Aan" : "Uit"}</dd>
          </div>
          <div className="fact">
            <dt>Software</dt>
            <dd>{info.software}</dd>
          </div>
          <div className="fact">
            <dt>Stukgrootte</dt>
            <dd>{ble.conn?.chunkSize} bytes</dd>
          </div>
        </dl>
        {ble.conn?.usingFallbackChunk && (
          <p className="warning">Schrijven met grote stukken lukte niet; de verbinding gebruikt nu kleine stukjes van 14 bytes en is daardoor trager.</p>
        )}
        {info.device_id && (
          <p>
            <Link to={`/apparaten/${info.device_id}`}>Naar dit apparaat in de cloud</Link>
          </p>
        )}
      </Section>
      {setupDone && <SuccessMessage>{setupDone}</SuccessMessage>}
      {info.koppelmodus && canEdit && <SetupPanel onDone={setSetupDone} />}
      {info.koppelmodus && !canEdit && <p className="notice">Deze slingbag staat in koppelmodus. Een begeleider of beheerder kan hem installeren.</p>}
      {!info.koppelmodus && !info.gekoppeld && (
        <p className="notice">
          Deze slingbag is nog niet gekoppeld en staat niet in koppelmodus. Houd op de slingbag geel en blauw samen 5 seconden
          vast en verbind opnieuw.
        </p>
      )}
      {ble.bridge && <BridgePanel />}
      {info.gekoppeld && !canEdit && (
        <p className="notice">
          Instellingen, het logboek, de status en opdrachten doorgeven via Bluetooth kan alleen een begeleider of beheerder.
        </p>
      )}
    </>
  );
}

function SetupPanel({ onDone }: { onDone: (message: string) => void }) {
  const ble = useBluetooth();
  const { api } = useAuth();
  const [search] = useSearchParams();
  const [ssid, setSsid] = useState("");
  const [password, setPassword] = useState("");
  const [code, setCode] = useState(search.get("code") ?? "");
  const [stages, setStages] = useState<{ stage: SetupStage; message?: string }[]>([]);
  const [outcome, setOutcome] = useState<{ ok: boolean; message: string } | null>(null);
  const [busy, setBusy] = useState(false);
  const clients = useLoad(() => api.GET("/v1/clients"), [api]);
  const [clientId, setClientId] = useState("");
  const codeAction = useAction();

  async function makeCode() {
    const created = await codeAction.run(() => unwrap(api.POST("/v1/clients/{clientId}/pairing-codes", { params: { path: { clientId } } })));
    if (created) setCode(created.code);
  }

  async function submit(event: FormEvent) {
    event.preventDefault();
    if (!ble.conn) return;
    setBusy(true);
    setStages([]);
    setOutcome(null);
    const result = await runSetup(
      ble.conn,
      api,
      { wifi: ssid ? { ssid, password } : null, claimCode: code.trim() || null },
      (stage, message) => setStages((s) => [...s, message ? { stage, message } : { stage }]),
    );
    setBusy(false);
    // Het wachtwoord niet langer bewaren dan nodig.
    setPassword("");
    if (result.ok) {
      const message = result.stage === "gekoppeld" ? "Klaar! De slingbag is gekoppeld en haalt nu zijn instellingen op." : "De wifi is ingesteld.";
      setOutcome({ ok: true, message });
      onDone(message);
      await ble.refreshInfo();
    } else {
      setOutcome({ ok: false, message: result.message });
    }
  }

  return (
    <Section title="Eerste installatie">
      <p className="muted">
        Vul de thuiswifi van de cliënt en een koppelcode in. Heeft de slingbag nog geen internet, dan geeft deze telefoon het
        koppelverzoek door aan de cloud. Het wachtwoord gaat alleen versleuteld naar de slingbag en wordt nergens bewaard.
      </p>
      <form onSubmit={submit} className="inline-form" autoComplete="off">
        <div className="grid-2">
          <Field label="Wifinetwerk (naam)">{(p) => <input {...p} value={ssid} onChange={(e) => setSsid(e.target.value)} maxLength={32} />}</Field>
          <Field label="Wifiwachtwoord">
            {(p) => <input {...p} type="password" autoComplete="new-password" value={password} onChange={(e) => setPassword(e.target.value)} maxLength={63} />}
          </Field>
          <Field label="Koppelcode" hint="Bijvoorbeeld K7QM-4R9X. Leeg laten om alleen de wifi te wijzigen.">
            {(p) => <input {...p} value={code} onChange={(e) => setCode(e.target.value.toUpperCase())} maxLength={12} autoCapitalize="characters" />}
          </Field>
        </div>
        <details>
          <summary>Nog geen koppelcode? Maak er hier een</summary>
          <div className="inline-form">
            <Field label="Cliënt">
              {(p) => (
                <select {...p} value={clientId} onChange={(e) => setClientId(e.target.value)}>
                  <option value="">Kies een cliënt…</option>
                  {clients.data?.items.map((c) => (
                    <option key={c.id} value={c.id}>
                      {c.display_name} ({c.code})
                    </option>
                  ))}
                </select>
              )}
            </Field>
            <button type="button" className="secondary" disabled={!clientId || codeAction.busy} onClick={() => void makeCode()}>
              Koppelcode maken
            </button>
            <ActionFeedback action={codeAction} />
          </div>
        </details>
        <div className="actions">
          <button type="submit" disabled={busy || (!ssid && !code)}>
            {busy ? "Bezig…" : "Installeren"}
          </button>
        </div>
      </form>
      {stages.length > 0 && (
        <ol className="progress" aria-live="polite" aria-label="Voortgang">
          {stages.map((s, i) => (
            <li key={i} className={s.stage.endsWith("fout") ? "fout" : undefined}>
              {stageLabels[s.stage]}
              {s.message && <span className="muted"> {s.message}</span>}
            </li>
          ))}
        </ol>
      )}
      {outcome && (outcome.ok ? <SuccessMessage>{outcome.message}</SuccessMessage> : <ErrorMessage>{outcome.message}</ErrorMessage>)}
    </Section>
  );
}

/** Interval voor het automatisch doorgeven van het logboek, als dat aan staat. */
export const PERIODIC_LOG_SYNC_MS = 60_000;

/** Alleen voor begeleiders en beheerders: de brug bestaat niet voor andere rollen. */
function BridgePanel() {
  const ble = useBluetooth();
  const bridge = ble.bridge!;
  const [log, setLog] = useState<BridgeLogEntry[]>(() => [...bridge.log]);
  const [forward, setForward] = useState(bridge.forwardStatus);
  const settings = useAction();
  const events = useAction();
  const [settingsResult, setSettingsResult] = useState<string | null>(null);
  const { api } = useAuth();
  const device = useLoad(() => api.GET("/v1/devices/{deviceId}", { params: { path: { deviceId: bridge.deviceId } } }), [api, bridge.deviceId]);

  // Logboek elke minuut doorgeven staat standaard uit: Bluetooth deelt op de Pi de antenne met wifi en
  // de speaker, dus alleen verkeer als de begeleider erom vraagt.
  const [periodic, setPeriodic] = useState(false);

  useEffect(() => bridge.onLog(setLog), [bridge]);

  // Bij verbinden één keer: eerst instellingen naar de slingbag, dan het logboek naar de cloud.
  // De brug voert bluetoothacties na elkaar uit, dus dit botst niet met de knoppen.
  useEffect(() => {
    let stopped = false;
    void (async () => {
      await syncSettings(true);
      if (!stopped) await events.run(() => bridge.syncEvents());
    })();
    return () => {
      stopped = true;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [bridge]);

  // Daarna alleen elke minuut het logboek als de begeleider dat aanzet.
  useEffect(() => {
    if (!periodic) return;
    const timer = setInterval(() => void events.run(() => bridge.syncEvents()), PERIODIC_LOG_SYNC_MS);
    return () => clearInterval(timer);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [periodic, bridge]);

  /** `automatisch`: geen foutmelding als er nog geen pakket is; dat is dan gewoon de toestand. */
  async function syncSettings(automatisch = false) {
    setSettingsResult(null);
    const result = await settings.run(async () => {
      const r = await bridge.syncSettings();
      if (r.status === "geen_pakket") {
        if (automatisch) return r;
        throw new Error("Er staat nog geen instellingenpakket klaar. Verstuur eerst instellingen bij het apparaat.");
      }
      if (r.status === "geweigerd") throw new Error(`De slingbag weigerde versie ${r.version}: ${r.errors.join(" ")}`);
      return r;
    });
    if (result?.status === "toegepast") setSettingsResult(`Instellingen versie ${result.version} toegepast op de slingbag.`);
    if (result?.status === "actueel") setSettingsResult(`De slingbag heeft de nieuwste instellingen al (versie ${result.deviceVersion}).`);
  }

  return (
    <>
      <Section title="Brug tussen cloud en slingbag">
        <p className="muted">
          Heeft de slingbag geen wifi, dan geeft deze telefoon de berichten door. Je telefoon moet daarvoor zelf internet hebben.
          Bij verbinden gaan de instellingen één keer naar de slingbag en het logboek naar de cloud. Meldingen van de slingbag
          gaan ongewijzigd door, met de handtekening van de slingbag.
        </p>
        <div className="bridge-actions">
          <div>
            <button type="button" onClick={() => void syncSettings()} disabled={settings.busy}>
              {settings.busy ? "Instellingen doorgeven…" : "Instellingen doorgeven"}
            </button>
            <ActionFeedback action={settings} />
            {settingsResult && <SuccessMessage>{settingsResult}</SuccessMessage>}
          </div>
          <div>
            <button
              type="button"
              className="secondary"
              disabled={events.busy}
              onClick={() =>
                void events.run(() => bridge.syncEvents(), "Logboek doorgegeven aan de cloud.")
              }
            >
              {events.busy ? "Logboek doorgeven…" : "Logboek doorgeven"}
            </button>
            <ActionFeedback action={events} />
          </div>
          <label className="checkbox">
            <input type="checkbox" checked={periodic} onChange={(e) => setPeriodic(e.target.checked)} />
            Logboek elke minuut doorgeven zolang de verbinding open is
          </label>
          <label className="checkbox">
            <input
              type="checkbox"
              checked={forward}
              onChange={(e) => {
                bridge.forwardStatus = e.target.checked;
                setForward(e.target.checked);
              }}
            />
            Status van de slingbag doorgeven aan de cloud (hooguit eens per 10 seconden)
          </label>
        </div>
        <h3>Wat de brug deed</h3>
        {log.length === 0 ? (
          <p className="muted">Nog niets doorgegeven.</p>
        ) : (
          <ul className="bridge-log" aria-live="polite">
            {log.slice(0, 15).map((entry, i) => (
              <li key={`${entry.at}-${i}`}>
                <Badge tone={entry.kind === "ok" ? "goed" : entry.kind === "fout" ? "fout" : "neutraal"}>
                  {entry.kind === "ok" ? "Gelukt" : entry.kind === "fout" ? "Fout" : "Info"}
                </Badge>{" "}
                {entry.text} <span className="muted small">{formatDateTime(new Date(entry.at).toISOString())}</span>
              </li>
            ))}
          </ul>
        )}
      </Section>
      <LiveControl
        heading="Bediening dichtbij"
        deviceId={bridge.deviceId}
        clientId={device.data?.client_id}
        bluetoothReady
        send={(request) => bridge.sendCommand(request, true)}
      />
    </>
  );
}
