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
 * ScriptProcessorNode rather than an AudioWorklet: deprecated, but it needs no
 * module or blob URL (the CSP allows neither for worklets today), and a
 * 1024-sample buffer (64 ms) is well inside the turn latency. Moving to a
 * worklet is a known follow-up (dev-docs/design/assistant/voice.md).
 *
 * Playback: each linear16 chunk is scheduled back to back on a 24 kHz
 * AudioContext; `play` returns when (on the performance.now() clock) the chunk
 * starts sounding, `interrupt` drops everything queued at once (barge-in).
 */

import { INPUT_SAMPLE_RATE, OUTPUT_SAMPLE_RATE } from "./voiceProtocol";

export interface MicFrame {
  pcm: ArrayBuffer;
  /** Root-mean-square level, 0..1. */
  rms: number;
  /** performance.now() of the frame's last sample. */
  at: number;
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

export function createBrowserAudio(): AudioIO {
  let micCtx: AudioContext | null = null;
  let stream: MediaStream | null = null;
  let processor: ScriptProcessorNode | null = null;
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
      stream = await navigator.mediaDevices.getUserMedia({
        audio: { echoCancellation: true, noiseSuppression: true, autoGainControl: true, channelCount: 1 },
      });
      micCtx = new AudioContext({ sampleRate: INPUT_SAMPLE_RATE });
      await micCtx.resume();
      const source = micCtx.createMediaStreamSource(stream);
      processor = micCtx.createScriptProcessor(1024, 1, 1);
      processor.onaudioprocess = (e) => {
        const { pcm, rms } = floatToLinear16(e.inputBuffer.getChannelData(0));
        onFrame({ pcm, rms, at: performance.now() });
      };
      source.connect(processor);
      // A ScriptProcessor only runs while connected to a destination; it
      // writes silence, so nothing is heard.
      processor.connect(micCtx.destination);
      // Unlock the output context while the click that started the call
      // still counts as a user gesture.
      ensureOut();
    },
    stopCapture() {
      processor?.disconnect();
      processor = null;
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
