// Brugmodus: de telefoon geeft berichten door tussen cloud en slingbag (docs/protocol.md 8.5 en 8.6).
// De telefoon verandert niets: pakketten, batches en meldingen van de slingbag (status, bevestigingen)
// gaan als ongewijzigde tekst door, want ze zijn ondertekend door de cloud of door het apparaat.
// Alleen een begeleider of beheerder mag doorgeven; de app maakt de brug voor andere rollen niet aan.
import { errorMessage, type ApiClient, type Schemas } from "../api/client";
import type { SlingbagConnection } from "./connection";
import type { LogRequest, Notification, SettingsVersion } from "./protocol";

export type BridgeLogKind = "info" | "ok" | "fout";

export interface BridgeLogEntry {
  at: number;
  kind: BridgeLogKind;
  text: string;
}

export interface BridgeOptions {
  now?: () => number;
  /** Status hooguit eens per zoveel ms doorgeven (8.5: één per 10 seconden). */
  statusIntervalMs?: number;
  /** Hoe lang op een settings_result of ack wachten. */
  replyTimeoutMs?: number;
  /** Aantal gebeurtenissen per leesverzoek aan het logboek. */
  logBatchSize?: number;
}

export type SettingsSyncResult =
  | { status: "geen_pakket" }
  | { status: "actueel"; deviceVersion: number; cloudVersion: number }
  | { status: "toegepast" | "geweigerd"; version: number; errors: string[] };

export interface EventsSyncResult {
  batches: number;
  accepted: number;
  duplicates: number;
  ackSeq: number;
}

export interface CommandSendResult {
  cmdId: string;
  delivery: Schemas["CommandIssued"]["delivery"];
  viaBluetooth: boolean;
}

const RELAY_TOKEN_REUSE_MS = 4 * 60_000; // token is 5 minuten geldig; ruim op tijd vernieuwen

class BridgeError extends Error {}

export class Bridge {
  private readonly now: () => number;
  private readonly statusIntervalMs: number;
  private readonly replyTimeoutMs: number;
  private readonly logBatchSize: number;
  private offNotify: (() => void) | null = null;
  private lastStatusSent = Number.NEGATIVE_INFINITY;
  /** Laatste statusmelding als ruwe tekst (ondertekend door de slingbag). */
  private pendingStatus: string | null = null;
  private statusTimer: ReturnType<typeof setTimeout> | null = null;
  private relayToken: { token: Schemas["RelayToken"]; fetchedAt: number } | null = null;
  private readonly logListeners = new Set<(entries: BridgeLogEntry[]) => void>();
  /** Eén bluetoothactie tegelijk: frames van twee leesacties op het logboek mogen niet door elkaar lopen. */
  private queue: Promise<unknown> = Promise.resolve();
  /** Laatste ack_seq van de cloud; de volgende leesronde begint daar (8.5). */
  private lastAck = 0;
  /** Laatste ondertekende bevestiging van de cloud; gaat ongewijzigd mee naar de slingbag (8.5). */
  private lastAckToken: Schemas["EventAck"] | null = null;
  readonly log: BridgeLogEntry[] = [];
  /** Status doorgeven aan de cloud (kan de gebruiker uitzetten). */
  forwardStatus = true;

  constructor(
    private readonly api: ApiClient,
    private readonly conn: SlingbagConnection,
    readonly deviceId: string,
    options: BridgeOptions = {},
  ) {
    this.now = options.now ?? Date.now;
    this.statusIntervalMs = options.statusIntervalMs ?? 10_000;
    this.replyTimeoutMs = options.replyTimeoutMs ?? 20_000;
    this.logBatchSize = options.logBatchSize ?? 200;
  }

  /** Begint met doorgeven van notifies (status, ack, settings_result) naar de cloud. */
  start() {
    if (this.offNotify) return;
    this.offNotify = this.conn.onNotification((message, raw, signed) => {
      void this.forward(message, raw, signed);
    });
    this.note("info", "Brug actief: meldingen van de slingbag gaan naar de cloud.");
  }

  stop() {
    this.offNotify?.();
    this.offNotify = null;
    if (this.statusTimer) clearTimeout(this.statusTimer);
    this.statusTimer = null;
  }

  onLog(listener: (entries: BridgeLogEntry[]) => void): () => void {
    this.logListeners.add(listener);
    return () => this.logListeners.delete(listener);
  }

  private note(kind: BridgeLogKind, text: string) {
    this.log.unshift({ at: this.now(), kind, text });
    if (this.log.length > 100) this.log.length = 100;
    for (const listener of this.logListeners) listener([...this.log]);
  }

  private params() {
    return { params: { path: { deviceId: this.deviceId } } };
  }

  /**
   * Geeft een melding van de slingbag door aan de cloud. De body is precies de tekst die de slingbag
   * stuurde: een ondertekend apparaatrapport; de cloud controleert de handtekening. Niets inkorten of
   * herschrijven. Een melding zonder handtekening (bijvoorbeeld op een verzonnen opdracht) gaat niet door.
   */
  private async forward(message: Notification, raw: string, signed: boolean) {
    try {
      if ((message.t === "status" || message.t === "ack" || message.t === "settings_result") && !signed) {
        if (message.t !== "status") this.note("fout", "De slingbag stuurde een melding zonder handtekening; die is niet doorgegeven.");
        return;
      }
      if (message.t === "status") {
        if (!this.forwardStatus) return;
        this.queueStatus(raw);
      } else if (message.t === "ack") {
        const { error } = await this.api.POST("/v1/relay/devices/{deviceId}/command-acks", {
          ...this.params(),
          body: JSON.parse(raw) as Schemas["DeviceReport"],
          bodySerializer: () => raw, // ongewijzigd doorgeven
        });
        if (error) throw new BridgeError(errorMessage(error));
        this.note(message.result === "ok" ? "ok" : "fout", `Opdracht bevestigd door de slingbag: ${message.result}.`);
      } else if (message.t === "settings_result") {
        const { error } = await this.api.POST("/v1/relay/devices/{deviceId}/settings-ack", {
          ...this.params(),
          body: JSON.parse(raw) as Schemas["DeviceReport"],
          bodySerializer: () => raw, // ongewijzigd doorgeven
        });
        if (error) throw new BridgeError(errorMessage(error));
        this.note(
          message.result === "toegepast" ? "ok" : "fout",
          `Instellingen versie ${message.version} ${message.result} (doorgegeven aan de cloud).`,
        );
      } else if (message.t === "fout") {
        this.note("fout", `Slingbag meldt een fout (${message.code})${message.message ? `: ${message.message}` : ""}.`);
      }
    } catch (err) {
      this.note("fout", `Doorgeven mislukt: ${err instanceof Error ? err.message : String(err)}`);
    }
  }

  private queueStatus(raw: string) {
    this.pendingStatus = raw;
    const wait = this.lastStatusSent + this.statusIntervalMs - this.now();
    if (wait <= 0) {
      void this.flushStatus();
    } else if (!this.statusTimer) {
      this.statusTimer = setTimeout(() => {
        this.statusTimer = null;
        void this.flushStatus();
      }, wait);
    }
  }

  private async flushStatus() {
    const raw = this.pendingStatus;
    if (!raw) return;
    this.pendingStatus = null;
    this.lastStatusSent = this.now();
    const { error } = await this.api.POST("/v1/relay/devices/{deviceId}/status", {
      ...this.params(),
      body: JSON.parse(raw) as Schemas["DeviceReport"],
      bodySerializer: () => raw, // ongewijzigd doorgeven
    });
    if (error) this.note("fout", `Status doorgeven mislukt: ${errorMessage(error)}`);
  }

  /** Voert `fn` uit zodra eerdere bluetoothacties klaar zijn (ook als die mislukten). */
  private exclusive<T>(fn: () => Promise<T>): Promise<T> {
    const run = this.queue.then(fn, fn);
    this.queue = run.catch(() => undefined);
    return run;
  }

  /** Eerst instellingen naar de slingbag, dan het logboek naar de cloud (bij verbinden en op verzoek). */
  async syncAll(): Promise<{ settings: SettingsSyncResult; events: EventsSyncResult }> {
    const settings = await this.syncSettings();
    const events = await this.syncEvents();
    return { settings, events };
  }

  /** Instellingen: versie op de slingbag vergelijken en zo nodig het pakket uit de cloud doorgeven. */
  syncSettings(): Promise<SettingsSyncResult> {
    return this.exclusive(() => this.doSyncSettings());
  }

  private async doSyncSettings(): Promise<SettingsSyncResult> {
    const current = (await this.conn.readJson("instellingenversie")) as SettingsVersion | null;
    if (!current) throw new BridgeError("De slingbag gaf zijn instellingenversie niet door.");
    if (current.device_id && current.device_id !== this.deviceId) {
      throw new BridgeError("Deze slingbag hoort bij een ander apparaat in de cloud.");
    }

    const { data: text, error, response } = await this.api.GET("/v1/devices/{deviceId}/settings/latest", {
      ...this.params(),
      parseAs: "text",
    });
    if (response.status === 404) {
      this.note("info", "Er staat nog geen instellingenpakket klaar in de cloud.");
      return { status: "geen_pakket" };
    }
    if (error || typeof text !== "string") throw new BridgeError(errorMessage(error));
    const pkg = JSON.parse(text) as Schemas["SettingsPackage"];
    if (pkg.device_id !== this.deviceId) throw new BridgeError("Het pakket uit de cloud is voor een ander apparaat.");
    if (pkg.version <= current.version) {
      this.note("info", `Instellingen zijn al actueel (versie ${current.version}).`);
      return { status: "actueel", deviceVersion: current.version, cloudVersion: pkg.version };
    }

    const reply = this.conn.waitFor(
      (m): m is Extract<Notification, { t: "settings_result" }> => m.t === "settings_result" && m.version === pkg.version,
      this.replyTimeoutMs,
    );
    reply.catch(() => undefined);
    this.note("info", `Instellingen versie ${pkg.version} versturen naar de slingbag…`);
    // Precies de tekst uit de cloud: de handtekening blijft geldig.
    await this.conn.send("instellingen", text);
    const result = await reply;
    return { status: result.result, version: result.version, errors: result.errors ?? [] };
  }

  private async getRelayToken(): Promise<Schemas["RelayToken"]> {
    if (this.relayToken && this.now() - this.relayToken.fetchedAt < RELAY_TOKEN_REUSE_MS) return this.relayToken.token;
    const { data, error } = await this.api.POST("/v1/devices/{deviceId}/relay-token", this.params());
    if (error || !data) throw new BridgeError(errorMessage(error));
    this.relayToken = { token: data, fetchedAt: this.now() };
    return data;
  }

  /**
   * Logboek: met een relaytoken en een cursor gebeurtenissen van de slingbag lezen en ongewijzigd
   * aan de cloud geven, tot de slingbag niets nieuws meer heeft (8.5).
   */
  syncEvents(options: { afterSeq?: number; maxRounds?: number } = {}): Promise<EventsSyncResult> {
    return this.exclusive(() => this.doSyncEvents(options));
  }

  private async doSyncEvents(options: { afterSeq?: number; maxRounds?: number }): Promise<EventsSyncResult> {
    let afterSeq = options.afterSeq ?? this.lastAck;
    const maxRounds = options.maxRounds ?? 50;
    const total: EventsSyncResult = { batches: 0, accepted: 0, duplicates: 0, ackSeq: afterSeq };

    for (let round = 0; round < maxRounds; round++) {
      const relay_token = await this.getRelayToken();
      const request: LogRequest = { after_seq: afterSeq, max: this.logBatchSize, relay_token };
      // De slingbag wist pas na een door de cloud ondertekende bevestiging; de cursor alleen is niet genoeg.
      if (this.lastAckToken) request.ack = this.lastAckToken;
      await this.conn.send("logboek", request);
      const text = await this.conn.readText("logboek");
      if (text === null) break;
      const batch = JSON.parse(text) as Schemas["SignedEventBatch"];
      if (batch.device_id !== this.deviceId) throw new BridgeError("De batch komt van een ander apparaat.");
      if (!batch.events.length) break;
      if (!batch.signature) throw new BridgeError("De slingbag stuurde een batch zonder handtekening.");

      const { data, error } = await this.api.POST("/v1/relay/devices/{deviceId}/events", {
        ...this.params(),
        body: batch,
        bodySerializer: () => text, // ongewijzigd doorgeven
      });
      if (error || !data) throw new BridgeError(errorMessage(error));
      total.batches++;
      total.accepted += data.accepted;
      total.duplicates += data.duplicates;
      total.ackSeq = data.ack_seq;
      if (data.ack) this.lastAckToken = data.ack;
      this.note("ok", `${batch.events.length} gebeurtenissen doorgegeven (${data.accepted} nieuw, ${data.duplicates} dubbel).`);
      if (data.ack_seq <= afterSeq) {
        // Geen voortgang: de cloud mist eerdere gebeurtenissen die de slingbag niet meer heeft.
        this.note("fout", `De cloud mist gebeurtenissen na nummer ${data.ack_seq}; doorgeven gestopt.`);
        break;
      }
      afterSeq = data.ack_seq;
    }
    this.lastAck = Math.max(this.lastAck, total.ackSeq);
    if (total.batches === 0) this.note("info", "Geen nieuwe gebeurtenissen op de slingbag.");
    return total;
  }

  /**
   * Live-opdracht: de cloud ondertekent; via bluetooth geven we het token ook door als de slingbag
   * geen wifi heeft (of altijd als `alwaysBluetooth`, voor bediening dichtbij). De Pi voert een
   * token één keer uit, ook als het via beide wegen aankomt.
   */
  async sendCommand(request: Schemas["CommandRequest"], alwaysBluetooth = false): Promise<CommandSendResult> {
    const { data, error } = await this.api.POST("/v1/devices/{deviceId}/commands", { ...this.params(), body: request });
    if (error || !data) throw new BridgeError(errorMessage(error));
    const viaBluetooth = alwaysBluetooth || data.delivery === "relay_nodig";
    if (viaBluetooth) {
      await this.exclusive(() => this.conn.send("opdracht", data.token));
      this.note("info", `Opdracht ${data.token.command} via bluetooth naar de slingbag gestuurd.`);
    }
    return { cmdId: data.token.cmd_id, delivery: data.delivery, viaBluetooth };
  }
}
