// Copyright (c) 2026 Reliant Labs

/**
 * Reads the microphone's samples without losing any, where the browser can.
 *
 * An AudioWorklet (micProcessor.ts) reads them on the audio thread. The old
 * ScriptProcessorNode reads them on the page's own thread, and the browser
 * drops, or hands over twice, what comes while the page is busy: opening the
 * call's chat alone cost 100 to 400 ms of speech.
 *
 * READY BEFORE THE MIC, OR NOT USED. A worklet module belongs to one
 * AudioContext, so the context of the next recording is made ahead, suspended,
 * and the module loaded into it: once the page is idle (fetchMicrophone), or
 * when someone reaches for the button (prepareMicrophone). That asks for no
 * permission and opens nothing. An open mic waits for a module that is still
 * loading, a second at most, and does not say it records before it does; the
 * old node would lose far more, all through the recording. The module is never
 * taken up later: loading one into a running context can stop its
 * sound (4 of 60 times in Chrome for 128 to 368 ms, in WebKit always for
 * longer). Such a recording reads the old node, in a context of its own.
 *
 * ONLY IN CHROMIUM (Chrome, Edge, the desktop app). A context made before the
 * mic opens is not tried on an iPhone, where opening one sets the sound up anew.
 */

import type { MicSamples } from "./micProcessor";
import micProcessorUrl from "./micProcessor.ts?worker&url";
import { INPUT_SAMPLE_RATE } from "./voiceProtocol";

/** How a call's microphone went: never what was said. */
export type MicReport = {
  /** How long it was open, in ms. */
  ms: number;
  /** What of that was never handed on, by the count of samples. */
  lostMs: number;
  /** The part of it before the first sample. */
  startLostMs: number;
  /** How far the sound was behind the time of day at the end: also what was lost while the count itself stood still. */
  behindMs: number;
  /** "worklet", or why the old node was read: its module was "late", "failed", or the browser is "unsupported". */
  read: "worklet" | "late" | "failed" | "unsupported";
};

interface Prepared {
  ctx: AudioContext;
  /** The module: loaded, or not to be had. Null while it loads. */
  loaded: boolean | null;
  settled: Promise<void>;
}

/** The old node's frame, in samples. */
const FRAME = 1024;
/** The old node's clock counts from 1 to this and starts again after 65 s: whole numbers a 32-bit float holds. */
const CLOCK = 2 ** 20;
/** About a second. Of so many frames the least late one counts: any may come late because the page is busy. */
const LAST_FRAMES = 16;
/** What the audio clock may be behind even at its best. So much after unmuting is still silence, rather than anything said before. */
const CLOCK_BEHIND_MS = 32;
/** How long an open mic waits for a module that is still loading: 0.1 s as a rule, 0.9 s at worst on four busy cores. */
const WORKLET_WITHIN_MS = 1_000;
/** A page that is never idle gets the next microphone ready after this long all the same. */
const IDLE_WITHIN_MS = 5_000;

const msOf = (samples: number) => (samples / INPUT_SAMPLE_RATE) * 1000;
const newContext = () => new AudioContext({ sampleRate: INPUT_SAMPLE_RATE });
const close = (ctx: AudioContext) => void ctx.close().catch(() => undefined);
const hasWorklet = () => typeof AudioWorkletNode !== "undefined" && "userAgentData" in navigator;

/** The next call's. */
let next: Prepared | null = null;
/** It is to be made ready once the page is idle. */
let waiting = false;

/** Gets the next recording's microphone ready once the page is idle: for a page that offers one. */
export function fetchMicrophone(): void {
  if (!hasWorklet() || waiting) return;
  waiting = true;
  requestIdleCallback(
    () => {
      waiting = false;
      prepareMicrophone();
    },
    { timeout: IDLE_WITHIN_MS },
  );
}

/** Gets the next recording's microphone ready now, short of opening it: for someone about to speak. */
export function prepareMicrophone(): void {
  if (!hasWorklet() || (next && next.loaded !== false)) return;
  if (next) close(next.ctx);
  const ctx = newContext();
  // Made after a tap, it would start by itself and keep the sound device busy.
  void ctx.suspend().catch(() => undefined);
  const mic: Prepared = { ctx, loaded: null, settled: Promise.resolve() };
  mic.settled = ctx.audioWorklet.addModule(micProcessorUrl).then(
    () => void (mic.loaded = true),
    () => void (mic.loaded = false),
  );
  next = mic;
}

/** The context to read the mic in, running: the prepared one, or a new one that no module is loading into. */
async function takeContext(): Promise<{ ctx: AudioContext; read: MicReport["read"] }> {
  const mic = next;
  next = null;
  if (mic) {
    const running = mic.ctx.resume();
    if (mic.loaded === null) await Promise.race([mic.settled, new Promise((resolve) => setTimeout(resolve, WORKLET_WITHIN_MS))]);
    if (mic.loaded) {
      await running;
      return { ctx: mic.ctx, read: "worklet" };
    }
    void running.catch(() => undefined);
    close(mic.ctx);
  }
  const ctx = newContext();
  await ctx.resume();
  return { ctx, read: !hasWorklet() ? "unsupported" : mic?.loaded === false ? "failed" : "late" };
}

/** Tests: forget the prepared one. */
export function resetMicrophoneForTests(): void {
  next = null;
  waiting = false;
}

/** The parts of an old node's frame that were read in one go, by the clock: a busy page can leave it half written over. */
function unbroken(mic: Float32Array, clock: Float32Array): Array<{ samples: Float32Array; clock: number }> {
  const parts: Array<{ samples: Float32Array; clock: number }> = [];
  let from = 0;
  for (let i = 1; i <= mic.length; i++) {
    if (i < mic.length && clock[i] === clock[i - 1] + 1) continue;
    if (clock[from] > 0) parts.push({ samples: mic.subarray(from, i), clock: clock[from] }); // 0: it was not running yet
    from = i;
  }
  return parts;
}

/**
 * Reads `stream`, which has just been opened. `onSamples` gets each stretch of
 * it once, in order, with the performance.now() of its last sample, which may
 * be a little too early (CLOCK_BEHIND_MS). `stop` says how it went.
 */
export function openMicrophone(stream: MediaStream, onSamples: (samples: Float32Array, at: number) => void): { started: Promise<void>; stop(): MicReport } {
  const opened = performance.now();
  let read: MicReport["read"] = hasWorklet() ? "late" : "unsupported";
  let stopped = false;
  let release = () => {};

  let first: number | null = null;
  let startLostMs = 0;
  /** The sample count up to which the mic was handed on. */
  let heard = 0;
  let lost = 0;
  let behind: number[] = [];
  /** The context's sample count when that count was 0. */
  let origin = 0;

  let ahead: number[] = [];
  /**
   * performance.now() of the sample `count`, rather too early than too late.
   * The context's clock is behind by a while that varies, and a sample taken
   * for later than it was could be one that was said while muted: so it is
   * placed by the reading that was least behind.
   */
  function timeOf(ctx: AudioContext, count: number): number {
    ahead = [...ahead, performance.now() - ctx.currentTime * 1000].slice(-LAST_FRAMES);
    return Math.min(...ahead) + msOf(count + origin);
  }

  function handOn(ctx: AudioContext, samples: Float32Array, start: number): void {
    if (first === null) {
      first = heard = start;
      startLostMs = Math.max(0, timeOf(ctx, start) - opened);
    }
    const fresh = samples.subarray(Math.max(0, heard - start));
    if (fresh.length === 0) return;
    lost += Math.max(0, start - heard);
    heard = start + samples.length;
    behind = [...behind, performance.now() - opened - msOf(heard - first - lost)].slice(-LAST_FRAMES);
    onSamples(fresh, timeOf(ctx, heard) - CLOCK_BEHIND_MS);
  }

  /** Reads `source` with `node`. It only runs with a destination; it writes silence there, so nothing is heard. */
  function connect(ctx: AudioContext, source: AudioNode, node: AudioNode): void {
    source.connect(node);
    node.connect(ctx.destination);
    release = () => {
      source.disconnect();
      node.disconnect();
      close(ctx);
    };
  }

  function readWorklet(ctx: AudioContext, source: AudioNode): void {
    const node = new AudioWorkletNode(ctx, "reliant-mic", { channelCount: 1, channelCountMode: "explicit" });
    node.port.onmessage = ({ data }: MessageEvent<MicSamples>) => {
      if (!stopped) handOn(ctx, data.samples, data.end - data.samples.length);
    };
    connect(ctx, source, node);
  }

  /** A clock runs beside the mic, a second channel that counts samples: it says which ones a frame holds. */
  function readOldNode(ctx: AudioContext, source: AudioNode): void {
    const input = ctx.createChannelMerger(2);
    source.connect(input, 0, 0);
    const clock = ctx.createBufferSource();
    clock.buffer = ctx.createBuffer(1, CLOCK, INPUT_SAMPLE_RATE);
    const counts = clock.buffer.getChannelData(0);
    for (let i = 0; i < CLOCK; i++) counts[i] = i + 1;
    clock.loop = true;
    clock.connect(input, 0, 1);
    // A little too low, so a sample counts as earlier than it was: said while muted, never the other way round.
    origin = Math.floor(ctx.currentTime * INPUT_SAMPLE_RATE);
    clock.start();

    /** The highest count so far, by which the next reading is taken past the clock's restarts. */
    let latest = 0;
    const countOf = (reading: number): number => {
      const ahead = (((reading - 1 - latest) % CLOCK) + CLOCK) % CLOCK;
      const count = latest + (ahead < CLOCK / 2 ? ahead : ahead - CLOCK);
      latest = Math.max(latest, count);
      return count;
    };
    const node = ctx.createScriptProcessor(FRAME, 2, 1);
    node.onaudioprocess = ({ inputBuffer }) => {
      if (stopped) return;
      unbroken(inputBuffer.getChannelData(0), inputBuffer.getChannelData(1))
        .map((part) => ({ samples: part.samples, start: countOf(part.clock) }))
        .sort((a, b) => a.start - b.start)
        .forEach((part) => handOn(ctx, part.samples, part.start));
    };
    connect(ctx, input, node);
  }

  async function start(): Promise<void> {
    const { ctx, ...taken } = await takeContext();
    if (stopped) return close(ctx);
    read = taken.read;
    const source = ctx.createMediaStreamSource(stream);
    if (read === "worklet") readWorklet(ctx, source);
    else readOldNode(ctx, source);
  }

  return {
    started: start(),
    stop() {
      stopped = true;
      release();
      fetchMicrophone(); // the next recording's
      const open = performance.now() - opened;
      if (first === null) startLostMs = open; // it never gave a sample
      return {
        ms: Math.round(open),
        lostMs: Math.round(startLostMs + msOf(lost)),
        startLostMs: Math.round(startLostMs),
        behindMs: Math.round(first === null ? open : Math.max(0, Math.min(...behind))),
        read,
      };
    },
  };
}
