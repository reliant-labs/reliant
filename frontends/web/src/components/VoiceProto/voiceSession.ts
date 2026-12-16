// Copyright (c) 2026 Reliant Labs

/**
 * DEV-ONLY voice front-agent prototype: one call, framework-free, over
 * control-plane's voice session (voiceProtocol.ts). The server runs the
 * pipeline and the turn logic; this side:
 *
 *   audio        mic frames up as they are captured; agent audio played as
 *                it arrives, attributed to the turn its audio_start named
 *   tools        tool_call → tools.run (the app's own Connect clients) →
 *                tool_result
 *   barge-in     barge_in → playback dropped at once, and the server told how
 *                much of the turn was actually played (it turns that into
 *                the heard text: turn_cut)
 *   narration    narrate(text) → the server speaks it when nobody is talking
 *   latency      per reply: the server's end of turn → its first audio byte
 *                sent (the latency event), and the end-of-turn event's arrival
 *                here → that audio actually playing
 *
 * Everything outside is injected (socket factory, AudioIO, tool runner,
 * clock), so voiceSession.test.ts drives the whole flow against a fake socket.
 */

import type { AudioIO, MicFrame } from "./audio";
import { DEFAULT_TUNING, buildSettings, type AgentFunction, type ServerEvent, type ServerLatency, type TurnTuning } from "./voiceProtocol";

/** The part of a WebSocket the session uses. */
export interface SocketLike {
  binaryType: string;
  readyState: number;
  send(data: string | ArrayBuffer): void;
  close(code?: number, reason?: string): void;
  onopen: ((ev: unknown) => void) | null;
  onmessage: ((ev: { data: unknown }) => void) | null;
  onclose: ((ev: { code?: number; reason?: string }) => void) | null;
  onerror: ((ev: unknown) => void) | null;
}

export type SocketFactory = (url: string, protocols: string[]) => SocketLike;

export interface ToolRunner {
  definitions: AgentFunction[];
  run(name: string, argsJson: string): Promise<string>;
}

export interface VoiceSessionDeps {
  /** ws(s)://…/v1/voice/session (voiceSessionUrl). */
  url: string;
  /** ["bearer", <session token>], or [] for a cookie session. */
  protocols: () => Promise<string[]>;
  createSocket: SocketFactory;
  audio: AudioIO;
  tools: ToolRunner;
  prompt: string;
  tuning?: TurnTuning;
  greeting?: string;
  now?: () => number;
  onChange?: (state: VoiceState) => void;
}

export type TranscriptEntry =
  | { id: number; role: "user"; text: string }
  | { id: number; role: "agent"; text: string; turnId: number; cut: boolean; heardChars: number | null; narration: boolean };

export interface ToolLogEntry {
  id: string;
  name: string;
  args: string;
  status: "running" | "ok" | "error" | "cancelled";
  result?: string;
  startedAt: number;
  ms?: number;
}

export type TurnKind = "reply" | "followup" | "narration" | "greeting";

export interface TurnLatency {
  id: number;
  kind: TurnKind;
  userText: string;
  /** Whether the reply was started speculatively (EagerEndOfTurn). */
  eager: boolean;
  /** Server: end of turn → first TTS audio byte sent. */
  serverFirstAudioMs: number | null;
  /** Here: end-of-turn event received → first audio of the reply playing. */
  playedFirstAudioMs: number | null;
  /** Server timings (latency event). */
  server: ServerLatency;
  cut: boolean;
}

export type SessionStatus = "idle" | "connecting" | "live" | "ended" | "error";

export interface VoiceState {
  status: SessionStatus;
  /** The think model the server resolved, with its tag. */
  model: string | null;
  error: string | null;
  warnings: string[];
  transcript: TranscriptEntry[];
  partial: string;
  agentThinking: boolean;
  tools: ToolLogEntry[];
  turns: TurnLatency[];
  /** Narrations sent and not yet spoken. */
  narrationQueue: string[];
}

export function initialVoiceState(): VoiceState {
  return {
    status: "idle",
    model: null,
    error: null,
    warnings: [],
    transcript: [],
    partial: "",
    agentThinking: false,
    tools: [],
    turns: [],
    narrationQueue: [],
  };
}

export interface LatencySummary {
  count: number;
  avgMs: number | null;
  p50Ms: number | null;
  maxMs: number | null;
  avgServerMs: number | null;
}

/** Averages over replies to the user (played latency; server latency beside it). */
export function summarizeLatency(turns: TurnLatency[]): LatencySummary {
  const replies = turns.filter((t) => t.kind === "reply");
  const played = replies.filter((t) => t.playedFirstAudioMs !== null).map((t) => t.playedFirstAudioMs as number);
  const server = replies.filter((t) => t.serverFirstAudioMs !== null).map((t) => t.serverFirstAudioMs as number);
  const avg = (a: number[]) => (a.length ? a.reduce((s, x) => s + x, 0) / a.length : null);
  const sorted = [...played].sort((a, b) => a - b);
  return {
    count: played.length,
    avgMs: avg(played),
    p50Ms: sorted.length ? sorted[Math.floor((sorted.length - 1) / 2)] : null,
    maxMs: sorted.length ? sorted[sorted.length - 1] : null,
    avgServerMs: avg(server),
  };
}

const OPEN = 1;

interface AudioTurn {
  firstPlayAt: number | null;
  scheduledMs: number;
  cut: boolean;
}

export class VoiceSession {
  private readonly d: Required<Omit<VoiceSessionDeps, "greeting" | "onChange">> & Pick<VoiceSessionDeps, "greeting" | "onChange">;
  private state: VoiceState = initialVoiceState();
  private ws: SocketLike | null = null;
  private nextId = 1;
  private agentEntries = new Map<number, Extract<TranscriptEntry, { role: "agent" }>>();
  private audioTurns = new Map<number, AudioTurn>();
  private audioTurnId: number | null = null;
  private eotAt = new Map<number, number>();

  constructor(deps: VoiceSessionDeps) {
    this.d = { tuning: DEFAULT_TUNING, now: () => performance.now(), ...deps };
  }

  getState(): VoiceState {
    return this.state;
  }

  private emit(): void {
    this.state = {
      ...this.state,
      transcript: [...this.state.transcript],
      tools: [...this.state.tools],
      turns: [...this.state.turns],
      narrationQueue: [...this.state.narrationQueue],
    };
    this.d.onChange?.(this.state);
  }

  private fail(message: string): void {
    this.state.status = "error";
    this.state.error = message;
    this.teardown();
    this.emit();
  }

  // ── Lifecycle ─────────────────────────────────────────────────────────

  async start(): Promise<void> {
    if (this.state.status === "connecting" || this.state.status === "live") return;
    this.state = initialVoiceState();
    this.state.status = "connecting";
    this.emit();
    let protocols: string[];
    try {
      protocols = await this.d.protocols();
    } catch (err) {
      this.fail(`Not signed in: ${err instanceof Error ? err.message : String(err)}`);
      return;
    }
    const ws = this.d.createSocket(this.d.url, protocols);
    ws.binaryType = "arraybuffer";
    this.ws = ws;
    ws.onmessage = (ev) => this.onMessage(ev.data);
    ws.onerror = () => {
      if (this.state.status === "connecting") {
        this.fail("The voice session did not open (signed out, the session route not mounted, or platform-api down).");
      }
    };
    ws.onclose = (ev) => {
      if (this.ws !== ws) return;
      if (this.state.status === "live" || this.state.status === "connecting") {
        const wasConnecting = this.state.status === "connecting";
        this.state.status = wasConnecting ? "error" : "ended";
        if (wasConnecting && !this.state.error) this.state.error = `The voice session closed (${ev.code ?? "?"} ${ev.reason ?? ""})`;
        this.teardown();
        this.emit();
      }
    };
  }

  stop(): void {
    if (this.state.status === "idle" || this.state.status === "ended") return;
    this.state.status = "ended";
    this.teardown();
    this.emit();
  }

  private teardown(): void {
    this.d.audio.interrupt();
    this.d.audio.stopCapture();
    const ws = this.ws;
    this.ws = null;
    try {
      ws?.close(1000, "call ended");
    } catch {
      // already closed
    }
  }

  private send(msg: Record<string, unknown>): void {
    if (this.ws && this.ws.readyState === OPEN) this.ws.send(JSON.stringify(msg));
  }

  /** Exposed for tests; the AudioIO calls it for each captured frame. */
  onMicFrame(frame: MicFrame): void {
    if (this.ws?.readyState === OPEN && this.state.status === "live") this.ws.send(frame.pcm);
  }

  /** Have the agent say a status update when nobody is talking. */
  narrate(text: string): void {
    this.state.narrationQueue.push(text);
    this.send({ type: "narrate", text });
    this.emit();
  }

  // ── Server events ─────────────────────────────────────────────────────

  private onMessage(data: unknown): void {
    if (data instanceof ArrayBuffer) {
      this.onAudio(data);
      return;
    }
    if (typeof data !== "string") return;
    let ev: ServerEvent;
    try {
      ev = JSON.parse(data) as ServerEvent;
    } catch {
      return;
    }
    switch (ev.type) {
      case "session":
        this.state.model = `${ev.think_model} (tag ${ev.think_tag}) · STT ${ev.stt_model} · TTS ${ev.tts_model}`;
        this.send(buildSettings({ prompt: this.d.prompt, functions: this.d.tools.definitions, tuning: this.d.tuning, greeting: this.d.greeting }));
        this.emit();
        break;
      case "ready":
        void this.goLive();
        break;
      case "user_partial":
        this.state.partial = ev.text;
        this.emit();
        break;
      case "eager":
        this.state.agentThinking = true;
        this.emit();
        break;
      case "resumed":
        this.state.agentThinking = false;
        this.emit();
        break;
      case "user_turn":
        this.eotAt.set(ev.turn_id, this.d.now());
        this.state.partial = "";
        this.state.agentThinking = true;
        this.state.transcript.push({ id: this.nextId++, role: "user", text: ev.text });
        this.turn(ev.turn_id, "reply").userText = ev.text;
        this.turn(ev.turn_id, "reply").eager = ev.eager;
        this.emit();
        break;
      case "agent_text": {
        const kind = ev.kind as TurnKind;
        let entry = this.agentEntries.get(ev.turn_id);
        if (!entry) {
          entry = { id: this.nextId++, role: "agent", text: "", turnId: ev.turn_id, cut: false, heardChars: null, narration: kind === "narration" };
          this.agentEntries.set(ev.turn_id, entry);
          this.state.transcript.push(entry);
          if (kind === "narration") this.state.narrationQueue.shift();
        }
        entry.text += ev.text;
        this.state.agentThinking = false;
        this.emit();
        break;
      }
      case "audio_start":
        this.audioTurnId = ev.turn_id;
        if (!this.audioTurns.has(ev.turn_id)) this.audioTurns.set(ev.turn_id, { firstPlayAt: null, scheduledMs: 0, cut: false });
        this.turn(ev.turn_id, ev.kind as TurnKind);
        break;
      case "tool_call":
        this.runTool(ev.id, ev.name, ev.arguments);
        break;
      case "agent_done":
        this.state.agentThinking = false;
        this.emit();
        break;
      case "barge_in":
        this.onBargeIn(ev.turn_id);
        break;
      case "turn_cut": {
        const entry = this.agentEntries.get(ev.turn_id);
        if (entry) {
          entry.text = ev.generated;
          entry.cut = true;
          entry.heardChars = ev.heard.length;
        }
        this.turn(ev.turn_id, "reply").cut = true;
        this.emit();
        break;
      }
      case "latency": {
        const t = this.turn(ev.turn_id, ev.kind as TurnKind);
        t.kind = ev.kind as TurnKind;
        t.server = ev;
        t.serverFirstAudioMs = typeof ev.eot_to_first_audio_sent_ms === "number" ? ev.eot_to_first_audio_sent_ms : null;
        this.emit();
        break;
      }
      case "error":
        this.state.warnings = [...this.state.warnings, ev.message];
        if (this.state.status === "connecting") this.fail(ev.message);
        else this.emit();
        break;
      default:
        break;
    }
  }

  private turn(id: number, kind: TurnKind): TurnLatency {
    let t = this.state.turns.find((x) => x.id === id);
    if (!t) {
      t = { id, kind, userText: "", eager: false, serverFirstAudioMs: null, playedFirstAudioMs: null, server: {}, cut: false };
      this.state.turns.push(t);
    }
    return t;
  }

  private async goLive(): Promise<void> {
    try {
      await this.d.audio.startCapture((f) => this.onMicFrame(f));
    } catch (err) {
      this.fail(`Microphone unavailable: ${err instanceof Error ? err.message : String(err)}`);
      return;
    }
    this.state.status = "live";
    this.emit();
  }

  private onAudio(pcm: ArrayBuffer): void {
    const id = this.audioTurnId;
    if (id === null) return;
    const at = this.audioTurns.get(id);
    if (!at || at.cut) return;
    const startsAt = this.d.audio.play(pcm);
    at.scheduledMs += this.d.audio.chunkMs(pcm);
    if (at.firstPlayAt === null) {
      at.firstPlayAt = startsAt;
      const eot = this.eotAt.get(id);
      const t = this.turn(id, "reply");
      if (eot !== undefined) t.playedFirstAudioMs = Math.max(0, Math.round(startsAt - eot));
      this.emit();
    }
  }

  private onBargeIn(turnId: number): void {
    this.d.audio.interrupt();
    const at = this.audioTurns.get(turnId);
    let played = 0;
    if (at) {
      at.cut = true;
      if (at.firstPlayAt !== null) played = Math.min(Math.max(0, this.d.now() - at.firstPlayAt), at.scheduledMs);
    }
    this.send({ type: "played", turn_id: turnId, ms: Math.round(played) });
    this.state.agentThinking = false;
    this.emit();
  }

  private runTool(id: string, name: string, args: string): void {
    const entry: ToolLogEntry = { id, name, args, status: "running", startedAt: this.d.now() };
    this.state.tools.push(entry);
    this.emit();
    void this.d.tools.run(name, args).then((content) => {
      entry.ms = Math.round(this.d.now() - entry.startedAt);
      entry.result = content;
      entry.status = content.startsWith('{"error"') ? "error" : "ok";
      this.send({ type: "tool_result", id, content });
      this.emit();
    });
  }
}
