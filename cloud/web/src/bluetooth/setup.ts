// Eerste installatie via bluetooth (docs/protocol.md 8.5, "Setup"): wifi instellen en de koppelcode
// doorgeven. Heeft de slingbag zelf nog geen internet, dan geeft de telefoon het koppelverzoek door.
// Het wifiwachtwoord komt nooit in een log of melding van de app.
import { errorMessage, type ApiClient } from "../api/client";
import type { SlingbagConnection } from "./connection";
import type { Notification, SetupMessage, SetupStage } from "./protocol";

export const stageLabels: Record<SetupStage, string> = {
  wifi_verbinden: "Verbinden met de wifi…",
  wifi_ok: "Verbonden met de wifi.",
  wifi_fout: "Verbinden met de wifi is niet gelukt.",
  koppelen: "Koppelen met de cloud…",
  gekoppeld: "Gekoppeld met de cloud.",
  koppelen_fout: "Koppelen is niet gelukt.",
  claim_relay: "De slingbag heeft nog geen internet; de telefoon geeft het koppelverzoek door…",
};

export interface SetupInput {
  wifi: { ssid: string; password: string } | null;
  claimCode: string | null;
}

export type SetupOutcome = { ok: true; stage: SetupStage } | { ok: false; stage: SetupStage | null; message: string };

type SetupNotification = Extract<Notification, { t: "setup" }>;

export async function runSetup(
  conn: SlingbagConnection,
  api: ApiClient,
  input: SetupInput,
  onStage: (stage: SetupStage, message?: string) => void,
  timeoutMs = 120_000,
): Promise<SetupOutcome> {
  if (!conn.info?.koppelmodus) {
    return {
      ok: false,
      stage: null,
      message:
        "De slingbag staat niet in koppelmodus. Houd geel en blauw samen 5 seconden vast en verbind daarna opnieuw.",
    };
  }
  if (!input.wifi && !input.claimCode) return { ok: false, stage: null, message: "Vul de wifi of een koppelcode in." };

  const wantsClaim = Boolean(input.claimCode);
  const finalStages: SetupStage[] = wantsClaim ? ["gekoppeld", "koppelen_fout", "wifi_fout"] : ["wifi_ok", "wifi_fout"];

  return new Promise<SetupOutcome>((resolve) => {
    let done = false;
    const finish = (outcome: SetupOutcome) => {
      if (done) return;
      done = true;
      clearTimeout(timer);
      off();
      resolve(outcome);
    };
    const timer = setTimeout(
      () => finish({ ok: false, stage: null, message: "De slingbag meldde niet op tijd dat het klaar was." }),
      timeoutMs,
    );

    const off = conn.onNotification((message) => {
      if (message.t !== "setup") return;
      const note = message as SetupNotification;
      onStage(note.stage, note.message);
      if (note.stage === "claim_relay" && note.claim) {
        void relayClaim(conn, api, note).catch((err: unknown) =>
          finish({ ok: false, stage: "claim_relay", message: err instanceof Error ? err.message : String(err) }),
        );
        return;
      }
      if (finalStages.includes(note.stage)) {
        const ok = note.stage === "gekoppeld" || note.stage === "wifi_ok";
        finish(ok ? { ok, stage: note.stage } : { ok, stage: note.stage, message: note.message ?? stageLabels[note.stage] });
      }
    });

    const message: SetupMessage = { t: "setup", wifi: input.wifi, claim_code: input.claimCode };
    conn.send("setup", message).catch((err: unknown) =>
      finish({ ok: false, stage: null, message: `Versturen naar de slingbag mislukt: ${err instanceof Error ? err.message : String(err)}` }),
    );
  });
}

async function relayClaim(conn: SlingbagConnection, api: ApiClient, note: SetupNotification) {
  const { data, error } = await api.POST("/v1/pairing/claim", { body: note.claim! });
  if (error || !data) throw new Error(`Koppelen via de telefoon mislukt: ${errorMessage(error)}`);
  await conn.send("setup", { t: "claim_result", result: data });
}
