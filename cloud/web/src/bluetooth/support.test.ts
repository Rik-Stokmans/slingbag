import { describe, expect, it } from "vitest";
import { detectBluetooth, isAppleMobile } from "./support";

const chromeAndroid = "Mozilla/5.0 (Linux; Android 15; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0 Mobile Safari/537.36";
const iphone = "Mozilla/5.0 (iPhone; CPU iPhone OS 19_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/19.0 Mobile/15E148 Safari/604.1";
const ipad = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/19.0 Safari/605.1.15";

describe("Web Bluetooth herkennen", () => {
  it("werkt in Chrome op Android", async () => {
    const result = await detectBluetooth({
      userAgent: chromeAndroid,
      isSecureContext: true,
      bluetooth: { getAvailability: async () => true },
    });
    expect(result).toEqual({ ok: true });
  });

  it("verwijst een iPhone naar de cloud en de hotspot", async () => {
    const result = await detectBluetooth({ userAgent: iphone, isSecureContext: true });
    expect(result.ok).toBe(false);
    if (!result.ok) {
      expect(result.reason).toBe("ios");
      expect(result.message).toMatch(/cloud/);
      expect(result.message).toMatch(/10\.42\.0\.1\/koppelen/);
    }
  });

  it("herkent een iPad die zich als Mac voordoet", () => {
    expect(isAppleMobile({ userAgent: ipad, maxTouchPoints: 5 })).toBe(true);
    expect(isAppleMobile({ userAgent: ipad, maxTouchPoints: 0 })).toBe(false);
  });

  it("legt uit welke browsers wel werken", async () => {
    const result = await detectBluetooth({ userAgent: "Firefox", isSecureContext: true });
    expect(result).toMatchObject({ ok: false, reason: "browser", message: expect.stringMatching(/Chrome of Edge/) });
  });

  it("meldt dat Bluetooth uit staat en dat https nodig is", async () => {
    expect(
      await detectBluetooth({ userAgent: chromeAndroid, isSecureContext: true, bluetooth: { getAvailability: async () => false } }),
    ).toMatchObject({ ok: false, reason: "uit" });
    expect(await detectBluetooth({ userAgent: chromeAndroid, isSecureContext: false, bluetooth: {} })).toMatchObject({
      ok: false,
      reason: "onveilig",
    });
  });
});
