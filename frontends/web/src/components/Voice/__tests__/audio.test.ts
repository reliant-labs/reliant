// Copyright (c) 2026 Reliant Labs

/** The browser's microphone: read on the audio thread, on the page's own where that cannot be had, and what was lost is counted. */

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createBrowserAudio, type MicFrame, type MicReport } from "../audio";

const RATE = 16_000;
const FRAME = 1024;
const node = () => ({ connect: vi.fn(), disconnect: vi.fn() });

/** The parts of Web Audio the capture uses, as one microphone. */
function browser(addModule: (() => Promise<void>) | null) {
  let time = 0;
  const worklet = { ...node(), port: { onmessage: null as ((e: { data: unknown }) => void) | null } };
  const processor = { ...node(), onaudioprocess: null as ((e: unknown) => void) | null };
  const track = { stop: vi.fn() };
  class Context {
    state = "running";
    get currentTime() {
      return time;
    }
    destination = {};
    audioWorklet = addModule ? { addModule: vi.fn(addModule) } : undefined;
    resume = async () => undefined;
    close = async () => undefined;
    createMediaStreamSource = node;
    createGain = node;
    createScriptProcessor = () => processor;
  }
  vi.stubGlobal("AudioContext", Context);
  vi.stubGlobal("AudioWorkletNode", function () {
    return worklet;
  });
  vi.stubGlobal("fetch", vi.fn(async () => new Response()));
  vi.stubGlobal("navigator", { mediaDevices: { getUserMedia: async () => ({ getTracks: () => [track] }) } });
  const samples = (level: number) => new Float32Array(FRAME).fill(level);
  return {
    track,
    /** The context's clock, in samples. */
    clock: (samples: number) => void (time = samples / RATE),
    /** The frame that ends `end` samples into the context. */
    onAudioThread: (level: number, end: number) => worklet.port.onmessage?.({ data: { samples: samples(level), end } }),
    onPage: (level: number, end: number) => processor.onaudioprocess?.({ inputBuffer: { getChannelData: () => samples(level) }, playbackTime: end / RATE }),
  };
}

async function capture() {
  const frames: MicFrame[] = [];
  const reports: MicReport[] = [];
  const audio = createBrowserAudio((r) => reports.push(r));
  await audio.startCapture((f) => frames.push(f));
  return { audio, frames, reports };
}

describe("the microphone", () => {
  beforeEach(() => void vi.useFakeTimers());
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("is read on the audio thread: every frame as linear16, in order", async () => {
    const b = browser(async () => undefined);
    const { audio, frames, reports } = await capture();
    b.onPage(0.9, FRAME); // not listened to
    for (let i = 1; i <= 3; i++) b.onAudioThread(i / 10, i * FRAME);
    expect(frames.map((f) => Math.round(f.rms * 10))).toEqual([1, 2, 3]);
    expect(frames.every((f) => f.pcm.byteLength === FRAME * 2)).toBe(true);
    audio.stopCapture();
    audio.close();
    expect(reports).toEqual([{ ms: 192, lostMs: 0, worklet: true }]); // once
    expect(b.track.stop).toHaveBeenCalled();
    b.onAudioThread(0.5, 4 * FRAME);
    expect(frames).toHaveLength(3);
  });

  it("a frame that waited for a busy page says when it was said, not when it came", async () => {
    const b = browser(async () => undefined);
    const { frames } = await capture();
    const now = performance.now();
    b.clock(8 * FRAME);
    b.onAudioThread(0.1, 3 * FRAME);
    b.onAudioThread(0.1, 8 * FRAME);
    expect(frames.map((f) => Math.round(f.at - now))).toEqual([-320, 0]);
  });

  it.each<[string, (() => Promise<void>) | null]>([
    ["has no worklets", null],
    ["refuses the module", async () => Promise.reject(new Error("blocked"))],
    ["does not load it in time", () => new Promise(() => undefined)],
  ])("is read on the page's thread where the browser %s, and what that loses is counted", async (_what, addModule) => {
    const b = browser(addModule);
    const starting = capture();
    await vi.advanceTimersByTimeAsync(1_000);
    const { audio, frames, reports } = await starting;
    b.onPage(0.1, FRAME);
    b.onPage(0.1, 2 * FRAME);
    b.onPage(0.1, 5 * FRAME); // two frames never came
    expect(frames).toHaveLength(3);
    audio.stopCapture();
    expect(reports).toEqual([{ ms: 320, lostMs: 128, worklet: false }]);
  });

  it("a call hung up while the worklet loads reads nothing", async () => {
    let loaded!: () => void;
    const b = browser(() => new Promise((resolve) => (loaded = resolve)));
    const frames: MicFrame[] = [];
    const audio = createBrowserAudio();
    const starting = audio.startCapture((f) => frames.push(f));
    await vi.advanceTimersByTimeAsync(0);
    audio.stopCapture();
    loaded();
    await starting;
    b.onAudioThread(0.5, FRAME);
    expect(frames).toEqual([]);
    expect(b.track.stop).toHaveBeenCalled();
  });
});
