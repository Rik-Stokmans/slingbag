import { describe, expect, it } from "vitest";
import type { Schemas } from "../api/client";
import { fakeApi, json, text } from "../test/fakeApi";
import { Bridge } from "./bridge";
import { SlingbagConnection } from "./connection";
import { decodeFrame } from "./framing";
import type { LogRequest } from "./protocol";
import { runSetup } from "./setup";
import { SimulatedSlingbag } from "./simulator";

const DEVICE = "5b0f3a52-8c1e-4d7a-9f2b-6e4c1d2a3b4c";

function events(from: number, count: number): Schemas["Event"][] {
  return Array.from({ length: count }, (_, i) => ({
    seq: from + i,
    ts: "2026-11-30T10:30:00+01:00",
    type: i % 2 ? "stap" : "keuze",
    session: "s-8f2a",
    state: "begeleiding",
    activity: "koffie",
    step: i % 4,
    detail: "",
  }));
}

function relayToken(): Schemas["RelayToken"] {
  return {
    device_id: DEVICE,
    scope: ["log"],
    issued_at: "2026-11-30T09:30:00Z",
    expires_at: new Date(Date.now() + 300_000).toISOString().replace(/\.\d+Z$/, "Z"),
    key_id: "cloud-test-1",
    signature: "sig",
  };
}

/** Bevestiging zoals de cloud die ondertekent (de simulator controleert de handtekening niet). */
function cloudAck(ackSeq: number, deviceId = DEVICE): Schemas["EventAck"] {
  return { device_id: deviceId, ack_seq: ackSeq, ts: "2026-11-30T09:31:00Z", key_id: "cloud-test-1", signature: `ack-${ackSeq}` };
}

async function connect(sim: SimulatedSlingbag) {
  const conn = new SlingbagConnection(sim, { firstMsgId: 100 });
  await conn.open();
  return conn;
}

const tick = () => new Promise((resolve) => setTimeout(resolve, 0));

describe("brug: instellingen", () => {
  // Bewust met witruimte en een eigen sleutelvolgorde: de telefoon moet precies deze tekst doorgeven.
  const packageText = `{"version": 4, "device_id": "${DEVICE}", "issued_at": "2026-11-30T09:15:00Z",
    "payload": {"volume": 45, "profiel": "rustig", "taal": "nl", "spreeksnelheid": 0.85},
    "key_id": "cloud-test-1", "signature": "AbC_-123"}`;

  it("geeft een nieuwer pakket ongewijzigd door en meldt het resultaat aan de cloud", async () => {
    const sim = new SimulatedSlingbag({ deviceId: DEVICE, settingsVersion: 3, maxChunk: 40 });
    const { api, callsTo } = fakeApi({
      [`GET /v1/devices/${DEVICE}/settings/latest`]: () => text(packageText),
      [`POST /v1/relay/devices/${DEVICE}/settings-ack`]: () => new Response(null, { status: 204 }),
    });
    const conn = await connect(sim);
    const bridge = new Bridge(api, conn, DEVICE);
    bridge.start();

    const result = await bridge.syncSettings();
    expect(result).toEqual({ status: "toegepast", version: 4, errors: [] });
    expect(sim.received.find((r) => r.name === "instellingen")?.text).toBe(packageText);
    // Meer frames nodig bij max_chunk 40, allemaal binnen de grens.
    const frames = sim.writtenFrames.filter((f) => f.name === "instellingen");
    expect(frames.length).toBeGreaterThan(5);
    frames.forEach((f, i) => expect(decodeFrame(f.bytes)).toMatchObject({ index: i, total: frames.length }));
    expect(sim.settingsVersion).toBe(4);
    expect(sim.volume).toBe(45);

    await tick();
    const acks = callsTo(`POST /v1/relay/devices/${DEVICE}/settings-ack`);
    expect(acks).toHaveLength(1);
    // De ondertekende melding van de slingbag gaat byte voor byte door, met handtekening en witruimte.
    const report = sim.sentReports.find((r) => r.includes('"settings_result"'))!;
    expect(acks[0]!.body).toBe(report);
    expect(JSON.parse(acks[0]!.body)).toMatchObject({
      device_id: DEVICE,
      kind: "settings_result",
      body: { t: "settings_result", version: 4, result: "toegepast" },
    });
    expect(JSON.parse(acks[0]!.body).signature).toBeTruthy();
    bridge.stop();
  });

  it("doet niets als de slingbag al actueel is", async () => {
    const sim = new SimulatedSlingbag({ deviceId: DEVICE, settingsVersion: 4 });
    const { api } = fakeApi({ [`GET /v1/devices/${DEVICE}/settings/latest`]: () => text(packageText) });
    const bridge = new Bridge(api, await connect(sim), DEVICE);
    expect(await bridge.syncSettings()).toEqual({ status: "actueel", deviceVersion: 4, cloudVersion: 4 });
    expect(sim.received).toHaveLength(0);
  });

  it("meldt het als er nog geen pakket is", async () => {
    const sim = new SimulatedSlingbag({ deviceId: DEVICE });
    const { api } = fakeApi({});
    const bridge = new Bridge(api, await connect(sim), DEVICE);
    expect(await bridge.syncSettings()).toEqual({ status: "geen_pakket" });
  });

  it("weigert door te geven aan een slingbag die bij een ander apparaat hoort", async () => {
    const sim = new SimulatedSlingbag({ deviceId: "00000000-0000-4000-8000-000000000000" });
    const { api } = fakeApi({ [`GET /v1/devices/${DEVICE}/settings/latest`]: () => text(packageText) });
    const bridge = new Bridge(api, await connect(sim), DEVICE);
    await expect(bridge.syncSettings()).rejects.toThrow(/ander apparaat/);
  });
});

describe("brug: logboek", () => {
  it("leest met een cursor alle gebeurtenissen en geeft de ondertekende batches ongewijzigd door", async () => {
    const sim = new SimulatedSlingbag({ deviceId: DEVICE, events: events(1, 450), maxChunk: 180 });
    const received = new Set<number>();
    const { api, callsTo } = fakeApi({
      [`POST /v1/devices/${DEVICE}/relay-token`]: () => json(relayToken(), 201),
      [`POST /v1/relay/devices/${DEVICE}/events`]: (body) => {
        const batch = JSON.parse(body) as Schemas["SignedEventBatch"];
        let duplicates = 0;
        for (const e of batch.events) {
          if (received.has(e.seq)) duplicates++;
          received.add(e.seq);
        }
        let ack = 0;
        while (received.has(ack + 1)) ack++;
        return json({ accepted: batch.events.length - duplicates, duplicates, ack_seq: ack, ack: cloudAck(ack) });
      },
    });
    const conn = await connect(sim);
    const bridge = new Bridge(api, conn, DEVICE, { logBatchSize: 80 });

    const result = await bridge.syncEvents();
    expect(result).toEqual({ batches: 6, accepted: 450, duplicates: 0, ackSeq: 450 });
    expect(received.size).toBe(450);

    // Wat de cloud kreeg is byte voor byte wat de slingbag klaarzette (met handtekening).
    const posted = callsTo(`POST /v1/relay/devices/${DEVICE}/events`);
    expect(posted).toHaveLength(6);
    for (const call of posted) expect(JSON.parse(call.body).signature).toMatch(/^sim-/);
    // De cursors die de slingbag kreeg: steeds de ack_seq van de cloud, tot slot 450 (dan is de outbox leeg).
    const requests = sim.received.filter((r) => r.name === "logboek").map((r) => JSON.parse(r.text) as LogRequest);
    expect(requests.map((r) => r.after_seq)).toEqual([0, 80, 160, 240, 320, 400, 450]);
    // Met elke cursor ging de ondertekende bevestiging van de vorige ronde ongewijzigd mee.
    expect(requests.map((r) => r.ack ?? null)).toEqual([null, ...[80, 160, 240, 320, 400, 450].map((n) => cloudAck(n))]);
    expect(sim.outbox).toHaveLength(0);
    // Eén relaytoken is genoeg voor alle rondes.
    expect(callsTo(`POST /v1/devices/${DEVICE}/relay-token`)).toHaveLength(1);
  });

  it("stopt als de cloud geen voortgang meldt", async () => {
    const sim = new SimulatedSlingbag({ deviceId: DEVICE, events: events(10, 5) });
    const { api, callsTo } = fakeApi({
      [`POST /v1/devices/${DEVICE}/relay-token`]: () => json(relayToken(), 201),
      [`POST /v1/relay/devices/${DEVICE}/events`]: () => json({ accepted: 5, duplicates: 0, ack_seq: 0, ack: cloudAck(0) }),
    });
    const bridge = new Bridge(api, await connect(sim), DEVICE);
    const result = await bridge.syncEvents();
    expect(result.batches).toBe(1);
    expect(callsTo(`POST /v1/relay/devices/${DEVICE}/events`)).toHaveLength(1);
    expect(bridge.log[0]?.text).toMatch(/mist gebeurtenissen/);
  });

  it("een cursor zonder ondertekende bevestiging van de cloud maakt de outbox niet leeg", async () => {
    // Aanval: een telefoon met een relaytoken die niets aflevert maar wel een hoge cursor stuurt.
    const sim = new SimulatedSlingbag({ deviceId: DEVICE, events: events(1, 20) });
    const conn = await connect(sim);
    await conn.send("logboek", { after_seq: 1000, max: 200, relay_token: relayToken() } satisfies LogRequest);
    expect(sim.outbox).toHaveLength(20);
    // Ook niet met een bevestiging zonder handtekening of voor een ander apparaat.
    const unsigned = { ...cloudAck(1000), signature: "" };
    await conn.send("logboek", { after_seq: 0, max: 200, relay_token: relayToken(), ack: unsigned } satisfies LogRequest);
    await conn.send("logboek", {
      after_seq: 0,
      max: 200,
      relay_token: relayToken(),
      ack: cloudAck(1000, "00000000-0000-4000-8000-000000000000"),
    } satisfies LogRequest);
    expect(sim.outbox).toHaveLength(20);
    // Met de bevestiging van de cloud wel, tot en met de bevestigde seq.
    await conn.send("logboek", { after_seq: 0, max: 200, relay_token: relayToken(), ack: cloudAck(12) } satisfies LogRequest);
    expect(sim.outbox.map((e) => e.seq)).toEqual(events(13, 8).map((e) => e.seq));
  });

  it("laat twee gelijktijdige acties niet door elkaar lopen op de bluetoothverbinding", async () => {
    const sim = new SimulatedSlingbag({ deviceId: DEVICE, events: events(1, 30), maxChunk: 20 });
    const received = new Set<number>();
    const { api } = fakeApi({
      [`POST /v1/devices/${DEVICE}/relay-token`]: () => json(relayToken(), 201),
      [`POST /v1/relay/devices/${DEVICE}/events`]: (body) => {
        const batch = JSON.parse(body) as Schemas["SignedEventBatch"];
        for (const e of batch.events) received.add(e.seq);
        let ack = 0;
        while (received.has(ack + 1)) ack++;
        return json({ accepted: batch.events.length, duplicates: 0, ack_seq: ack, ack: cloudAck(ack) });
      },
    });
    const bridge = new Bridge(api, await connect(sim), DEVICE, { logBatchSize: 10 });

    // Twee keer tegelijk starten (bijvoorbeeld automatisch én via de knop): beide lukken, na elkaar.
    const [first, second] = await Promise.all([bridge.syncEvents(), bridge.syncEvents()]);
    expect(first.ackSeq).toBe(30);
    expect(second.ackSeq).toBe(30);
    expect(received.size).toBe(30);
    // De tweede ronde begon pas na de eerste, en vanaf de laatste ack_seq van de cloud.
    const cursors = sim.received.filter((r) => r.name === "logboek").map((r) => JSON.parse(r.text).after_seq);
    expect(cursors).toEqual([0, 10, 20, 30, 30]);
    expect(second.batches).toBe(0);
    expect(bridge.log.some((l) => l.kind === "fout")).toBe(false);
  });
});

describe("brug: opdrachten en status", () => {
  const token = (command: Schemas["CommandToken"]["command"], args: Record<string, unknown>): Schemas["CommandToken"] => ({
    cmd_id: "c0ffee00-1111-4222-8333-444455556666",
    device_id: DEVICE,
    command,
    args,
    issued_at: "2026-11-30T09:20:00Z",
    expires_at: new Date(Date.now() + 60_000).toISOString(),
    key_id: "cloud-test-1",
    signature: "sig",
  });

  it("schrijft het token via bluetooth bij relay_nodig en geeft de bevestiging door", async () => {
    const sim = new SimulatedSlingbag({ deviceId: DEVICE });
    const { api, callsTo } = fakeApi({
      [`POST /v1/devices/${DEVICE}/commands`]: () => json({ token: token("volume", { stap: -10 }), delivery: "relay_nodig" }, 201),
      [`POST /v1/relay/devices/${DEVICE}/command-acks`]: () => new Response(null, { status: 204 }),
      [`POST /v1/relay/devices/${DEVICE}/status`]: () => new Response(null, { status: 204 }),
    });
    const conn = await connect(sim);
    const bridge = new Bridge(api, conn, DEVICE);
    bridge.start();

    const result = await bridge.sendCommand({ command: "volume", args: { stap: -10 } });
    expect(result).toMatchObject({ delivery: "relay_nodig", viaBluetooth: true });
    await tick();
    await tick();
    expect(sim.volume).toBe(50);
    const acks = callsTo(`POST /v1/relay/devices/${DEVICE}/command-acks`);
    expect(acks).toHaveLength(1);
    // Precies de tekst van de slingbag, niet opnieuw opgebouwd.
    expect(acks[0]!.body).toBe(sim.sentReports.find((r) => r.includes('"ack"')));
    expect(JSON.parse(acks[0]!.body)).toMatchObject({
      device_id: DEVICE,
      kind: "command_ack",
      body: { t: "ack", cmd_id: "c0ffee00-1111-4222-8333-444455556666", result: "ok", message: "Uitgevoerd." },
      ts: expect.stringMatching(/Z$/),
      signature: expect.any(String),
    });
  });

  it("geeft een melding zonder handtekening niet door", async () => {
    const sim = new SimulatedSlingbag({ deviceId: DEVICE });
    const { api, callsTo } = fakeApi({
      [`POST /v1/relay/devices/${DEVICE}/command-acks`]: () => new Response(null, { status: 204 }),
      [`POST /v1/relay/devices/${DEVICE}/status`]: () => new Response(null, { status: 204 }),
    });
    const bridge = new Bridge(api, await connect(sim), DEVICE);
    bridge.start();
    // Zo antwoordt de Pi op een verzonnen opdrachttoken: wel een ack, maar zonder handtekening.
    sim.notify({ t: "ack", cmd_id: "c0ffee00-1111-4222-8333-444455556666", result: "geweigerd", message: "Ongeldige handtekening." });
    // En een rapport waarvan de soort niet bij de body past, telt ook niet als ondertekend.
    sim.notify({ device_id: DEVICE, kind: "status", body: { t: "ack", cmd_id: "x", result: "ok" }, ts: "2026-11-30T09:20:05Z", signature: "sig" });
    await tick();
    await tick();
    expect(callsTo(`POST /v1/relay/devices/${DEVICE}/command-acks`)).toHaveLength(0);
    expect(callsTo(`POST /v1/relay/devices/${DEVICE}/status`)).toHaveLength(0);
    expect(bridge.log.some((e) => e.text.includes("zonder handtekening"))).toBe(true);
    bridge.stop();
  });

  it("kort een ondertekende melding niet in en herschrijft niets", async () => {
    const sim = new SimulatedSlingbag({ deviceId: DEVICE });
    const { api, callsTo } = fakeApi({
      [`POST /v1/relay/devices/${DEVICE}/command-acks`]: () => new Response(null, { status: 204 }),
    });
    const bridge = new Bridge(api, await connect(sim), DEVICE);
    bridge.start();
    // Lange melding met tekens buiten ASCII: vroeger kortte de app die in tot 300 tekens.
    sim.report({ t: "ack", cmd_id: "c0ffee00-1111-4222-8333-444455556666", result: "fout", message: `Speaker niet gevonden – ${"é".repeat(400)}` });
    await tick();
    await tick();
    const acks = callsTo(`POST /v1/relay/devices/${DEVICE}/command-acks`);
    expect(acks).toHaveLength(1);
    expect(acks[0]!.body).toBe(sim.sentReports[0]);
    expect(new TextEncoder().encode(acks[0]!.body)).toEqual(new TextEncoder().encode(sim.sentReports[0]!));
    bridge.stop();
  });

  it("schrijft niet via bluetooth als de cloud het via de WebSocket bezorgt", async () => {
    const sim = new SimulatedSlingbag({ deviceId: DEVICE });
    const { api } = fakeApi({
      [`POST /v1/devices/${DEVICE}/commands`]: () => json({ token: token("stop", {}), delivery: "websocket" }, 201),
    });
    const bridge = new Bridge(api, await connect(sim), DEVICE);
    expect(await bridge.sendCommand({ command: "stop" })).toMatchObject({ viaBluetooth: false });
    expect(sim.received).toHaveLength(0);
  });

  it("geeft een opdracht die twee keer aankomt maar één keer uit", async () => {
    const sim = new SimulatedSlingbag({ deviceId: DEVICE });
    const { api } = fakeApi({
      [`POST /v1/devices/${DEVICE}/commands`]: () => json({ token: token("volume", { stap: 10 }), delivery: "websocket" }, 201),
    });
    const bridge = new Bridge(api, await connect(sim), DEVICE);
    await bridge.sendCommand({ command: "volume", args: { stap: 10 } }, true);
    await bridge.sendCommand({ command: "volume", args: { stap: 10 } }, true);
    await tick();
    expect(sim.volume).toBe(70);
    expect(sim.executedCommands).toHaveLength(1);
  });

  it("geeft status hooguit eens per interval door", async () => {
    const sim = new SimulatedSlingbag({ deviceId: DEVICE });
    const { api, callsTo } = fakeApi({
      [`POST /v1/relay/devices/${DEVICE}/status`]: () => new Response(null, { status: 204 }),
    });
    const bridge = new Bridge(api, await connect(sim), DEVICE, { statusIntervalMs: 40 });
    bridge.start();
    sim.emitStatus();
    sim.volume = 30;
    sim.emitStatus();
    sim.volume = 20;
    sim.emitStatus();
    await tick();
    expect(callsTo(`POST /v1/relay/devices/${DEVICE}/status`)).toHaveLength(1);
    await new Promise((resolve) => setTimeout(resolve, 80));
    const posted = callsTo(`POST /v1/relay/devices/${DEVICE}/status`);
    expect(posted).toHaveLength(2);
    // De laatste stand gaat mee, precies zoals de slingbag hem ondertekende (inclusief het veld t).
    expect(posted[0]!.body).toBe(sim.sentReports[0]);
    expect(posted[1]!.body).toBe(sim.sentReports[2]);
    expect(JSON.parse(posted[1]!.body)).toMatchObject({
      device_id: DEVICE,
      kind: "status",
      body: { t: "status", volume: 20, settings_version: 0 },
    });
    bridge.stop();
  });
});

describe("verbinding", () => {
  it("valt terug op stukjes van 14 bytes als schrijven mislukt", async () => {
    const sim = new SimulatedSlingbag({ deviceId: DEVICE, maxChunk: 180, writeLimit: 40 });
    const conn = await connect(sim);
    expect(conn.chunkSize).toBe(180);
    await conn.send("opdracht", { cmd_id: "x", device_id: DEVICE, command: "stop", args: {}, signature: "s".repeat(80) });
    expect(conn.usingFallbackChunk).toBe(true);
    expect(conn.chunkSize).toBe(14);
    expect(sim.writtenFrames.every((f) => f.bytes.length <= 20)).toBe(true);
    expect(JSON.parse(sim.received[0]!.text).signature).toHaveLength(80);
  });

  it("leest info met de stukgrootte van de slingbag", async () => {
    const sim = new SimulatedSlingbag({ deviceId: null, maxChunk: 60 });
    const conn = await connect(sim);
    expect(conn.info).toMatchObject({ protocol: 1, gekoppeld: false, koppelmodus: true, max_chunk: 60 });
  });
});

describe("eerste installatie", () => {
  it("stelt wifi in en geeft het koppelverzoek door als de slingbag nog geen internet heeft", async () => {
    const sim = new SimulatedSlingbag({ deviceId: null, internet: false });
    const { api, callsTo } = fakeApi({
      "POST /v1/pairing/claim": () =>
        json(
          { device_id: DEVICE, org_id: "o", client_id: "c", cloud_keys: [], api_base: "https://api.slingbag.example" },
          201,
        ),
    });
    const conn = await connect(sim);
    const stages: string[] = [];
    const outcome = await runSetup(
      conn,
      api,
      { wifi: { ssid: "Thuis", password: "geheim-wachtwoord" }, claimCode: "k7qm-4r9x" },
      (stage) => stages.push(stage),
    );
    expect(outcome).toEqual({ ok: true, stage: "gekoppeld" });
    expect(stages).toEqual(["wifi_verbinden", "wifi_ok", "koppelen", "claim_relay", "gekoppeld"]);
    expect(sim.deviceId).toBe(DEVICE);
    expect(sim.wifiSsid).toBe("Thuis");
    const claim = JSON.parse(callsTo("POST /v1/pairing/claim")[0]!.body);
    expect(claim.code).toBe("K7QM4R9X");
    // Het wachtwoord gaat alleen naar de slingbag, nooit naar de cloud.
    expect(JSON.stringify(callsTo("POST /v1/pairing/claim"))).not.toContain("geheim-wachtwoord");
  });

  it("weigert als de slingbag niet in koppelmodus staat", async () => {
    const sim = new SimulatedSlingbag({ deviceId: DEVICE });
    const { api } = fakeApi({});
    const outcome = await runSetup(await connect(sim), api, { wifi: null, claimCode: "K7QM-4R9X" }, () => undefined);
    expect(outcome).toMatchObject({ ok: false, message: expect.stringMatching(/koppelmodus/) });
  });

  it("meldt een wifi-fout", async () => {
    const sim = new SimulatedSlingbag({ deviceId: null });
    const { api } = fakeApi({});
    const outcome = await runSetup(await connect(sim), api, { wifi: { ssid: "Thuis", password: "kort" }, claimCode: null }, () => undefined);
    expect(outcome).toMatchObject({ ok: false, stage: "wifi_fout" });
  });
});
