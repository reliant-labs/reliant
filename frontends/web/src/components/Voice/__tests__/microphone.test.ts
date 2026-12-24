// Copyright (c) 2026 Reliant Labs

/**
 * The browser's microphone, on a pretend audio thread that runs the real
 * worklet processor. Every sample carries its own number, so one that is
 * lost, handed on twice or out of order shows.
 */

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createBrowserAudio, type MicFrame } from "../audio";
import { fetchMicrophone, prepareMicrophone, resetMicrophoneForTests, type MicReport } from "../microphone";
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
function browser({ addModule = async () => undefined as void, worklets = true, lagging = false }: { addModule?: () => Promise<void>; worklets?: boolean; lagging?: boolean } = {}) {
  let time = 0;
  let lag = 0;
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
    source: Node | null = null;
    merger: Node | null = null;
    /** When the clock was started, in its samples. */
    clockFrom: number | null = null;
    audioWorklet = worklets ? { addModule: vi.fn(addModule) } : undefined;
    constructor(o: { sampleRate: number }) {
      this.sampleRate = o.sampleRate;
      if (o.sampleRate === 16_000) contexts.push(this);
    }
    /** As the page reads it: behind by up to 48 ms, and not always the same. */
    get currentTime() {
      return Math.max(0, this.ran - lag) / 16_000;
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
    createMediaStreamSource = () => (this.source = new Node());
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
      let missed = false;
      node.read = (m, c) => {
        mic.push(...m);
        clock.push(...c);
        if (mic.length < OLD_FRAME) return;
        const frame = [new Float32Array(mic), new Float32Array(clock)];
        mic = [];
        clock = [];
        // What the browser does with a page that is busy: this one never comes, and the next may come twice.
        const hand = () => node.onaudioprocess?.({ inputBuffer: { getChannelData: (i: number) => frame[i] } });
        if (busy) missed = true;
        else {
          hand();
          if (missed) hand();
          missed = false;
        }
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
      for (const node of [...(this.source?.readers ?? []), ...(this.merger?.readers ?? [])]) node.read?.(mic, clock);
      this.ran += QUANTUM;
    }
  }

  vi.stubGlobal("AudioContext", Context);
  vi.stubGlobal("requestIdleCallback", (f: () => void) => setTimeout(f, 50));
  vi.stubGlobal(
    "AudioWorkletNode",
    class extends Node {
      port = { onmessage: null as ((e: { data: unknown }) => void) | null };
      constructor() {
        super();
        const processor = new Processor();
        processor.port.postMessage = (data) => post(() => this.port.onmessage?.({ data }));
        this.read = (mic) => void processor.process([[mic]]);
      }
    },
  );
  if (!worklets) vi.stubGlobal("AudioWorkletNode", undefined);
  const getUserMedia = vi.fn(async () => {
    await new Promise((resolve) => setTimeout(resolve, 0)); // never at once
    const track = { stop: vi.fn() };
    tracks.push(track);
    return { getTracks: () => [track] };
  });
  vi.stubGlobal("fetch", vi.fn(async () => new Response()));
  vi.stubGlobal("navigator", { mediaDevices: { getUserMedia }, userAgentData: {} });

  const pass = async (ms: number) => {
    for (let left = ms * MS; left > 0; left -= QUANTUM) {
      if (lagging) lag = (lag + 5 * QUANTUM) % (7 * QUANTUM);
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
    /** The sound stops for a while, and the audio clock with it. */
    async stall(ms: number) {
      time += ms * MS;
      await vi.advanceTimersByTimeAsync(ms);
    },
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

/** An audio context that takes `ms` to run. */
function slowToRun(ms: number) {
  vi.spyOn(AudioContext.prototype, "resume").mockImplementation(async function (this: { state: string }) {
    await new Promise((resolve) => setTimeout(resolve, ms));
    this.state = "running";
  } as () => Promise<void>);
}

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
    expect(reports).toHaveLength(1);
    expect(reports[0]).toMatchObject({ ms: 1040, lostMs: 0, startLostMs: 0, read: "worklet" });
    expect(reports[0].behindMs).toBeLessThan(64);
    expect(b.contexts[0].state).toBe("closed");
    expect(b.tracks[0].stop).toHaveBeenCalled();
  });

  it("a tap without any sign before it prepares it while the microphone is being opened", async () => {
    const b = browser();
    const { audio, reports } = await capture();
    await b.pass(320);
    audio.stopCapture();
    expect(b.contexts).toHaveLength(1);
    expect(reports[0].read).toBe("worklet");
  });

  it("a module that is there a moment after the microphone is waited for, and that moment is counted", async () => {
    const b = browser({ addModule: () => new Promise((resolve) => setTimeout(resolve, 40)) });
    const { audio, reports } = await capture();
    await b.pass(320);
    audio.stopCapture();
    expect(b.contexts).toHaveLength(1);
    expect(reports[0].read).toBe("worklet");
    expect(reports[0].startLostMs).toBeLessThanOrEqual(48);
  });

  it("a page that offers a mic gets it ready once idle: once, and without opening it", async () => {
    const b = browser();
    fetchMicrophone();
    fetchMicrophone();
    expect(b.contexts).toHaveLength(0);
    await vi.advanceTimersByTimeAsync(50);
    fetchMicrophone();
    await vi.advanceTimersByTimeAsync(50);
    expect(b.contexts).toHaveLength(1);
    expect(b.contexts[0].state).toBe("suspended");
    expect(b.contexts[0].audioWorklet!.addModule).toHaveBeenCalledTimes(1);
    expect(navigator.mediaDevices.getUserMedia).not.toHaveBeenCalled();
    const { audio, reports } = await capture();
    await b.pass(320);
    audio.stopCapture();
    expect(reports[0]).toMatchObject({ read: "worklet", lostMs: 0 });
  });

  it("outside Chromium nothing is prepared or loaded", async () => {
    const b = browser();
    vi.stubGlobal("navigator", { mediaDevices: navigator.mediaDevices }); // Safari, Firefox
    fetchMicrophone();
    prepareMicrophone();
    await vi.advanceTimersByTimeAsync(50);
    expect(b.contexts).toHaveLength(0);
    const { audio, frames, reports } = await capture();
    await b.pass(640);
    audio.stopCapture();
    expect(numbers(frames)[0]).toBe(0);
    expect(gaps(numbers(frames))).toEqual([]);
    expect(b.contexts).toHaveLength(1);
    expect(b.contexts[0].audioWorklet!.addModule).not.toHaveBeenCalled();
    expect(reports[0].read).toBe("unsupported");
  });

  it.each<[string, MicReport["read"], Parameters<typeof browser>[0]]>([
    ["comes 3 s late", "late", { addModule: () => new Promise((resolve) => setTimeout(resolve, 3_000)) }],
    ["never comes", "late", { addModule: () => new Promise(() => undefined) }],
    ["is refused", "failed", { addModule: async () => Promise.reject(new Error("blocked")) }],
  ])("a module that %s is waited for a second at most and never taken up later: the old node is read to the end, in a context nothing loads into", async (_what, read, opts) => {
    const b = browser(opts);
    const { audio, frames, reports } = await capture();
    await b.pass(1_072);
    expect(frames.length).toBeGreaterThan(0); // at the latest a frame after that second
    await b.pass(2_496);
    await b.block(256);
    await b.pass(2_560);
    audio.stopCapture();
    const lost = gaps(numbers(frames));
    expect(lost).toHaveLength(1);
    expect(lost[0]).toBeGreaterThan(200 * MS);
    expect(reports[0].read).toBe(read);
    expect(reports[0].startLostMs).toBeLessThanOrEqual(1_008);
    expect(Math.abs(reports[0].lostMs - reports[0].startLostMs - lost[0] / MS)).toBeLessThanOrEqual(1);
    expect(Math.abs(reports[0].behindMs - reports[0].lostMs)).toBeLessThan(64);
    expect(b.contexts.map((c) => c.state)).toEqual(["closed", "closed"]);
    expect(b.contexts[1].audioWorklet!.addModule).not.toHaveBeenCalled();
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
    expect(reports[0].read).toBe("worklet");
  });

  it("sound that stops together with its clock shows against the time of day", async () => {
    const b = browser();
    const { audio, reports } = await capture();
    await b.pass(320);
    await b.stall(300);
    await b.pass(1_280);
    audio.stopCapture();
    expect(reports[0].lostMs).toBe(0);
    expect(reports[0].behindMs).toBeGreaterThanOrEqual(300 - QUANTUM / MS); // the pretend audio runs one step ahead
    expect(reports[0].behindMs).toBeLessThan(364);
  });

  it("time that passes before the first sample counts as lost", async () => {
    const b = browser();
    const reports: MicReport[] = [];
    const audio = createBrowserAudio((r) => reports.push(r));
    slowToRun(500);
    void audio.startCapture(() => undefined);
    await b.pass(500);
    await b.pass(320);
    audio.stopCapture();
    expect(reports[0].startLostMs).toBeGreaterThanOrEqual(490);
    expect(reports[0].lostMs).toBe(reports[0].startLostMs);
  });

  it("a second call right after the first has the worklet again, and gets nothing of the first", async () => {
    const b = browser();
    const one = await capture();
    await b.pass(320);
    one.audio.stopCapture();
    const before = one.frames.length;
    prepareMicrophone(); // the pointer is still on the mic button
    const two = await capture();
    await b.pass(640);
    two.audio.stopCapture();
    expect(one.frames).toHaveLength(before);
    expect(one.reports).toHaveLength(1);
    expect(b.contexts.map((c) => c.state)).toEqual(["closed", "closed", "suspended"]); // the last one is the next call's
    expect(gaps(numbers(two.frames))).toEqual([]);
    expect(two.reports[0]).toMatchObject({ lostMs: 0, read: "worklet" });
  });

  it("a call hung up before the microphone runs reads nothing", async () => {
    const b = browser();
    slowToRun(200);
    const { audio, frames, started } = await capture();
    audio.stopCapture();
    await b.pass(520);
    await started;
    expect(frames).toEqual([]);
    expect(b.tracks[0].stop).toHaveBeenCalled();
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
    ["the worklet, by a clock that lags", { lagging: true }],
    ["the old node", { worklets: false }],
    ["the old node, by a clock that lags", { worklets: false, lagging: true }],
  ])("nothing said while muted is sent, whatever frame it is in: %s", async (_what, opts) => {
    const b = browser(opts);
    const { session, sent } = await call();
    let now = 0;
    const speak = async (ms: number) => {
      await b.pass(ms);
      now += ms;
    };
    await speak(1_200);
    /** When it was muted and unmuted, in samples: at many places in a frame. */
    const muted: Array<[number, number]> = [];
    for (let i = 0; i < 24; i++) {
      const from = now * MS;
      session.setMuted(true);
      await speak(104 + 8 * (i % 5));
      if (i % 2) {
        await b.block(104); // what was said while muted is still on its way
        now += 104;
      }
      session.setMuted(false);
      muted.push([from, now * MS]);
      await speak(304 + 8 * (i % 3));
    }
    session.stop();
    let at = 0; // the numbers start again, the time does not
    const loud = sent().flatMap((pcm) => [...new Int16Array(pcm)]).filter((v) => v !== 0).map((v) => (at += (v - 1 - (at % NUMBERS) + NUMBERS) % NUMBERS));
    for (const [from, to] of muted) {
      expect(loud.filter((n) => n >= from && n < to), `said while muted from ${from} to ${to}`).toEqual([]);
      // Back within two frames of unmuting, and what the clock may lag.
      expect(loud.find((n) => n >= to)! - to).toBeLessThanOrEqual(2 * OLD_FRAME + 6 * QUANTUM + 32 * MS);
    }
  });
});
