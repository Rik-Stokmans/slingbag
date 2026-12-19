// Frames voor Bluetooth LE (docs/protocol.md, paragraaf 8.3 en 8.4).
//
// Elke waarde op een karakteristiek is één frame:
//   byte 0–1  msg_id  (uint16, big-endian)
//   byte 2–3  index   (uint16, big-endian), 0 … total−1
//   byte 4–5  total   (uint16, big-endian), 0 = "geen bericht"
//   byte 6…   een stuk van de UTF-8-JSON van het bericht

export const HEADER_BYTES = 6;
/** Kleinste stukgrootte: MTU 23 − 9 bytes. */
export const MIN_CHUNK = 14;
/** Grootste stukgrootte die de Pi aanbiedt. */
export const MAX_CHUNK = 500;
/** Een onvolledig bericht vervalt na 30 seconden. */
export const INCOMPLETE_TIMEOUT_MS = 30_000;
/** Instellingen mogen 256 KiB zijn, de andere karakteristieken 16 KiB. */
export const MAX_SETTINGS_BYTES = 256 * 1024;
export const MAX_MESSAGE_BYTES = 16 * 1024;

export interface Frame {
  msgId: number;
  index: number;
  total: number;
  data: Uint8Array;
}

export class FrameError extends Error {
  constructor(
    readonly code: "ongeldig" | "te_groot" | "verlopen",
    message: string,
  ) {
    super(message);
    this.name = "FrameError";
  }
}

/** Begrenst de stukgrootte tussen 14 en 500 bytes. */
export function clampChunk(chunk: number | undefined | null): number {
  if (!chunk || !Number.isFinite(chunk)) return MIN_CHUNK;
  return Math.max(MIN_CHUNK, Math.min(MAX_CHUNK, Math.floor(chunk)));
}

/** Volgende msg_id; na 65535 komt 0. */
export function nextMsgId(current: number): number {
  return (current + 1) & 0xffff;
}

export function encodeFrame(frame: Frame): Uint8Array {
  const out = new Uint8Array(HEADER_BYTES + frame.data.length);
  const view = new DataView(out.buffer);
  view.setUint16(0, frame.msgId & 0xffff);
  view.setUint16(2, frame.index);
  view.setUint16(4, frame.total);
  out.set(frame.data, HEADER_BYTES);
  return out;
}

export function decodeFrame(value: Uint8Array | DataView | ArrayBuffer): Frame {
  const bytes =
    value instanceof Uint8Array
      ? value
      : value instanceof DataView
        ? new Uint8Array(value.buffer, value.byteOffset, value.byteLength)
        : new Uint8Array(value);
  if (bytes.length < HEADER_BYTES) throw new FrameError("ongeldig", "Frame is korter dan de kop van 6 bytes.");
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  const frame: Frame = {
    msgId: view.getUint16(0),
    index: view.getUint16(2),
    total: view.getUint16(4),
    data: bytes.slice(HEADER_BYTES),
  };
  if (frame.total > 0 && frame.index >= frame.total) {
    throw new FrameError("ongeldig", `Index ${frame.index} past niet bij totaal ${frame.total}.`);
  }
  return frame;
}

/** Knipt een bericht in frames van hooguit `chunk` bytes data. Ook een leeg bericht is één frame. */
export function encodeMessage(msgId: number, data: Uint8Array, chunk: number): Uint8Array[] {
  if (!Number.isInteger(chunk) || chunk < 1) throw new RangeError("stukgrootte moet een positief geheel getal zijn");
  const total = Math.max(1, Math.ceil(data.length / chunk));
  if (total > 0xffff) throw new FrameError("te_groot", "Bericht heeft te veel frames.");
  const frames: Uint8Array[] = [];
  for (let index = 0; index < total; index++) {
    frames.push(encodeFrame({ msgId, index, total, data: data.subarray(index * chunk, (index + 1) * chunk) }));
  }
  return frames;
}

export function encodeJson(value: unknown): Uint8Array {
  return new TextEncoder().encode(typeof value === "string" ? value : JSON.stringify(value));
}

const strictDecoder = new TextDecoder("utf-8", { fatal: true });

export function decodeText(bytes: Uint8Array): string {
  try {
    return strictDecoder.decode(bytes);
  } catch {
    throw new FrameError("ongeldig", "Bericht is geen geldige UTF-8.");
  }
}

export type PushResult =
  | { kind: "bezig" }
  | { kind: "compleet"; msgId: number; data: Uint8Array }
  | { kind: "geen_bericht"; msgId: number };

export interface ReassemblerOptions {
  maxBytes?: number;
  timeoutMs?: number;
  now?: () => number;
}

/**
 * Plakt frames weer aan elkaar. Regels uit 8.3: frames komen in volgorde; een onverwachte index of
 * een nieuw msg_id midden in een bericht laat het oude bericht vervallen; na 30 seconden vervalt een
 * onvolledig bericht; een te groot bericht wordt geweigerd.
 */
export class Reassembler {
  private current: { msgId: number; total: number; next: number; parts: Uint8Array[]; size: number; startedAt: number } | null =
    null;
  private readonly maxBytes: number;
  private readonly timeoutMs: number;
  private readonly now: () => number;
  /** Aantal berichten dat onderweg is vervallen (voor diagnose in de app). */
  dropped = 0;

  constructor(options: ReassemblerOptions = {}) {
    this.maxBytes = options.maxBytes ?? MAX_MESSAGE_BYTES;
    this.timeoutMs = options.timeoutMs ?? INCOMPLETE_TIMEOUT_MS;
    this.now = options.now ?? Date.now;
  }

  get pending(): boolean {
    return this.current !== null;
  }

  reset() {
    if (this.current) this.dropped++;
    this.current = null;
  }

  push(value: Uint8Array | DataView | ArrayBuffer): PushResult {
    const frame = decodeFrame(value);
    const now = this.now();

    if (this.current && now - this.current.startedAt > this.timeoutMs) this.reset();

    if (frame.total === 0) {
      this.reset();
      return { kind: "geen_bericht", msgId: frame.msgId };
    }

    const cur = this.current;
    const continues = cur !== null && cur.msgId === frame.msgId && cur.next === frame.index && cur.total === frame.total;
    if (!continues) {
      // Nieuw bericht, of een gat/verkeerde volgorde: het oude bericht vervalt.
      if (cur) this.reset();
      if (frame.index !== 0) {
        throw new FrameError("ongeldig", `Frame ${frame.index} van bericht ${frame.msgId} zonder begin.`);
      }
      this.current = { msgId: frame.msgId, total: frame.total, next: 0, parts: [], size: 0, startedAt: now };
    }

    const msg = this.current!;
    msg.size += frame.data.length;
    if (msg.size > this.maxBytes) {
      this.reset();
      throw new FrameError("te_groot", `Bericht is groter dan ${this.maxBytes} bytes.`);
    }
    msg.parts.push(frame.data);
    msg.next++;
    if (msg.next < msg.total) return { kind: "bezig" };

    const data = new Uint8Array(msg.size);
    let offset = 0;
    for (const part of msg.parts) {
      data.set(part, offset);
      offset += part.length;
    }
    this.current = null;
    return { kind: "compleet", msgId: msg.msgId, data };
  }
}
