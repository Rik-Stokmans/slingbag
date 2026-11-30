// Nagebootste slingbags voor de demomodus: één die al gekoppeld is (Riet, zonder wifi, dus via de
// telefoon) en één nieuwe in koppelmodus.
import type { Schemas } from "../api/client";
import type { DemoKind } from "../bluetooth/BluetoothContext";
import type { BleLink } from "../bluetooth/link";
import { SimulatedSlingbag } from "../bluetooth/simulator";
import { db, ids } from "./db";

export async function createDemoSlingbag(kind: DemoKind, delayMs = 250): Promise<BleLink> {
  if (kind === "nieuw") {
    return new SimulatedSlingbag({ name: "Slingbag-7C10", deviceId: null, internet: false, delayMs });
  }
  const deviceId = ids.deviceRiet;
  const known = db.events.filter((e) => e.device_id === deviceId).map((e) => e.seq);
  const start = Math.max(0, ...known) + 1;
  const now = Date.now();
  const events: Schemas["Event"][] = Array.from({ length: 12 }, (_, i) => ({
    seq: start + i,
    ts: new Date(now - (12 - i) * 15 * 60_000).toISOString(),
    type: (["uitnodiging", "keuze", "stap", "stap", "hulp_begeleider", "afgerond"] as const)[i % 6]!,
    session: `s-demo-${Math.floor(i / 6)}`,
    state: "begeleiding",
    activity: "koffie",
    step: i % 6 >= 2 && i % 6 <= 4 ? (i % 6) - 2 : null,
    detail: i % 6 === 4 ? "aanwijzing" : "",
  }));
  const device = db.devices.find((d) => d.id === deviceId);
  return new SimulatedSlingbag({
    name: "Slingbag-B81C",
    deviceId,
    settingsVersion: device?.applied_version ?? 0,
    events,
    delayMs,
    profiles: db.profiles.filter((p) => p.client_id === ids.clientRiet).map((p) => p.key),
  });
}
