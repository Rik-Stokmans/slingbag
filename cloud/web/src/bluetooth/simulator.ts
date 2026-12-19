// Nagebootste slingbag (GATT-server) voor de tests en de demomodus. Gebruikt dezelfde frames als de
// echte Pi (8.3), zodat knippen en plakken aan beide kanten wordt getest. De simulator controleert
// apparaat-id, versies, vervaltijden en herhaalde opdrachten, maar geen Ed25519-handtekeningen: dat
// doet de Pi zelf met zijn vertrouwde cloudsleutels. Meldingen voor de cloud (status, ack,
// settings_result) krijgen net als bij de Pi een handtekening van het apparaat; hier een nepwaarde,
// in een tekstvorm met witruimte, zodat de tests zien dat de telefoon ze byte voor byte doorgeeft.
import type { Schemas } from "../api/client";
import { Reassembler, decodeText, encodeFrame, encodeJson, encodeMessage, nextMsgId } from "./framing";
import type { BleLink } from "./link";
import { maxBytesFor, normalizePairingCode, type CharacteristicName, type DeviceInfo, type SetupStage } from "./protocol";

type Event = Schemas["Event"];

export interface SimulatorOptions {
  name?: string;
  deviceId?: string | null;
  koppelmodus?: boolean;
  maxChunk?: number;
  /** Frames groter dan dit (kop + data) worden geweigerd, om een kleine MTU na te bootsen. */
  writeLimit?: number;
  settingsVersion?: number;
  events?: Event[];
  /** Heeft de slingbag zelf internet? Zo niet, dan vraagt hij de telefoon het koppelverzoek door te geven. */
  internet?: boolean;
  /** Wachttijd voor notifies (ms); 0 in tests. */
  delayMs?: number;
  /** Koppelen als de slingbag zelf internet heeft (de demomodus geeft hier de nep-API mee). */
  claimDirect?: (claim: Schemas["PairingClaim"]) => Promise<Schemas["PairingClaimResult"]>;
  now?: () => number;
  profiles?: string[];
  activities?: string[];
}

export class SimulatedSlingbag implements BleLink {
  readonly name: string;
  deviceId: string | null;
  koppelmodus: boolean;
  maxChunk: number;
  settingsVersion: number;
  appliedPayload: unknown = null;
  outbox: Event[];
  volume = 60;
  profile = "standaard";
  toestand: Schemas["DeviceStatus"]["toestand"] = "rust";
  wifiSsid: string | null = null;
  connected = true;
  readonly executedCommands: Schemas["CommandToken"][] = [];
  readonly received: { name: CharacteristicName; text: string }[] = [];
  readonly writtenFrames: { name: CharacteristicName; bytes: Uint8Array }[] = [];
  /** Teksten van alle ondertekende meldingen, precies zoals verstuurd (voor de tests). */
  readonly sentReports: string[] = [];
  private readonly options: SimulatorOptions;
  private readonly assemblers = new Map<CharacteristicName, Reassembler>();
  private readonly readQueues = new Map<CharacteristicName, Uint8Array[]>();
  private readonly subscribers = new Set<(value: Uint8Array) => void>();
  private readonly disconnectListeners = new Set<() => void>();
  private readonly seenCommands = new Map<string, string>();
  private notifyMsgId = 1000;
  private logBatch: string | null = null;
  private readonly now: () => number;

  constructor(options: SimulatorOptions = {}) {
    this.options = options;
    this.name = options.name ?? "Slingbag-3F2A";
    this.deviceId = options.deviceId === undefined ? null : options.deviceId;
    this.koppelmodus = options.koppelmodus ?? this.deviceId === null;
    this.maxChunk = options.maxChunk ?? 180;
    this.settingsVersion = options.settingsVersion ?? 0;
    this.outbox = [...(options.events ?? [])];
    this.now = options.now ?? Date.now;
  }

  // ------------------------------------------------------------------ BleLink

  async read(name: CharacteristicName): Promise<Uint8Array> {
    this.ensureConnected();
    let queue = this.readQueues.get(name);
    if (!queue || queue.length === 0) {
      if (name === "logboek") {
        if (this.logBatch === null) return encodeFrame({ msgId: 0, index: 0, total: 0, data: new Uint8Array() });
        queue = this.frames(this.logBatch);
        this.logBatch = null;
      } else {
        queue = this.frames(JSON.stringify(this.readValue(name)));
      }
      this.readQueues.set(name, queue);
    }
    return queue.shift()!;
  }

  async write(name: CharacteristicName, value: Uint8Array): Promise<void> {
    this.ensureConnected();
    if (this.options.writeLimit && value.length > this.options.writeLimit) {
      throw new DOMException("GATT-schrijfactie mislukt (waarde te lang)", "NetworkError");
    }
    this.writtenFrames.push({ name, bytes: value.slice() });
    let assembler = this.assemblers.get(name);
    if (!assembler) {
      assembler = new Reassembler({ maxBytes: maxBytesFor(name), now: this.now });
      this.assemblers.set(name, assembler);
    }
    const result = assembler.push(value);
    if (result.kind !== "compleet") return;
    const text = decodeText(result.data);
    this.received.push({ name, text });
    this.later(() => this.handle(name, text, result.msgId));
  }

  async subscribe(name: CharacteristicName, onValue: (value: Uint8Array) => void): Promise<() => void> {
    if (name !== "status") throw new Error("Alleen status heeft notify.");
    this.subscribers.add(onValue);
    return () => this.subscribers.delete(onValue);
  }

  onDisconnect(listener: () => void): () => void {
    this.disconnectListeners.add(listener);
    return () => this.disconnectListeners.delete(listener);
  }

  disconnect(): void {
    if (!this.connected) return;
    this.connected = false;
    for (const listener of this.disconnectListeners) listener();
  }

  // ------------------------------------------------------------------ hulpfuncties

  private ensureConnected() {
    if (!this.connected) throw new DOMException("GATT-server is niet verbonden", "NetworkError");
  }

  private frames(text: string): Uint8Array[] {
    this.notifyMsgId = nextMsgId(this.notifyMsgId);
    return encodeMessage(this.notifyMsgId, encodeJson(text), this.maxChunk);
  }

  private later(fn: () => void) {
    const delay = this.options.delayMs ?? 0;
    if (delay > 0) setTimeout(fn, delay);
    else queueMicrotask(fn);
  }

  info(): DeviceInfo {
    return {
      protocol: 1,
      device_id: this.deviceId,
      gekoppeld: this.deviceId !== null,
      koppelmodus: this.koppelmodus,
      max_chunk: this.maxChunk,
      software: "0.6.0",
    };
  }

  status(): Schemas["DeviceStatus"] {
    return {
      ts: new Date(this.now()).toISOString(),
      toestand: this.toestand,
      activiteit: this.toestand === "rust" ? null : "koffie",
      stap: null,
      stappen: null,
      sessie: null,
      profiel: this.profile,
      volume: this.volume,
      lamp: "aan",
      fout: null,
      hulp_fase: null,
      speaker_verbonden: true,
      software: "0.6.0",
      settings_version: this.settingsVersion,
      waarschuwingen: [],
    };
  }

  private readValue(name: CharacteristicName): unknown {
    switch (name) {
      case "info":
        return this.info();
      case "status":
        return { t: "status", ...this.status() };
      case "instellingenversie":
        return { device_id: this.deviceId, version: this.settingsVersion };
      default:
        throw new DOMException(`${name} is niet leesbaar`, "NotSupportedError");
    }
  }

  /** Stuurt een notify op status, in frames van max_chunk. */
  notify(message: unknown) {
    this.notifyText(JSON.stringify(message));
  }

  /**
   * Stuurt een melding voor de cloud als apparaatrapport (docs/protocol.md 7.4), zoals de Pi:
   * {device_id, kind, body, ts, signature} met het bericht (inclusief "t") als body en een
   * nephandtekening.
   */
  report(message: Record<string, unknown>) {
    const kind = message.t === "ack" ? "command_ack" : String(message.t);
    const signed = {
      device_id: this.deviceId,
      kind,
      body: message,
      ts: new Date().toISOString().replace(/\.\d+Z$/, "Z"),
      signature: `sim-${kind}-${this.sentReports.length + 1}`,
    };
    const text = JSON.stringify(signed, null, 1);
    this.sentReports.push(text);
    this.notifyText(text);
  }

  private notifyText(text: string) {
    for (const frame of this.frames(text)) {
      for (const subscriber of [...this.subscribers]) subscriber(frame);
    }
  }

  /** Stuurt een statusmelding, zoals de Pi bij een toestandswijziging doet. */
  emitStatus() {
    this.report({ t: "status", ...this.status() });
  }

  private handle(name: CharacteristicName, text: string, msgId: number) {
    let message: Record<string, unknown>;
    try {
      message = JSON.parse(text) as Record<string, unknown>;
    } catch {
      this.notify({ t: "fout", msg_id: msgId, code: "ongeldig", message: "Geen geldige JSON." });
      return;
    }
    switch (name) {
      case "instellingen":
        return this.handleSettings(message as unknown as Schemas["SettingsPackage"]);
      case "opdracht":
        return this.handleCommand(message as unknown as Schemas["CommandToken"]);
      case "logboek":
        return this.handleLogRequest(message, msgId);
      case "setup":
        return void this.handleSetup(message, msgId);
      default:
        this.notify({ t: "fout", msg_id: msgId, code: "niet_toegestaan", message: `${name} is niet schrijfbaar.` });
    }
  }

  private handleSettings(pkg: Schemas["SettingsPackage"]) {
    const errors: string[] = [];
    if (!pkg.signature || !pkg.key_id) errors.push("Pakket is niet ondertekend.");
    if (pkg.device_id !== this.deviceId) errors.push("Pakket is voor een ander apparaat.");
    if (!(pkg.version > this.settingsVersion)) errors.push(`Versie ${pkg.version} is niet nieuwer dan ${this.settingsVersion}.`);
    if (errors.length) {
      this.report({ t: "settings_result", version: pkg.version, result: "geweigerd", errors });
      return;
    }
    this.settingsVersion = pkg.version;
    this.appliedPayload = pkg.payload;
    if (typeof pkg.payload?.volume === "number") this.volume = pkg.payload.volume;
    if (typeof pkg.payload?.profiel === "string") this.profile = pkg.payload.profiel;
    this.report({ t: "settings_result", version: pkg.version, result: "toegepast", errors: [] });
  }

  private handleCommand(token: Schemas["CommandToken"]) {
    const ack = (result: Schemas["CommandAck"]["result"], message: string) => {
      this.seenCommands.set(token.cmd_id, JSON.stringify({ result, message }));
      this.report({ t: "ack", cmd_id: token.cmd_id, result, message });
    };
    const seen = this.seenCommands.get(token.cmd_id);
    if (seen) {
      this.report({ t: "ack", cmd_id: token.cmd_id, ...(JSON.parse(seen) as object) });
      return;
    }
    if (!token.signature || token.device_id !== this.deviceId) return ack("geweigerd", "Opdracht is niet voor deze slingbag.");
    const expires = Date.parse(token.expires_at);
    if (Number.isFinite(expires) && this.now() > expires + 120_000) return ack("verlopen", "Opdracht is verlopen.");
    const args = token.args as Record<string, unknown>;
    switch (token.command) {
      case "volume": {
        const next = typeof args.volume === "number" ? args.volume : this.volume + Number(args.stap ?? 0);
        this.volume = Math.max(0, Math.min(100, next));
        break;
      }
      case "profiel":
        if (this.options.profiles && !this.options.profiles.includes(String(args.profiel))) {
          return ack("geweigerd", "Dit profiel bestaat niet op de slingbag.");
        }
        this.profile = String(args.profiel);
        break;
      case "uitnodigen":
        this.toestand = "uitnodiging";
        break;
      case "stop":
        this.toestand = "rust";
        break;
      case "hulp_begeleider":
        break;
    }
    this.executedCommands.push(token);
    ack("ok", "Uitgevoerd.");
    this.emitStatus();
  }

  private handleLogRequest(message: Record<string, unknown>, msgId: number) {
    const token = message.relay_token as Schemas["RelayToken"] | undefined;
    if (!token?.signature || token.device_id !== this.deviceId || !token.scope?.includes("log")) {
      this.notify({ t: "fout", msg_id: msgId, code: "niet_toegestaan", message: "Relaytoken ontbreekt of klopt niet." });
      return;
    }
    if (Date.parse(token.expires_at) + 120_000 < this.now()) {
      this.notify({ t: "fout", msg_id: msgId, code: "verlopen", message: "Relaytoken is verlopen." });
      return;
    }
    const afterSeq = Number(message.after_seq ?? 0);
    const max = Math.max(1, Math.min(500, Number(message.max ?? 200)));
    // Alleen een bevestiging van de cloud (ondertekend, voor dit apparaat) haalt iets uit de outbox;
    // de cursor van de telefoon niet. Echte handtekeningen controleert de simulator niet.
    const ack = message.ack as Schemas["EventAck"] | undefined;
    if (ack?.signature && ack.device_id === this.deviceId && Number.isInteger(ack.ack_seq)) {
      this.outbox = this.outbox.filter((e) => e.seq > ack.ack_seq);
    }
    const events: Event[] = [];
    let size = 0;
    for (const event of this.outbox) {
      if (event.seq <= afterSeq) continue;
      const length = JSON.stringify(event).length;
      if (events.length >= max || size + length > 15 * 1024) break;
      events.push(event);
      size += length;
    }
    const batch = { device_id: this.deviceId, events, signature: `sim-${this.deviceId}-${afterSeq}` };
    this.logBatch = JSON.stringify(batch);
    this.readQueues.delete("logboek");
  }

  private async handleSetup(message: Record<string, unknown>, msgId: number) {
    if (message.t === "claim_result") {
      const result = message.result as Schemas["PairingClaimResult"] | undefined;
      if (result?.device_id) this.paired(result.device_id);
      else this.stage("koppelen_fout", "Geen geldig koppelantwoord.");
      return;
    }
    if (!this.koppelmodus) {
      this.notify({ t: "fout", msg_id: msgId, code: "niet_toegestaan", message: "Niet in koppelmodus." });
      return;
    }
    const wifi = message.wifi as { ssid: string; password: string } | null;
    if (wifi) {
      this.stage("wifi_verbinden");
      if (!wifi.ssid || wifi.password.length < 8) {
        this.stage("wifi_fout", "Wachtwoord moet minstens 8 tekens zijn.");
        return;
      }
      this.wifiSsid = wifi.ssid;
      this.stage("wifi_ok");
    }
    const code = message.claim_code as string | null;
    if (!code) return;
    this.stage("koppelen");
    const claim: Schemas["PairingClaim"] = {
      code: normalizePairingCode(code),
      public_key: "cSZR9FC6BbY4mLme9fe6RWMujiUn9_cVzWcexAJMxR4",
      device_info: { model: "Raspberry Pi 3B", software: "0.6.0" },
      proof: "simulator-bewijs",
    };
    if (this.options.internet && this.options.claimDirect) {
      try {
        const result = await this.options.claimDirect(claim);
        this.paired(result.device_id);
      } catch (err) {
        this.stage("koppelen_fout", err instanceof Error ? err.message : "Koppelen mislukt.");
      }
      return;
    }
    this.notify({ t: "setup", stage: "claim_relay", claim });
  }

  private paired(deviceId: string) {
    this.deviceId = deviceId;
    this.koppelmodus = false;
    this.stage("gekoppeld");
  }

  private stage(stage: SetupStage, message?: string) {
    this.notify(message ? { t: "setup", stage, message } : { t: "setup", stage });
  }
}
