import { describe, expect, it } from "vitest";
import {
  FrameError,
  MIN_CHUNK,
  Reassembler,
  clampChunk,
  decodeFrame,
  decodeText,
  encodeFrame,
  encodeJson,
  encodeMessage,
  nextMsgId,
} from "./framing";

function bytes(n: number, fill = 0x61): Uint8Array {
  return new Uint8Array(n).fill(fill);
}

describe("frames maken", () => {
  it("zet msg_id, index en total big-endian in de kop van 6 bytes", () => {
    const frame = encodeFrame({ msgId: 0x0102, index: 3, total: 0x0a0b, data: new Uint8Array([0x7b, 0x7d]) });
    expect([...frame]).toEqual([0x01, 0x02, 0x00, 0x03, 0x0a, 0x0b, 0x7b, 0x7d]);
    expect(decodeFrame(frame)).toEqual({ msgId: 0x0102, index: 3, total: 0x0a0b, data: new Uint8Array([0x7b, 0x7d]) });
  });

  it("maakt van een kort bericht één frame en van een leeg bericht ook", () => {
    expect(encodeMessage(7, encodeJson({ a: 1 }), 180)).toHaveLength(1);
    const [empty] = encodeMessage(7, new Uint8Array(), 180);
    expect(decodeFrame(empty!)).toMatchObject({ index: 0, total: 1 });
  });

  it("knipt in stukken van hooguit chunk bytes, in volgorde", () => {
    const frames = encodeMessage(42, bytes(1000), 180);
    expect(frames).toHaveLength(6);
    frames.forEach((frame, i) => {
      const decoded = decodeFrame(frame);
      expect(decoded).toMatchObject({ msgId: 42, index: i, total: 6 });
      expect(decoded.data.length).toBe(i < 5 ? 180 : 100);
      expect(frame.length).toBeLessThanOrEqual(180 + 6);
    });
  });

  it("past met 14 bytes data in de kleinste MTU (23 − 3)", () => {
    for (const frame of encodeMessage(1, bytes(100), MIN_CHUNK)) expect(frame.length).toBeLessThanOrEqual(20);
  });

  it("laat msg_id na 65535 terug naar 0 springen", () => {
    expect(nextMsgId(65534)).toBe(65535);
    expect(nextMsgId(65535)).toBe(0);
  });

  it("begrenst de stukgrootte tussen 14 en 500", () => {
    expect(clampChunk(180)).toBe(180);
    expect(clampChunk(508)).toBe(500);
    expect(clampChunk(3)).toBe(14);
    expect(clampChunk(undefined)).toBe(14);
    expect(clampChunk(Number.NaN)).toBe(14);
  });

  it("weigert een te kort frame of een index buiten het totaal", () => {
    expect(() => decodeFrame(new Uint8Array([0, 1, 0]))).toThrow(FrameError);
    expect(() => decodeFrame(encodeFrame({ msgId: 1, index: 2, total: 2, data: new Uint8Array() }))).toThrow(/Index 2/);
  });
});

describe("frames weer aan elkaar plakken", () => {
  it("geeft het hele bericht terug na het laatste frame, ook met tekens van meer bytes over de grens", () => {
    const text = JSON.stringify({ tekst: "Het is koffietijd ☕. Wil je koffiezetten? Cliënt één 😀".repeat(20) });
    const data = encodeJson(text);
    const assembler = new Reassembler();
    const frames = encodeMessage(9, data, 17); // oneven stukgrootte: knipt midden in tekens
    frames.slice(0, -1).forEach((f) => expect(assembler.push(f)).toEqual({ kind: "bezig" }));
    const result = assembler.push(frames.at(-1)!);
    expect(result.kind).toBe("compleet");
    if (result.kind === "compleet") expect(decodeText(result.data)).toBe(text);
  });

  it("laat een onvolledig bericht vervallen als er een nieuw msg_id komt", () => {
    const assembler = new Reassembler();
    const first = encodeMessage(1, bytes(50), 20);
    const second = encodeMessage(2, encodeJson('{"t":"status"}'), 20);
    assembler.push(first[0]!);
    assembler.push(first[1]!);
    expect(assembler.push(second[0]!)).toMatchObject({ kind: "compleet", msgId: 2 });
    expect(assembler.dropped).toBe(1);
    // Het rest-frame van het oude bericht wordt niet meer aangenomen.
    expect(() => assembler.push(first[2]!)).toThrow(/zonder begin/);
  });

  it("laat het bericht vervallen bij een onverwachte index", () => {
    const assembler = new Reassembler();
    const frames = encodeMessage(5, bytes(60), 20);
    assembler.push(frames[0]!);
    expect(() => assembler.push(frames[2]!)).toThrow(FrameError);
    expect(assembler.pending).toBe(false);
    // Opnieuw beginnen lukt gewoon.
    for (const f of frames.slice(0, 2)) assembler.push(f);
    expect(assembler.push(frames[2]!).kind).toBe("compleet");
  });

  it("laat een onvolledig bericht na 30 seconden vervallen", () => {
    let now = 0;
    const assembler = new Reassembler({ now: () => now });
    const frames = encodeMessage(5, bytes(40), 20);
    assembler.push(frames[0]!);
    now = 30_001;
    expect(() => assembler.push(frames[1]!)).toThrow(/zonder begin/);
    expect(assembler.dropped).toBe(1);
  });

  it("weigert een bericht dat groter wordt dan de grens", () => {
    const assembler = new Reassembler({ maxBytes: 100 });
    const frames = encodeMessage(3, bytes(150), 60);
    assembler.push(frames[0]!);
    try {
      assembler.push(frames[1]!);
      expect.unreachable();
    } catch (err) {
      expect(err).toBeInstanceOf(FrameError);
      expect((err as FrameError).code).toBe("te_groot");
    }
    expect(assembler.pending).toBe(false);
  });

  it("herkent een frame met total = 0 als 'geen bericht'", () => {
    const assembler = new Reassembler();
    expect(assembler.push(encodeFrame({ msgId: 8, index: 0, total: 0, data: new Uint8Array() }))).toEqual({
      kind: "geen_bericht",
      msgId: 8,
    });
  });

  it("weigert ongeldige UTF-8", () => {
    expect(() => decodeText(new Uint8Array([0xc3, 0x28]))).toThrow(/UTF-8/);
  });
});
