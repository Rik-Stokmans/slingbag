// Live bediening van een slingbag: volume, begeleiderhulp markeren, profiel wisselen, activiteit
// starten en stoppen. Opdrachten gaan via de cloud (ondertekend); zonder wifi kan de telefoon ze via
// bluetooth doorgeven.
import { useState } from "react";
import type { Schemas } from "../../api/client";
import { useLive } from "../../api/LiveContext";
import { useAction, useLoad } from "../../api/useApi";
import { useAuth } from "../../auth/AuthContext";
import { ActionFeedback, Field } from "../../components/ui";
import { commandLabels, helpKindLabels, resultLabels } from "../../lib/format";

export interface SentCommand {
  cmdId: string;
  delivery: Schemas["CommandIssued"]["delivery"];
  viaBluetooth?: boolean;
}

interface Props {
  deviceId: string;
  clientId: string | null | undefined;
  /** Stuurt de opdracht; via de cloud of via de brug. */
  send: (request: Schemas["CommandRequest"]) => Promise<SentCommand>;
  /** Is er een bluetoothbrug naar deze slingbag? */
  bluetoothReady: boolean;
  /** Titel boven het paneel. */
  heading?: string;
}

interface LogLine {
  cmdId: string;
  label: string;
  state: "wacht" | "relay_nodig" | Schemas["CommandAck"]["result"];
  message?: string;
}

function describe(request: Schemas["CommandRequest"]): string {
  switch (request.command) {
    case "volume":
      return typeof request.args.stap === "number" ? `Volume ${request.args.stap > 0 ? "harder" : "zachter"}` : `Volume ${request.args.volume}%`;
    case "hulp_begeleider":
      return `Begeleiderhulp: ${helpKindLabels[request.args.soort]}`;
    case "profiel":
      return `Profiel: ${request.args.profiel}`;
    case "uitnodigen":
      return `Activiteit starten: ${request.args.activiteit}`;
    default:
      return commandLabels[request.command] ?? request.command;
  }
}

export function LiveControl({ deviceId, clientId, send, bluetoothReady, heading = "Live bediening" }: Props) {
  const { api } = useAuth();
  const action = useAction();
  const [log, setLog] = useState<LogLine[]>([]);
  const profiles = useLoad(
    () => (clientId ? api.GET("/v1/clients/{clientId}/profiles", { params: { path: { clientId } } }) : Promise.resolve({ data: { items: [] } })),
    [api, clientId],
  );
  const activities = useLoad(
    () => (clientId ? api.GET("/v1/clients/{clientId}/activities", { params: { path: { clientId } } }) : Promise.resolve({ data: { items: [] } })),
    [api, clientId],
  );
  const [profile, setProfile] = useState("");
  const [activity, setActivity] = useState("");

  useLive((message) => {
    if (message.t !== "command_result" || message.device_id !== deviceId) return;
    setLog((lines) =>
      lines.map((l) => (l.cmdId === message.cmd_id ? { ...l, state: message.result, ...(message.message ? { message: message.message } : {}) } : l)),
    );
  });

  async function run(request: Schemas["CommandRequest"]) {
    const sent = await action.run(() => send(request));
    if (!sent) return;
    const state: LogLine["state"] = sent.delivery === "relay_nodig" && !sent.viaBluetooth ? "relay_nodig" : "wacht";
    setLog((lines) => [{ cmdId: sent.cmdId, label: describe(request), state }, ...lines].slice(0, 8));
  }

  const busy = action.busy;
  return (
    <section className="card live-control" aria-labelledby={`live-${deviceId}`}>
      <div className="card-header">
        <h2 id={`live-${deviceId}`}>{heading}</h2>
        {bluetoothReady && <span className="badge badge-info">Bluetooth verbonden</span>}
      </div>

      <div className="control-group" role="group" aria-label="Volume">
        <span className="control-label">Volume</span>
        <button type="button" className="big" onClick={() => void run({ command: "volume", args: { stap: -10 } })} disabled={busy}>
          − <span className="sr-only">Zachter</span>
        </button>
        <button type="button" className="big" onClick={() => void run({ command: "volume", args: { stap: 10 } })} disabled={busy}>
          + <span className="sr-only">Harder</span>
        </button>
      </div>

      <div className="control-group" role="group" aria-label="Begeleiderhulp markeren">
        <span className="control-label">Ik hielp bij deze stap</span>
        {(["aanwijzing", "voorgedaan", "overgenomen"] as const).map((soort) => (
          <button key={soort} type="button" className="secondary" onClick={() => void run({ command: "hulp_begeleider", args: { soort } })} disabled={busy}>
            {helpKindLabels[soort]}
          </button>
        ))}
      </div>

      <div className="control-row">
        <Field label="Profiel">
          {(p) => (
            <select {...p} value={profile} onChange={(e) => setProfile(e.target.value)}>
              <option value="">Kies een profiel…</option>
              {profiles.data?.items.map((pr) => (
                <option key={pr.id} value={pr.key}>
                  {pr.name}
                </option>
              ))}
            </select>
          )}
        </Field>
        <button type="button" className="secondary" disabled={!profile || busy} onClick={() => void run({ command: "profiel", args: { profiel: profile } })}>
          Profiel wisselen
        </button>
      </div>

      <div className="control-row">
        <Field label="Activiteit">
          {(p) => (
            <select {...p} value={activity} onChange={(e) => setActivity(e.target.value)}>
              <option value="">Kies een activiteit…</option>
              {activities.data?.items
                .filter((a) => a.enabled)
                .map((a) => (
                  <option key={a.id} value={a.key}>
                    {a.content.naam}
                  </option>
                ))}
            </select>
          )}
        </Field>
        <button type="button" disabled={!activity || busy} onClick={() => void run({ command: "uitnodigen", args: { activiteit: activity } })}>
          Starten
        </button>
        <button type="button" className="danger" disabled={busy} onClick={() => void run({ command: "stop" })}>
          Stoppen
        </button>
      </div>

      <ActionFeedback action={action} />
      {log.length > 0 && (
        <ul className="command-log" aria-live="polite" aria-label="Verstuurde opdrachten">
          {log.map((line) => (
            <li key={line.cmdId}>
              <span>{line.label}</span>{" "}
              <span className={`result result-${line.state}`}>
                {line.state === "wacht"
                  ? "verstuurd, wacht op de slingbag…"
                  : line.state === "relay_nodig"
                    ? "slingbag is niet via wifi verbonden: verbind via Bluetooth om door te geven"
                    : (resultLabels[line.state] ?? line.state)}
              </span>
              {line.message && line.state !== "ok" && <span className="muted"> ({line.message})</span>}
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}
