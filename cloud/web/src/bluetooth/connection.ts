// Berichten (JSON) over een BleLink: knippen in frames, schrijven met antwoord, terugvallen op een
// kleine stukgrootte, en notifies van de status-karakteristiek weer aan elkaar plakken.
import {
  FrameError,
  MIN_CHUNK,
  Reassembler,
  clampChunk,
  decodeFrame,
  decodeText,
  encodeJson,
  encodeMessage,
  nextMsgId,
} from "./framing";
import type { BleLink } from "./link";
import { isSignedReport, maxBytesFor, type CharacteristicName, type DeviceInfo, type Notification } from "./protocol";

/**
 * Luistert naar notifies. `message` is de melding zelf (bij een ondertekend rapport de body). `raw` is
 * de tekst precies zoals de slingbag hem stuurde en `signed` zegt of dat een ondertekend apparaatrapport
 * is (docs/protocol.md 7.4): alleen dat mag de telefoon, byte voor byte, aan de cloud doorgeven.
 */
export type NotificationListener = (message: Notification, raw: string, signed: boolean) => void;

export interface ConnectionOptions {
  /** Begin-msg_id; standaard willekeurig zodat een nieuwe verbinding niet met een oud bericht botst. */
  firstMsgId?: number;
  now?: () => number;
  /** Hoeveel frames een leesactie hooguit mag opleveren voordat we stoppen. */
  maxReadFrames?: number;
}

export class SlingbagConnection {
  private msgId: number;
  private chunk = MIN_CHUNK;
  private readonly listeners = new Set<NotificationListener>();
  private readonly statusAssembler: Reassembler;
  private unsubscribe: (() => void) | null = null;
  private readonly now: () => number;
  private readonly maxReadFrames: number;
  info: DeviceInfo | null = null;
  /** Waar als een schrijfactie mislukte en de verbinding nu stukjes van 14 bytes gebruikt. */
  usingFallbackChunk = false;
  /** Fouten bij het lezen van notifies (bijvoorbeeld ongeldige JSON), voor de app. */
  readonly notifyErrors: string[] = [];

  constructor(
    readonly link: BleLink,
    options: ConnectionOptions = {},
  ) {
    this.msgId = options.firstMsgId ?? Math.floor(Math.random() * 0x10000);
    this.now = options.now ?? Date.now;
    this.maxReadFrames = options.maxReadFrames ?? 2000;
    this.statusAssembler = new Reassembler({ now: this.now, maxBytes: maxBytesFor("status") });
  }

  get chunkSize(): number {
    return this.chunk;
  }

  /** Leest info, stelt de stukgrootte in en abonneert op de status-notifies. */
  async open(): Promise<DeviceInfo> {
    const info = (await this.readJson("info")) as DeviceInfo | null;
    if (!info) throw new Error("De slingbag gaf geen informatie terug.");
    if (info.protocol !== 1) throw new Error(`Deze slingbag gebruikt protocolversie ${info.protocol}; de app kent versie 1.`);
    this.info = info;
    this.chunk = clampChunk(info.max_chunk);
    this.unsubscribe = await this.link.subscribe("status", (value) => this.handleNotify(value));
    return info;
  }

  /** Leest info opnieuw, bijvoorbeeld na een gelukte koppeling (device_id en koppelmodus veranderen). */
  async refreshInfo(): Promise<DeviceInfo> {
    const info = (await this.readJson("info")) as DeviceInfo | null;
    if (!info) throw new Error("De slingbag gaf geen informatie terug.");
    this.info = info;
    this.chunk = this.usingFallbackChunk ? MIN_CHUNK : clampChunk(info.max_chunk);
    return info;
  }

  close() {
    this.unsubscribe?.();
    this.unsubscribe = null;
    this.link.disconnect();
  }

  onNotification(listener: NotificationListener): () => void {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  }

  /** Wacht op een notify die aan de voorwaarde voldoet. */
  waitFor<T extends Notification>(predicate: (message: Notification) => message is T, timeoutMs: number): Promise<T>;
  waitFor(predicate: (message: Notification) => boolean, timeoutMs: number): Promise<Notification>;
  waitFor(predicate: (message: Notification) => boolean, timeoutMs: number): Promise<Notification> {
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        off();
        reject(new Error("De slingbag reageerde niet op tijd."));
      }, timeoutMs);
      const off = this.onNotification((message) => {
        if (!predicate(message)) return;
        clearTimeout(timer);
        off();
        resolve(message);
      });
    });
  }

  private handleNotify(value: Uint8Array) {
    try {
      const result = this.statusAssembler.push(value);
      if (result.kind !== "compleet") return;
      const raw = decodeText(result.data);
      const parsed = JSON.parse(raw) as unknown;
      const signed = isSignedReport(parsed);
      const message = (signed ? parsed.body : parsed) as Notification;
      if (!message || typeof message !== "object" || typeof message.t !== "string") return;
      for (const listener of [...this.listeners]) listener(message, raw, signed);
    } catch (err) {
      this.notifyErrors.push(err instanceof Error ? err.message : String(err));
    }
  }

  /**
   * Stuurt één bericht. Mislukt een frame, dan probeert hij het hele bericht één keer opnieuw met
   * stukjes van 14 bytes (8.4) en een nieuw msg_id.
   */
  async send(name: CharacteristicName, message: unknown): Promise<void> {
    const data = encodeJson(message);
    if (data.length > maxBytesFor(name)) {
      throw new FrameError("te_groot", `Bericht is te groot voor ${name} (${data.length} bytes).`);
    }
    try {
      await this.writeFrames(name, data, this.chunk);
    } catch (err) {
      if (this.chunk === MIN_CHUNK) throw err;
      this.chunk = MIN_CHUNK;
      this.usingFallbackChunk = true;
      await this.writeFrames(name, data, this.chunk);
    }
  }

  private async writeFrames(name: CharacteristicName, data: Uint8Array, chunk: number) {
    this.msgId = nextMsgId(this.msgId);
    for (const frame of encodeMessage(this.msgId, data, chunk)) {
      await this.link.write(name, frame);
    }
  }

  /** Leest frames tot het bericht compleet is; `null` bij een frame met total = 0. */
  async readText(name: CharacteristicName): Promise<string | null> {
    const assembler = new Reassembler({ now: this.now, maxBytes: maxBytesFor(name) });
    for (let i = 0; i < this.maxReadFrames; i++) {
      const value = await this.link.read(name);
      const frame = decodeFrame(value);
      const result = assembler.push(value);
      if (result.kind === "geen_bericht") return null;
      if (result.kind === "compleet") return decodeText(result.data);
      if (frame.total === 1) break; // kan niet: één frame is altijd compleet
    }
    throw new FrameError("ongeldig", `Lezen van ${name} leverde geen compleet bericht op.`);
  }

  async readJson(name: CharacteristicName): Promise<unknown> {
    const text = await this.readText(name);
    return text === null ? null : JSON.parse(text);
  }
}
