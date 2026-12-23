// Copyright (c) 2026 Reliant Labs

/**
 * Reads the microphone's samples without losing any, where the browser can.
 *
 * An AudioWorklet (micProcessor.ts) reads them on the audio thread. The old
 * ScriptProcessorNode reads them on the page's own thread, and the browser
 * drops, or hands over twice, what comes while the page is busy: opening the
 * call's chat alone cost 100 to 400 ms of speech.
 *
 * READY BEFORE THE TAP. A worklet module belongs to one AudioContext, so the
 * context of the next call is made ahead, suspended, and the module loaded
 * into it (prepareMicrophone). That asks for no permission.
 *
 * NOT READY, and the call starts with the old node at once and changes to the
 * worklet when it has loaded: waiting for it would lose the first words. A clock runs beside the mic, a second channel
 * that counts samples, so both nodes say which samples they read: each is
 * handed on once and in order, whichever read it, and what is missing is
 * counted.
 */

import type { MicSamples } from "./micProcessor";
import micProcessorUrl from "./micProcessor.ts?worker&url";
import { INPUT_SAMPLE_RATE } from "./voiceProtocol";

/** How a call's microphone went: never what was said. */
export type MicReport = {
  /** How long it was open, in ms. */
  ms: number;
  /** What of that was never handed on. */
  lostMs: number;
  /** The part of it before the first sample. */
  startLostMs: number;
  /** The worklet was reading at the end. */
  worklet: boolean;
  /** How long after it opened the worklet took over from the old node, or the end; 0 when the old node was never used. */
  fallbackMs: number;
  /** What the browser dropped while the old node was read. */
  fallbackLostMs: number;
};

interface MicContext {
  ctx: AudioContext;
  /** The worklet module: loaded, or not to be had. Null while it loads. */
  loaded: boolean | null;
  settled: Promise<boolean>;
}

/** The old node's frame, in samples. */
const FRAME = 1024;
/** The clock counts from 1 to this and starts again after 65 s: whole numbers a 32-bit float holds. */
const CLOCK = 2 ** 20;
/** How long the worklet's frames wait for the old node's last one, which a busy page may drop. */
const CHANGE_WITHIN_MS = 500;

const msOf = (samples: number) => Math.round((samples / INPUT_SAMPLE_RATE) * 1000);

function newContext(): MicContext {
  const ctx = new AudioContext({ sampleRate: INPUT_SAMPLE_RATE });
  const settled = ctx.audioWorklet ? ctx.audioWorklet.addModule(micProcessorUrl).then(() => true, () => false) : Promise.resolve(false);
  const mic: MicContext = { ctx, loaded: null, settled };
  void settled.then((loaded) => (mic.loaded = loaded));
  return mic;
}

const close = (ctx: AudioContext) => void ctx.close().catch(() => undefined);

/** The next call's. */
let next: MicContext | null = null;
let fetched = false;

function makeNext(): void {
  if (next) return;
  next = newContext();
  // Made after a tap, it would start by itself and keep the sound device busy.
  void next.ctx.suspend().catch(() => undefined);
}

/**
 * Gets the next call's microphone ready, short of opening it. Before the
 * person has touched the page only the file is fetched: a context made then
 * is a warning in the console of everyone who opens the app. Only Chromium
 * gets a context made before its microphone is open: Safari sets its sound up
 * again when one opens, and that order is not tried there.
 */
export function prepareMicrophone(): void {
  if (typeof AudioWorkletNode === "undefined") return;
  const chromium = "userAgentData" in navigator;
  if (chromium && navigator.userActivation?.hasBeenActive) return makeNext();
  if (fetched) return;
  fetched = true;
  void fetch(micProcessorUrl).catch(() => undefined);
  if (!chromium) return;
  const touched = () => {
    for (const type of ["pointerdown", "keydown"]) window.removeEventListener(type, touched, true);
    makeNext();
  };
  for (const type of ["pointerdown", "keydown"]) window.addEventListener(type, touched, true);
}

function takeContext(): MicContext {
  const mic = next;
  next = null;
  if (mic && mic.loaded !== false) return mic;
  if (mic) close(mic.ctx);
  return newContext();
}

/** Tests: forget the prepared one. */
export function resetMicrophoneForTests(): void {
  next = null;
  fetched = false;
}

interface Samples {
  samples: Float32Array;
  /** The clock's count at the first of them. */
  start: number;
}

/** The parts of an old node's frame that were read in one go, by their time: a busy page can leave it half written over. */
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
 * it once, in order, with the performance.now() of its last sample. `stop`
 * says how it went.
 */
export function openMicrophone(stream: MediaStream, onSamples: (samples: Float32Array, at: number) => void): { started: Promise<void>; stop(): MicReport } {
  const opened = performance.now();
  const mic = takeContext();
  const { ctx } = mic;
  let stopped = false;
  let input: ChannelMergerNode | null = null;
  const undo: Array<() => void> = [];

  let first: number | null = null;
  let startLostMs = 0;
  /** The count up to which the mic was handed on. */
  let heard = 0;
  let lost = 0;
  /** The clock's highest count so far, by which the next reading is taken past its restarts. */
  let latest = 0;
  /**
   * The context's sample count when the clock's was 0. Until the worklet says
   * it exactly this is a little too low, so a sample counts as earlier than it
   * was: said while muted, never the other way round.
   */
  let origin = 0;

  /** performance.now() of the sample `count`. */
  const timeOf = (count: number) => performance.now() - Math.max(0, ctx.currentTime - (count + origin) / INPUT_SAMPLE_RATE) * 1000;

  function countOf(clock: number): number {
    const ahead = (((clock - 1 - latest) % CLOCK) + CLOCK) % CLOCK;
    const count = latest + (ahead < CLOCK / 2 ? ahead : ahead - CLOCK);
    latest = Math.max(latest, count);
    return count;
  }

  function handOn({ samples, start }: Samples): void {
    if (first === null) {
      first = heard = start;
      startLostMs = Math.max(0, timeOf(start) - opened);
    }
    const fresh = samples.subarray(Math.max(0, heard - start));
    if (fresh.length === 0) return;
    lost += Math.max(0, start - heard);
    heard = start + samples.length;
    onSamples(fresh, timeOf(heard));
  }

  /** Connects a node that reads the mic. It only runs with a destination; it writes silence there, so nothing is heard. */
  function connect(node: AudioNode): () => void {
    input!.connect(node);
    node.connect(ctx.destination);
    return () => {
      input!.disconnect(node);
      node.disconnect();
    };
  }

  /** The worklet's frames, until all the old node read before them has come. Null when it reads alone. */
  let waiting: Samples[] | null = null;
  let fallback = { samples: 0, lost: 0 };
  let worklet = false;

  function readWorklet(): void {
    const node = new AudioWorkletNode(ctx, "reliant-mic", { channelCount: 2, channelCountMode: "explicit", channelInterpretation: "discrete" });
    node.port.onmessage = ({ data }: MessageEvent<MicSamples>) => {
      const frame = { samples: data.samples, start: countOf(data.clock) };
      origin = data.end - (frame.start + frame.samples.length);
      if (!waiting) return handOn(frame);
      if (waiting.push(frame) === 1) setTimeout(change, CHANGE_WITHIN_MS);
    };
    const disconnect = connect(node);
    undo.push(() => {
      node.port.onmessage = null;
      disconnect();
    });
  }

  let stopOldNode: (() => void) | null = null;

  function readOldNode(): void {
    waiting = [];
    const node = ctx.createScriptProcessor(FRAME, 2, 1);
    node.onaudioprocess = ({ inputBuffer }) => {
      const parts = unbroken(inputBuffer.getChannelData(0), inputBuffer.getChannelData(1)).map(({ samples, clock }) => ({ samples, start: countOf(clock) }));
      for (const part of parts.sort((a, b) => a.start - b.start)) {
        const from = waiting?.[0]?.start ?? Infinity;
        if (part.start < from) handOn(part);
        if (part.start + part.samples.length >= from) return change();
      }
    };
    const disconnect = connect(node);
    stopOldNode = () => {
      node.onaudioprocess = null;
      disconnect();
    };
    undo.push(() => stopOldNode?.());
  }

  /** From the old node to the worklet, at the sample where the worklet began. */
  function change(): void {
    if (stopped || !waiting) return;
    const frames = waiting;
    waiting = null;
    stopOldNode?.();
    stopOldNode = null;
    worklet = true;
    handOn(frames[0]);
    fallback = { samples: frames[0].start - first!, lost };
    frames.slice(1).forEach(handOn);
  }

  async function start(): Promise<void> {
    await ctx.resume();
    if (stopped) return;
    input = ctx.createChannelMerger(2);
    ctx.createMediaStreamSource(stream).connect(input, 0, 0);
    const clock = ctx.createBufferSource();
    clock.buffer = ctx.createBuffer(1, CLOCK, INPUT_SAMPLE_RATE);
    const count = clock.buffer.getChannelData(0);
    for (let i = 0; i < CLOCK; i++) count[i] = i + 1;
    clock.loop = true;
    clock.connect(input, 0, 1);
    origin = Math.floor(ctx.currentTime * INPUT_SAMPLE_RATE);
    clock.start();
    worklet = mic.loaded === true;
    if (worklet) return readWorklet();
    readOldNode();
    void mic.settled.then((loaded) => {
      if (loaded && !stopped) readWorklet();
    });
  }

  return {
    started: start(),
    stop() {
      stopped = true;
      undo.forEach((f) => f());
      close(ctx);
      if (first === null) startLostMs = performance.now() - opened; // it never gave a sample
      const start = Math.round(startLostMs);
      const read = { samples: heard - (first ?? heard), lost };
      const old = worklet ? fallback : read;
      return {
        ms: start + msOf(read.samples),
        lostMs: start + msOf(read.lost),
        startLostMs: start,
        worklet,
        fallbackMs: old.samples > 0 ? start + msOf(old.samples) : 0,
        fallbackLostMs: msOf(old.lost),
      };
    },
  };
}
