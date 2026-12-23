// Copyright (c) 2026 Reliant Labs

/**
 * The browser's microphone, on a pretend audio thread that runs the real
 * worklet processor. Every sample carries its own number, so one that is
 * lost, handed on twice or out of order shows.
 */

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createBrowserAudio, type MicFrame } from "../audio";
import { prepareMicrophone, resetMicrophoneForTests, type MicReport } from "../microphone";
import { VoiceSession } from "../voiceSession";
import { FakeAudio, SESSION_EVENT, flush, socketFactory } from "./fakes";

const MS = 16;
const QUANTUM = 128;
const OLD_FRAME = 1024;
/** What the mic hears at sample `n`: the number itself, up to NUMBERS, and never silence. */
const NUMBERS = 32_000;
const heardAt = (n: number) => ((n % NUMBERS) + 1.5) / 0x7fff; // the half survives rounding

type Reader = (mic: Float32Array, clock: Float32Array) => void;
type Processor = { process(inputs: Float32Array[][]): boolean; port: { postMessage(data: unknown): void } };
let Processor!: new () => Processor;

/** One browser: its audio contexts share the time, and the page can be busy. */
function browser({ addModule = async () => undefined as void, worklets = true }: { addModule?: () => Promise<void>; worklets?: boolean } = {}) {
  let time = 0;
  let busy = false;
  let toPage: Array<() => void> = [];
  const post = (f: () => void) => (busy ? void toPage.push(f) : f());
  const contexts: Context[] = [];
  const tracks: Array<{ stop: ReturnType<typeof vi.fn> }> = [];

  class Node {
    readers: Node[] = [];
    connect(to: Node) {
      if (to instanceof Node) this.readers.push(to);
      return to;
    }
    disconnect(from?: Node) {
      this.readers = from ? this.readers.filter((n) => n !== from) : [];
    }
    read?: Reader;
  }

  class Context {
    state = "suspended";
    sampleRate: number;
    began = 0;
    ran = 0;
    destination = {};
    merger: Node | null = null;
    /** When the clock was started, in its samples. */
    clockFrom: number | null = null;
    audioWorklet = worklets ? { addModule: vi.fn(addModule) } : undefined;
    constructor(o: { sampleRate: number }) {
      this.sampleRate = o.sampleRate;
      if (o.sampleRate === 16_000) contexts.push(this);
    }
    get currentTime() {
      return this.ran / 16_000;
    }
    async resume() {
      this.state = "running";
    }
    async suspend() {
      this.state = "suspended";
    }
    async close() {
      this.state = "closed";
    }
    createGain = () => new Node();
    createMediaStreamSource = () => new Node();
    createChannelMerger = () => (this.merger = new Node());
    createBuffer(_channels: number, length: number) {
      const data = new Float32Array(length);
      return { getChannelData: () => data };
    }
    createBufferSource = () => Object.assign(new Node(), { buffer: null, loop: false, start: () => void (this.clockFrom = this.ran) });
    createScriptProcessor() {
      const node = Object.assign(new Node(), { onaudioprocess: null as ((e: unknown) => void) | null });
      let mic: number[] = [];
      let clock: number[] = [];
      node.read = (m, c) => {
        mic.push(...m);
        clock.push(...c);
        if (mic.length < OLD_FRAME) return;
        const frame = [new Float32Array(mic), new Float32Array(clock)];
        mic = [];
        clock = [];
        // What the browser does with a page that is busy: this one never comes.
        if (!busy) node.onaudioprocess?.({ inputBuffer: { getChannelData: (i: number) => frame[i] } });
      };
      return node;
    }
    /** The next 8 ms as the audio thread has them. */
    render() {
      if (this.state !== "running") return;
      vi.stubGlobal("currentFrame", this.ran);
      const mic = Float32Array.from({ length: QUANTUM }, (_, i) => heardAt(time + i));
      const from = this.clockFrom;
      const clock = Float32Array.from({ length: QUANTUM }, (_, i) => (from === null ? 0 : ((this.ran + i - from) % 2 ** 20) + 1));
      for (const node of [...(this.merger?.readers ?? [])]) node.read?.(mic, clock);
      this.ran += QUANTUM;
    }
  }

  vi.stubGlobal("AudioContext", Context);
  vi.stubGlobal(
    "AudioWorkletNode",
    class extends Node {
      port = { onmessage: null as ((e: { data: unknown }) => void) | null };
      constructor() {
        super();
        const processor = new Processor();
        processor.port.postMessage = (data) => post(() => this.port.onmessage?.({ data }));
        this.read = (mic, clock) => void processor.process([[mic, clock]]);
      }
    },
  );
  const getUserMedia = vi.fn(async () => {
    const track = { stop: vi.fn() };
    tracks.push(track);
    return { getTracks: () => [track] };
  });
  vi.stubGlobal("fetch", vi.fn(async () => new Response()));
  vi.stubGlobal("navigator", { mediaDevices: { getUserMedia }, userAgentData: {}, userActivation: { hasBeenActive: true } });

  const pass = async (ms: number) => {
    for (let left = ms * MS; left > 0; left -= QUANTUM) {
      for (const c of contexts) c.render();
      time += QUANTUM;
      await vi.advanceTimersByTimeAsync(QUANTUM / MS);
    }
  };
  return {
    contexts,
    tracks,
    getUserMedia,
    /** Time passes, while the person speaks. */
    pass,
    /** The same with the page busy: nothing reaches it until this is over. */
    async block(ms: number) {
      busy = true;
      for (let left = ms * MS; left > 0; left -= QUANTUM) {
        for (const c of contexts) c.render();
        time += QUANTUM;
      }
      busy = false;
      vi.setSystemTime(Date.now() + ms);
      await vi.advanceTimersByTimeAsync(ms);
      const waiting = toPage;
      toPage = [];
      waiting.forEach((f) => f());
    },
  };
}

/** The numbers of the samples in `frames`. */
const numbers = (frames: Array<{ pcm: ArrayBuffer }>) => frames.flatMap((f) => [...new Int16Array(f.pcm)].map((v) => v - 1));
/** The jumps in them: how many samples are missing there, below 0 where some come again. */
const gaps = (n: number[]) =>
  n.slice(1).flatMap((v, i) => {
    const jump = (v - n[i] - 1 + 1.5 * NUMBERS) % NUMBERS - NUMBERS / 2;
    return jump === 0 ? [] : [jump];
  });

async function capture() {
  const frames: MicFrame[] = [];
  const reports: MicReport[] = [];
  const audio = createBrowserAudio((r) => reports.push(r));
  const started = audio.startCapture((f) => frames.push(f));
  await vi.advanceTimersByTimeAsync(0);
  return { audio, frames, reports, started };
}

describe("the microphone", () => {
  beforeEach(async () => {
    vi.useFakeTimers();
    resetMicrophoneForTests();
    if (Processor) return;
    vi.stubGlobal("AudioWorkletProcessor", class { port = { postMessage: () => undefined }; });
    vi.stubGlobal("registerProcessor", (_name: string, p: typeof Processor) => (Processor = p));
    await import("../micProcessor");
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("prepared before the tap, it is read on the audio thread from the first sample, and a busy page loses nothing", async () => {
    const b = browser();
    prepareMicrophone();
    await vi.advanceTimersByTimeAsync(0);
    expect(b.getUserMedia).not.toHaveBeenCalled();
    expect(b.contexts.map((c) => c.state)).toEqual(["suspended"]);
    const { audio, frames, reports } = await capture();
    await b.pass(320);
    await b.block(400);
    await b.pass(320);
    audio.stopCapture();
    audio.close();
    expect(b.contexts).toHaveLength(1);
    expect(numbers(frames)[0]).toBe(0);
    expect(gaps(numbers(frames))).toEqual([]);
    expect(reports).toEqual([{ ms: 1024, lostMs: 0, startLostMs: 0, worklet: true, fallbackMs: 0, fallbackLostMs: 0 }]);
    expect(b.contexts[0].state).toBe("closed");
    expect(b.tracks[0].stop).toHaveBeenCalled();
  });

  it("before the page is touched only the file is fetched, and the first touch prepares the rest, once", async () => {
    const b = browser();
    Object.assign(navigator, { userActivation: { hasBeenActive: false } });
    prepareMicrophone();
    prepareMicrophone();
    expect(b.contexts).toHaveLength(0);
    expect(fetch).toHaveBeenCalledTimes(1);
    window.dispatchEvent(new Event("pointerdown"));
    window.dispatchEvent(new Event("keydown"));
    expect(b.contexts).toHaveLength(1);
  });

  it("a module that is 3 s late: read at once, and changed to the worklet in mid-speech without losing, repeating or reordering a sample", async () => {
    const b = browser({ addModule: () => new Promise((resolve) => setTimeout(resolve, 3_000)) });
    const { audio, frames, reports } = await capture();
    await b.pass(64);
    expect(numbers(frames)).toHaveLength(OLD_FRAME); // the old node, with its first frame
    await b.pass(4_936);
    await b.block(400);
    await b.pass(200);
    audio.stopCapture();
    const n = numbers(frames);
    expect(n[0]).toBe(0);
    expect(gaps(n)).toEqual([]);
    expect(n.length).toBeGreaterThan(5_400 * MS);
    expect(reports[0]).toMatchObject({ lostMs: 0, startLostMs: 0, worklet: true, fallbackLostMs: 0 });
    expect(reports[0].fallbackMs).toBeGreaterThanOrEqual(2_990);
    expect(reports[0].fallbackMs).toBeLessThan(3_100);
  });

  it("counts what the old node lost before the change, and nothing after it", async () => {
    const b = browser({ addModule: () => new Promise((resolve) => setTimeout(resolve, 1_000)) });
    const { audio, frames, reports } = await capture();
    await b.pass(320);
    await b.block(256);
    await b.pass(1_000);
    await b.block(400);
    await b.pass(200);
    audio.stopCapture();
    const lost = gaps(numbers(frames));
    expect(lost).toHaveLength(1);
    expect(reports[0]).toMatchObject({ worklet: true, lostMs: lost[0] / MS, fallbackLostMs: lost[0] / MS });
    expect(reports[0].lostMs).toBeGreaterThan(200);
  });

  it("a page that is busy during the change itself loses at most what the old node still had to give", async () => {
    let load!: () => void;
    const b = browser({ addModule: () => new Promise((resolve) => (load = resolve)) });
    const { audio, frames, reports } = await capture();
    await b.pass(320);
    load();
    await vi.advanceTimersByTimeAsync(0);
    await b.block(300);
    await b.pass(1_000);
    audio.stopCapture();
    const lost = gaps(numbers(frames));
    expect(lost.every((n) => n > 0 && n <= OLD_FRAME)).toBe(true); // never again, never back
    expect(reports[0]).toMatchObject({ worklet: true, lostMs: Math.round(lost.reduce((a, x) => a + x, 0) / MS) });
  });

  it.each<[string, Parameters<typeof browser>[0]]>([
    ["has no worklets", { worklets: false }],
    ["refuses the module", { addModule: async () => Promise.reject(new Error("blocked")) }],
    ["never gets the module", { addModule: () => new Promise(() => undefined) }],
  ])("where the browser %s, the old node is read to the end, and what that loses is counted", async (_what, opts) => {
    const b = browser(opts);
    const { audio, frames, reports } = await capture();
    await b.pass(640);
    await b.block(256);
    await b.pass(640);
    audio.stopCapture();
    const lost = gaps(numbers(frames));
    expect(numbers(frames)[0]).toBe(0);
    expect(lost).toHaveLength(1);
    expect(reports[0]).toMatchObject({ worklet: false, lostMs: lost[0] / MS, fallbackLostMs: lost[0] / MS });
    expect(reports[0].fallbackMs).toBe(reports[0].ms);
  });

  it("a module that could not be loaded ahead is asked for again at the tap", async () => {
    const addModule = vi.fn(async () => undefined as void).mockRejectedValueOnce(new Error("offline"));
    const b = browser({ addModule });
    prepareMicrophone();
    await vi.advanceTimersByTimeAsync(0);
    const { audio, reports } = await capture();
    await b.pass(320);
    audio.stopCapture();
    expect(b.contexts.map((c) => c.state)).toEqual(["closed", "closed"]);
    expect(reports[0].worklet).toBe(true);
  });

  it("time that passes before the first sample counts as lost", async () => {
    const b = browser();
    const audio = createBrowserAudio((r) => reports.push(r));
    const reports: MicReport[] = [];
    const resume = vi.spyOn(AudioContext.prototype, "resume");
    const real = resume.getMockImplementation();
    resume.mockImplementation(async function (this: { state: string }) {
      await new Promise((resolve) => setTimeout(resolve, 500));
      this.state = "running";
    } as typeof real & (() => Promise<void>));
    void audio.startCapture(() => undefined);
    await b.pass(500);
    await b.pass(320);
    audio.stopCapture();
    expect(reports[0].startLostMs).toBeGreaterThanOrEqual(490);
    expect(reports[0].lostMs).toBe(reports[0].startLostMs);
  });

  it("hanging up during the change ends both, and a second call right after has the worklet at once", async () => {
    let load!: () => void;
    const b = browser({ addModule: () => new Promise((resolve) => (load = resolve)) });
    const one = await capture();
    await b.pass(320);
    load();
    await vi.advanceTimersByTimeAsync(0);
    await b.pass(8); // the worklet has begun, and has given nothing yet
    one.audio.stopCapture();
    const before = one.frames.length;
    prepareMicrophone(); // the mic button is back
    load();
    const two = await capture();
    await b.pass(640);
    expect(one.frames).toHaveLength(before);
    expect(one.reports).toHaveLength(1);
    expect(b.contexts.map((c) => c.state)).toEqual(["closed", "running"]);
    two.audio.stopCapture();
    expect(gaps(numbers(two.frames))).toEqual([]);
    expect(two.reports[0]).toMatchObject({ worklet: true, fallbackMs: 0, lostMs: 0 });
  });

  it("a call hung up before the microphone runs reads nothing", async () => {
    const b = browser();
    const audio = createBrowserAudio();
    const frames: MicFrame[] = [];
    const starting = audio.startCapture((f) => frames.push(f));
    await Promise.resolve();
    await Promise.resolve();
    audio.stopCapture();
    await starting;
    await b.pass(320);
    expect(frames).toEqual([]);
  });

  /** A live call on this microphone: what went to the voice server. */
  async function call() {
    const audio = createBrowserAudio();
    const { sockets, create } = socketFactory();
    const tools = { prepare: async () => ({ definitions: [], instructions: "" }), run: vi.fn(), personSpoke: () => undefined, untrustedText: () => undefined, displayName: () => null };
    const session = new VoiceSession({ url: "ws://x", protocols: async () => [], createSocket: create, audio: Object.assign(new FakeAudio({ now: 0 }), { startCapture: audio.startCapture, stopCapture: () => audio.stopCapture() }), tools, prompt: "p", now: () => performance.now() });
    void session.start();
    await vi.advanceTimersByTimeAsync(0);
    await flush();
    sockets[0].server(SESSION_EVENT);
    await flush();
    sockets[0].server({ type: "ready" });
    return { session, sent: () => sockets[0].sent.filter((d): d is ArrayBuffer => d instanceof ArrayBuffer) };
  }

  it.each<[string, Parameters<typeof browser>[0]]>([
    ["the worklet", {}],
    ["the old node", { worklets: false }],
    ["the change from one to the other", { addModule: () => new Promise((resolve) => setTimeout(resolve, 330)) }],
  ])("nothing said while muted is sent, whatever frame it is in: %s", async (_what, opts) => {
    const b = browser(opts);
    const { session, sent } = await call();
    await b.pass(200);
    const muted = 200 * MS;
    session.setMuted(true);
    await b.pass(200);
    await b.block(104); // what was said while muted is still on its way
    const unmuted = 504 * MS;
    session.setMuted(false);
    await b.pass(400);
    session.setMuted(true);
    await b.pass(200);
    session.stop();
    const loud = sent().flatMap((pcm) => [...new Int16Array(pcm)]).filter((v) => v !== 0).map((v) => v - 1);
    expect(loud.filter((n) => n >= muted && n < unmuted)).toEqual([]);
    expect(loud.filter((n) => n >= 904 * MS)).toEqual([]);
    expect(loud.some((n) => n < muted)).toBe(true);
    // Back within two frames of unmuting.
    expect(Math.min(...loud.filter((n) => n >= unmuted)) - unmuted).toBeLessThanOrEqual(2 * OLD_FRAME);
  });
});
