// GATT-service van de slingbag en de berichten erop (docs/protocol.md, paragraaf 8).
import type { Schemas } from "../api/client";

export const SERVICE_UUID = "a1860001-36e7-4e53-939e-db90c121a38f";

export const CHARACTERISTICS = {
  info: "a1860002-36e7-4e53-939e-db90c121a38f",
  status: "a1860003-36e7-4e53-939e-db90c121a38f",
  opdracht: "a1860004-36e7-4e53-939e-db90c121a38f",
  instellingen: "a1860005-36e7-4e53-939e-db90c121a38f",
  instellingenversie: "a1860006-36e7-4e53-939e-db90c121a38f",
  logboek: "a1860007-36e7-4e53-939e-db90c121a38f",
  setup: "a1860008-36e7-4e53-939e-db90c121a38f",
} as const;

export type CharacteristicName = keyof typeof CHARACTERISTICS;

/** Naam waarmee de Pi adverteert: Slingbag-XXXX. */
export const NAME_PREFIX = "Slingbag-";

export interface DeviceInfo {
  protocol: number;
  device_id: string | null;
  gekoppeld: boolean;
  koppelmodus: boolean;
  max_chunk: number;
  software: string;
}

export interface SettingsVersion {
  device_id: string | null;
  version: number;
}

export type SetupStage =
  | "wifi_verbinden"
  | "wifi_ok"
  | "wifi_fout"
  | "koppelen"
  | "gekoppeld"
  | "koppelen_fout"
  | "claim_relay";

/** Notify-berichten op de status-karakteristiek. */
export type Notification =
  | ({ t: "status" } & Schemas["DeviceStatus"])
  | { t: "ack"; cmd_id: string; result: Schemas["CommandAck"]["result"]; message?: string }
  | { t: "settings_result"; version: number; result: "toegepast" | "geweigerd"; errors?: string[] }
  | { t: "setup"; stage: SetupStage; message?: string; claim?: Schemas["PairingClaim"] }
  | { t: "fout"; msg_id?: number; code: "te_groot" | "ongeldig" | "niet_toegestaan" | "verlopen"; message?: string };

/**
 * Door de slingbag ondertekend rapport (docs/protocol.md 7.4) zoals het via bluetooth binnenkomt:
 * de body is een melding hierboven (status, ack of settings_result).
 */
export interface SignedReport {
  device_id: string;
  kind: "settings_result" | "command_ack" | "status";
  body: Notification;
  ts: string;
  signature: string;
}

const REPORT_KINDS: Record<SignedReport["kind"], Notification["t"]> = {
  settings_result: "settings_result",
  command_ack: "ack",
  status: "status",
};

/** Is dit bericht een ondertekend apparaatrapport met een bijpassende body? */
export function isSignedReport(value: unknown): value is SignedReport {
  if (!value || typeof value !== "object") return false;
  const r = value as Partial<SignedReport>;
  if (typeof r.device_id !== "string" || typeof r.ts !== "string" || typeof r.signature !== "string" || !r.signature) return false;
  if (typeof r.kind !== "string" || !(r.kind in REPORT_KINDS)) return false;
  return !!r.body && typeof r.body === "object" && r.body.t === REPORT_KINDS[r.kind];
}

export interface SetupMessage {
  t: "setup";
  wifi: { ssid: string; password: string } | null;
  claim_code: string | null;
}

export interface LogRequest {
  after_seq: number;
  max: number;
  relay_token: Schemas["RelayToken"];
  /**
   * Laatste bevestiging van de cloud (ondertekend, domein slingbag/event-ack/v1), ongewijzigd
   * doorgegeven. Alleen hierop haalt de slingbag gebeurtenissen uit zijn outbox; `after_seq` kiest
   * alleen welke gebeurtenissen hij klaarzet (8.5).
   */
  ack?: Schemas["EventAck"];
}

/** Grenzen per karakteristiek (8.3): instellingen 256 KiB, de rest 16 KiB. */
export function maxBytesFor(name: CharacteristicName): number {
  return name === "instellingen" ? 256 * 1024 : 16 * 1024;
}

/** Normaliseert een koppelcode zoals cloud en apparaat dat doen (3.1). */
export function normalizePairingCode(code: string): string {
  return code
    .toUpperCase()
    .replace(/[-\s]/g, "")
    .replace(/O/g, "0")
    .replace(/[IL]/g, "1");
}
