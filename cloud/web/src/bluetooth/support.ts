// Kan deze browser Web Bluetooth gebruiken? Zo niet, dan een duidelijke uitleg wat wel kan.

export type BluetoothSupport =
  | { ok: true }
  | { ok: false; reason: "ios" | "browser" | "onveilig" | "uit"; title: string; message: string };

export interface SupportEnv {
  bluetooth?: { getAvailability?: () => Promise<boolean> } | undefined;
  userAgent: string;
  platform?: string;
  maxTouchPoints?: number;
  isSecureContext: boolean;
}

export function isAppleMobile(env: Pick<SupportEnv, "userAgent" | "platform" | "maxTouchPoints">): boolean {
  if (/iPhone|iPad|iPod/i.test(env.userAgent)) return true;
  // iPadOS doet zich voor als een Mac, maar heeft een touchscreen.
  return /Macintosh/i.test(env.userAgent) && (env.maxTouchPoints ?? 0) > 1;
}

export const IOS_MESSAGE =
  "Op een iPhone of iPad werkt Bluetooth in de browser niet. Dat is niet erg: zodra de slingbag thuiswifi heeft, regel je alles via de cloud in deze app. Voor de eerste installatie verbind je de iPhone met het wifinetwerk ‘Slingbag’ (wachtwoord slingbag-demo) en open je http://10.42.0.1/koppelen.";

export function currentEnv(): SupportEnv {
  const nav = typeof navigator !== "undefined" ? navigator : undefined;
  return {
    bluetooth: (nav as (Navigator & { bluetooth?: Bluetooth }) | undefined)?.bluetooth,
    userAgent: nav?.userAgent ?? "",
    platform: nav?.platform ?? "",
    maxTouchPoints: nav?.maxTouchPoints ?? 0,
    isSecureContext: typeof window !== "undefined" ? window.isSecureContext : false,
  };
}

export async function detectBluetooth(env: SupportEnv = currentEnv()): Promise<BluetoothSupport> {
  if (isAppleMobile(env)) {
    return { ok: false, reason: "ios", title: "Bluetooth werkt niet op een iPhone", message: IOS_MESSAGE };
  }
  if (!env.bluetooth) {
    return {
      ok: false,
      reason: "browser",
      title: "Deze browser ondersteunt geen Bluetooth",
      message:
        "Gebruik Chrome of Edge op een Android-telefoon of een computer. In andere browsers (zoals Firefox en Safari) regel je alles via de cloud zodra de slingbag wifi heeft.",
    };
  }
  if (!env.isSecureContext) {
    return {
      ok: false,
      reason: "onveilig",
      title: "Alleen via een beveiligde verbinding",
      message: "Bluetooth in de browser werkt alleen op een https-adres (of op localhost).",
    };
  }
  try {
    if (env.bluetooth.getAvailability && !(await env.bluetooth.getAvailability())) {
      return {
        ok: false,
        reason: "uit",
        title: "Bluetooth staat uit",
        message: "Zet Bluetooth aan op dit apparaat en probeer het opnieuw.",
      };
    }
  } catch {
    // Niet elke browser kan dit vragen; dan gewoon proberen.
  }
  return { ok: true };
}
