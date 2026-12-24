// Copyright (c) 2026 Reliant Labs

/** Audio kept before the voice server is ready: its silence is not sent, its speech always is. */

import { describe, expect, it } from "vitest";
import { heldToSend, type HeldFrame } from "../heldAudio";

/** 64 ms frames, as the mic gives them. */
const FRAME_MS = 64;
const frame = (rms: number): HeldFrame => ({ pcm: new ArrayBuffer(2048), rms });
const frames = (ms: number, level: (i: number) => number) => Array.from({ length: Math.round(ms / FRAME_MS) }, (_, i) => frame(level(i)));
/** A room: `level`, give or take a twentieth. */
const room = (ms: number, level = 0.0008) => frames(ms, (i) => level * (1 + 0.05 * Math.sin(i * 2.3)));
/** Speech as measured in recorded clips: loud syllables, soft ones, short gaps. */
const speech = (ms: number, loud = 1) => frames(ms, (i) => loud * [0.03, 0.09, 0.14, 0.06, 0.018, 0.005, 0.045, 0.1][i % 8]);
const length = (f: readonly HeldFrame[]) => f.length * FRAME_MS;
/** What is sent when the server becomes ready. */
const withoutLongSilence = (held: readonly HeldFrame[]) => {
  const send = heldToSend(held, false);
  if (!send) throw new Error("it waits for more sound");
  return send;
};
/** The server is ready with `held`, and `next` follows frame by frame: what is sent of it all, and after how much of `next`. */
function sent(held: HeldFrame[], next: HeldFrame[]): { frames: HeldFrame[]; afterMs: number } {
  for (let n = 0; n <= next.length; n++) {
    const frames = heldToSend([...held, ...next.slice(0, n)], n > 0);
    if (frames) return { frames: [...frames, ...next.slice(n)], afterMs: n * FRAME_MS };
  }
  throw new Error("never sent");
}
const kept = (all: HeldFrame[], part: HeldFrame[]) => {
  const sent = new Set(withoutLongSilence(all));
  return part.every((f) => sent.has(f));
};

describe("withoutLongSilence", () => {
  it.each([
    ["nothing", []],
    ["digital silence", frames(5_000, () => 0)],
    ["a still room", room(5_000)],
    ["a steady fan", room(5_000, 0.012)],
  ])("sends nothing of %s", (_what, held) => {
    expect(withoutLongSilence(held)).toEqual([]);
  });

  it.each([
    ["one quiet speech frame", [frame(0.01)]],
    ["a short quiet utterance without room samples", frames(640, (i) => 0.01 + 0.0005 * Math.sin(i))],
    ["a longer ambiguous utterance", frames(1_920, () => 0.008)],
  ])("keeps %s rather than learning its noise floor from speech", (_what, held) => {
    const after = room(3_000, 0.004);
    expect(sent(held, after).frames).toEqual([...held, ...after]);
  });

  it.each([0, 0.0008])("still discards short unambiguous silence at RMS %s", (rms) => {
    expect(withoutLongSilence([frame(rms)])).toEqual([]);
  });

  it("silence, then speech: the speech whole, with a third of a second before it", () => {
    const words = speech(2_000);
    const held = [...room(5_500), ...words];
    expect(kept(held, words)).toBe(true);
    const lead = length(withoutLongSilence(held)) - length(words);
    expect(lead).toBeGreaterThanOrEqual(250);
    expect(lead).toBeLessThanOrEqual(330);
  });

  it("speech at once is sent as it is, and so are the short pauses in it", () => {
    const held = [...speech(1_500), ...room(500), ...speech(1_500)];
    expect(withoutLongSilence(held)).toEqual(held);
  });

  it("a long pause is shortened to under a second, never closed", () => {
    const held = [...speech(1_500), ...room(6_000), ...speech(1_500)];
    const pause = length(withoutLongSilence(held)) - 2 * length(speech(1_500));
    expect(pause).toBeGreaterThanOrEqual(500);
    expect(pause).toBeLessThanOrEqual(700);
  });

  it("the silence after the last word is cut too: what the mic hears now follows it", () => {
    expect(length(withoutLongSilence([...speech(1_500), ...room(5_000)])) - length(speech(1_500))).toBeLessThanOrEqual(330);
  });

  it("a quiet speaker is heard, in a still room and over a fan", () => {
    const soft = speech(2_000, 0.12); // 0.0006 to 0.017
    for (const around of [room(3_000), room(3_000, 0.004)]) {
      const loudest = soft.filter((f) => f.rms > 0.007);
      expect(kept([...around, ...soft], loudest)).toBe(true);
    }
  });

  it("noise that comes and goes might be speech, so it is kept", () => {
    const street = frames(4_000, (i) => 0.01 * (1 + 0.5 * Math.sin(i / 3)));
    expect(length(withoutLongSilence(street))).toBeGreaterThan(3_500);
  });

  it("speech without a pause, or over a loud room, is all kept", () => {
    const steady = frames(4_000, (i) => 0.05 + 0.02 * Math.sin(i));
    expect(withoutLongSilence(steady)).toEqual(steady);
    const words = speech(2_000).map((f) => frame(Math.hypot(f.rms, 0.03)));
    expect(kept([...room(3_000, 0.03), ...words], words)).toBe(true);
  });
});

describe("a short clip, which alone does not tell the room", () => {
  const FAN = 0.0075;

  it("a steady room, then speech: the room is left out but for a third of a second, whenever the speech starts", () => {
    const words = speech(1_500);
    for (const before of [640, 1_280, 1_600]) {
      const all = [...room(before, FAN), ...words];
      for (const ready of [10, 15, 20, 28]) {
        const { frames } = sent(all.slice(0, ready), all.slice(ready));
        expect(frames.slice(-words.length)).toEqual(words);
        expect(length(frames) - length(words)).toBe(320);
      }
    }
  });

  it("speech that starts it is sent at once", () => {
    const words = speech(1_500);
    expect(sent(words, []).frames).toEqual(words);
    expect(sent(words.slice(0, 1), words.slice(1)).afterMs).toBeLessThanOrEqual(FRAME_MS);
  });

  it("a drawn-out soft sound, then a loud one: both", () => {
    const all = [...frames(576, () => 0.012), ...speech(1_000)];
    expect(sent(all.slice(0, 12), all.slice(12)).frames).toEqual(all);
  });

  it("someone who speaks softly and evenly from the start, and nothing louder after: whole, once there are two seconds", () => {
    const soft = frames(5_000, (i) => 0.006 * (1 + 0.15 * Math.sin(i)));
    for (const ready of [1, 8, 23, 31]) {
      const { frames: all, afterMs } = sent(soft.slice(0, ready), soft.slice(ready));
      expect(all).toEqual(soft);
      expect(ready * FRAME_MS + afterMs).toBeLessThan(2_000 + FRAME_MS);
    }
  });

  it("a soft word that fades, then a loud one: both", () => {
    const fading = [0.018, 0.016, 0.014, 0.012, 0.01, 0.0085, 0.007, 0.006, 0.005, 0.0045].map(frame);
    const all = [...fading, ...speech(1_000)];
    expect(sent(all.slice(0, 12), all.slice(12)).frames).toEqual(all);
  });

  it.each([["loud", 1], ["soft", 0.12]])("a %s yes right at ready, in a noisy room, does not wait for anything after it", (_how, loud) => {
    const noise = room(1_472, FAN);
    const yes = [0.05, 0.13, 0.16, 0.1, 0.06, 0.03].map((rms) => frame(Math.hypot(rms * loud, FAN)));
    const { frames, afterMs } = sent(noise, [...yes, ...room(3_000, FAN)]);
    expect(yes.every((f) => frames.includes(f))).toBe(true);
    expect(afterMs).toBeLessThanOrEqual(length(yes) + FRAME_MS);
  });
});
