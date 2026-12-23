// Copyright (c) 2026 Reliant Labs

/**
 * Microphone capture and agent-audio playback in the browser, behind the
 * AudioIO seam voiceSession.ts drives (so the session is tested without Web
 * Audio).
 *
 * Capture: getUserMedia with the browser's echo cancellation, noise
 * suppression and gain control on (barge-in depends on AEC: without it the
 * agent hears itself and interrupts itself), resampled by a 16 kHz
 * AudioContext and converted to linear16. Each frame also carries its RMS
 * level and the time its last sample was captured.
 *
 * The samples are read on the browser's audio thread (micProcessor.ts), in
 * frames of 64 ms. A ScriptProcessorNode reads them on the page's own thread,
 * and the browser drops what comes while the page is busy: opening the call's
 * chat alone cost 100 to 400 ms of speech. It is the fallback where the
 * worklet cannot be loaded. What was lost is counted either way (MicReport).
 *
 * Playback: each linear16 chunk is scheduled back to back on a 24 kHz
 * AudioContext; `play` returns when (on the performance.now() clock) the chunk
 * starts sounding, `interrupt` drops everything queued at once (barge-in).
 */

import type { MicSamples } from "./micProcessor";
import micProcessorUrl from "./micProcessor.ts?worker&url";
import { INPUT_SAMPLE_RATE, OUTPUT_SAMPLE_RATE } from "./voiceProtocol";

export interface MicFrame {
  pcm: ArrayBuffer;
  /** Root-mean-square level, 0..1. */
  rms: number;
  /** performance.now() of the frame's last sample. It may arrive later, when the page was busy. */
  at: number;
}

/** How a call's microphone went: never what was said. */
export interface MicReport {
  /** How long it was read, in ms. */
  ms: number;
  /** What the browser dropped of that, by its own clock. */
  lostMs: number;
  /** Read on the audio thread, not the page's. */
  worklet: boolean;
}

export interface AudioIO {
  startCapture(onFrame: (frame: MicFrame) => void): Promise<void>;
  stopCapture(): void;
  /** Queue a linear16 chunk; returns the performance.now() time it starts sounding. */
  play(pcm: ArrayBuffer): number;
  /** Duration in ms of a linear16 chunk at the output rate. */
  chunkMs(pcm: ArrayBuffer): number;
  /** performance.now() time the queued audio runs out (≤ now when silent). */
  playingUntil(): number;
  /** Stop playback and drop everything queued. */
  interrupt(): void;
  /** A short, soft sound: the call is listening. */
  cue?(): void;
  close(): void;
}

/**
 * Why the microphone could not be opened:
 *   denied       the person (or a policy) refused the permission
 *   missing      there is no input device
 *   unavailable  anything else (an insecure origin, a device in use)
 */
export type MicProblem = "denied" | "missing" | "unavailable";

/** Classifies a getUserMedia failure. */
export function micProblemOf(err: unknown): MicProblem {
  const name = (err as { name?: unknown } | null)?.name;
  if (name === "NotAllowedError" || name === "PermissionDeniedError" || name === "SecurityError") return "denied";
  if (name === "NotFoundError" || name === "DevicesNotFoundError" || name === "OverconstrainedError") return "missing";
  return "unavailable";
}

export function floatToLinear16(input: Float32Array): { pcm: ArrayBuffer; rms: number } {
  const out = new Int16Array(input.length);
  let sum = 0;
  for (let i = 0; i < input.length; i++) {
    const s = Math.max(-1, Math.min(1, input[i]));
    sum += s * s;
    out[i] = s < 0 ? s * 0x8000 : s * 0x7fff;
  }
  return { pcm: out.buffer, rms: input.length ? Math.sqrt(sum / input.length) : 0 };
}

/** A worklet not loaded by then is not waited for: what is said meanwhile would be lost. */
const WORKLET_WITHIN_MS = 1_000;
const FRAME = 1024;

/** The node that reads the mic on the audio thread, or null where that cannot be had. */
async function micWorklet(ctx: AudioContext): Promise<AudioWorkletNode | null> {
  if (!ctx.audioWorklet) return null; // an old browser
  const late = new Promise<false>((resolve) => setTimeout(() => resolve(false), WORKLET_WITHIN_MS));
  try {
    const loaded = ctx.audioWorklet.addModule(micProcessorUrl).then(() => true);
    return (await Promise.race([loaded, late])) ? new AudioWorkletNode(ctx, "reliant-mic", { channelCount: 1, channelCountMode: "explicit" }) : null;
  } catch {
    return null;
  }
}

/** `onMicDone` is told how the microphone went, once per capture. */
export function createBrowserAudio(onMicDone?: (report: MicReport) => void): AudioIO {
  let micCtx: AudioContext | null = null;
  let stream: MediaStream | null = null;
  /** Undoes the node that reads the mic. */
  let stopReading: (() => void) | null = null;
  let outCtx: AudioContext | null = null;
  let gain: GainNode | null = null;
  let nextStart = 0; // in outCtx.currentTime seconds
  let sources: AudioBufferSourceNode[] = [];

  function ensureOut(): AudioContext {
    if (!outCtx || outCtx.state === "closed") {
      outCtx = new AudioContext({ sampleRate: OUTPUT_SAMPLE_RATE });
      gain = outCtx.createGain();
      gain.connect(outCtx.destination);
      nextStart = 0;
    }
    if (outCtx.state === "suspended") void outCtx.resume();
    return outCtx;
  }

  /** performance.now() of an outCtx time. */
  function toWall(ctx: AudioContext, t: number): number {
    return performance.now() + (t - ctx.currentTime) * 1000;
  }

  return {
    async startCapture(onFrame) {
      if (!navigator.mediaDevices?.getUserMedia) {
        // An insecure origin has no mediaDevices at all.
        throw Object.assign(new Error("This page cannot use a microphone (it is not served over HTTPS)."), { name: "NotSupportedError" });
      }
      // Into the browser's cache while the mic is opened, so that loading it below takes no time.
      if (typeof AudioWorkletNode !== "undefined") void fetch(micProcessorUrl).catch(() => undefined);
      stream = await navigator.mediaDevices.getUserMedia({
        audio: { echoCancellation: true, noiseSuppression: true, autoGainControl: true, channelCount: 1 },
      });
      const ctx = new AudioContext({ sampleRate: INPUT_SAMPLE_RATE });
      micCtx = ctx;
      await ctx.resume();
      const worklet = await micWorklet(ctx);
      if (micCtx !== ctx) return; // stopped meanwhile

      const report: MicReport = { ms: 0, lostMs: 0, worklet: worklet !== null };
      const frameMs = (FRAME / INPUT_SAMPLE_RATE) * 1000;
      let last: number | null = null;
      /** `end`: the context's time at the frame's end, in ms. It runs on through what the browser drops. */
      const onSamples = (samples: Float32Array, end: number, at: number) => {
        const passed = last === null ? frameMs : end - last;
        last = end;
        report.ms += passed;
        report.lostMs += Math.max(0, passed - frameMs);
        onFrame({ ...floatToLinear16(samples), at });
      };
      const source = ctx.createMediaStreamSource(stream);
      let node: AudioNode;
      if (worklet) {
        node = worklet;
        worklet.port.onmessage = ({ data }: MessageEvent<MicSamples>) => {
          const end = (data.end / INPUT_SAMPLE_RATE) * 1000;
          onSamples(data.samples, end, performance.now() - Math.max(0, ctx.currentTime * 1000 - end));
        };
      } else {
        const processor = ctx.createScriptProcessor(FRAME, 1, 1);
        node = processor;
        processor.onaudioprocess = (e) => onSamples(e.inputBuffer.getChannelData(0), e.playbackTime * 1000, performance.now());
      }
      stopReading = () => {
        source.disconnect();
        node.disconnect();
        if (worklet) worklet.port.onmessage = null;
        onMicDone?.({ ...report, ms: Math.round(report.ms), lostMs: Math.round(report.lostMs) });
      };
      source.connect(node);
      // It only runs while connected to a destination; it writes silence, so nothing is heard.
      node.connect(ctx.destination);
      // Unlock the output context while the click that started the call
      // still counts as a user gesture.
      ensureOut();
    },
    stopCapture() {
      stopReading?.();
      stopReading = null;
      stream?.getTracks().forEach((t) => t.stop());
      stream = null;
      void micCtx?.close().catch(() => undefined);
      micCtx = null;
    },
    play(pcm) {
      const ctx = ensureOut();
      const ints = new Int16Array(pcm);
      const floats = new Float32Array(ints.length);
      for (let i = 0; i < ints.length; i++) floats[i] = ints[i] / (ints[i] < 0 ? 0x8000 : 0x7fff);
      const buf = ctx.createBuffer(1, floats.length, OUTPUT_SAMPLE_RATE);
      buf.copyToChannel(floats, 0);
      const src = ctx.createBufferSource();
      src.buffer = buf;
      src.connect(gain!);
      const start = Math.max(ctx.currentTime, nextStart);
      src.start(start);
      nextStart = start + buf.duration;
      sources.push(src);
      src.onended = () => {
        sources = sources.filter((s) => s !== src);
      };
      return toWall(ctx, start);
    },
    chunkMs(pcm) {
      return (pcm.byteLength / 2 / OUTPUT_SAMPLE_RATE) * 1000;
    },
    playingUntil() {
      if (!outCtx || outCtx.state === "closed") return 0;
      return toWall(outCtx, nextStart);
    },
    interrupt() {
      for (const s of sources) {
        try {
          s.stop();
        } catch {
          // already stopped
        }
      }
      sources = [];
      if (outCtx) nextStart = outCtx.currentTime;
    },
    cue() {
      const ctx = ensureOut();
      // Two soft rising notes, a fifth apart: about a quarter of a second.
      [587.33, 880].forEach((frequency, i) => {
        const at = ctx.currentTime + i * 0.09;
        const osc = ctx.createOscillator();
        const envelope = ctx.createGain();
        osc.frequency.value = frequency;
        envelope.gain.setValueAtTime(0.0001, at);
        envelope.gain.exponentialRampToValueAtTime(0.06, at + 0.015);
        envelope.gain.exponentialRampToValueAtTime(0.0001, at + 0.16);
        osc.connect(envelope).connect(ctx.destination);
        osc.start(at);
        osc.stop(at + 0.18);
      });
    },
    close() {
      this.stopCapture();
      void outCtx?.close().catch(() => undefined);
      outCtx = null;
    },
  };
}
