// Copyright (c) 2026 Reliant Labs

/**
 * Fakes for the voice call's outside world: the control-plane socket (the
 * test plays the server's side of the protocol) and the browser's audio.
 */

import { vi } from "vitest";
import type { AudioIO, MicFrame } from "../audio";
import type { SocketLike } from "../voiceSession";

export class FakeSocket implements SocketLike {
  binaryType = "blob";
  readyState = 1;
  sent: Array<string | ArrayBuffer> = [];
  closed: { code?: number; reason?: string } | null = null;
  onopen: SocketLike["onopen"] = null;
  onmessage: SocketLike["onmessage"] = null;
  onclose: SocketLike["onclose"] = null;
  onerror: SocketLike["onerror"] = null;
  url: string;
  protocols: string[];
  constructor(url: string, protocols: string[]) {
    this.url = url;
    this.protocols = protocols;
  }
  send(data: string | ArrayBuffer) {
    this.sent.push(data);
  }
  close(code?: number, reason?: string) {
    this.readyState = 3;
    this.closed = { code, reason };
  }
  /** The server sends a JSON event. */
  server(msg: Record<string, unknown>) {
    this.onmessage?.({ data: JSON.stringify(msg) });
  }
  /** The server sends agent audio. */
  audio(bytes: number) {
    this.onmessage?.({ data: new ArrayBuffer(bytes) });
  }
  /** The server closes the socket. */
  serverClose(code: number, reason = "") {
    this.readyState = 3;
    this.onclose?.({ code, reason });
  }
  json(): Array<Record<string, unknown>> {
    return this.sent.filter((d): d is string => typeof d === "string").map((d) => JSON.parse(d) as Record<string, unknown>);
  }
  pcmFrames(): number {
    return this.sent.filter((d) => d instanceof ArrayBuffer).length;
  }
}

export class FakeAudio implements AudioIO {
  clock: { now: number };
  onFrame: ((f: MicFrame) => void) | null = null;
  queuedUntil = 0;
  interrupts = 0;
  /** Set to make startCapture fail as getUserMedia does. */
  refuse: Error | null = null;
  constructor(clock: { now: number }) {
    this.clock = clock;
  }
  async startCapture(onFrame: (f: MicFrame) => void) {
    if (this.refuse) throw this.refuse;
    this.onFrame = onFrame;
  }
  stopCapture() {
    this.onFrame = null;
  }
  /** 48 bytes = 1 ms at 24 kHz linear16. Starts 20 ms after arrival (jitter buffer). */
  chunkMs(pcm: ArrayBuffer) {
    return pcm.byteLength / 48;
  }
  play(pcm: ArrayBuffer) {
    const start = Math.max(this.clock.now + 20, this.queuedUntil);
    this.queuedUntil = start + this.chunkMs(pcm);
    return start;
  }
  playingUntil() {
    return this.queuedUntil;
  }
  interrupt() {
    this.interrupts++;
    this.queuedUntil = this.clock.now;
  }
  cue?: () => void;
  close() {}
  mic(at: number) {
    this.onFrame?.({ pcm: new ArrayBuffer(640), rms: 0.3, at });
  }
}

/** getUserMedia's refusal. */
export function deniedError(): Error {
  return Object.assign(new Error("Permission denied"), { name: "NotAllowedError" });
}

export async function flush() {
  for (let i = 0; i < 8; i++) await Promise.resolve();
}

export function socketFactory() {
  const sockets: FakeSocket[] = [];
  const create = vi.fn((url: string, protocols: string[]) => {
    const s = new FakeSocket(url, protocols);
    sockets.push(s);
    return s;
  });
  return { sockets, create };
}

export const SESSION_EVENT = {
  type: "session",
  session_id: "s1",
  think_model: "claude-haiku-4-5",
  think_tag: "fast",
  stt_model: "flux-general-en",
  tts_model: "aura-2-thalia-en",
  max_session_seconds: 1800,
  input_sample_rate: 16000,
  output_sample_rate: 24000,
};
