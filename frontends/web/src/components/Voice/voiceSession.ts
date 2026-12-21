// Copyright (c) 2026 Reliant Labs

/**
 * One voice call, framework-free, over control-plane's voice session
 * (voiceProtocol.ts). The server runs the pipeline and the turn logic; this
 * side:
 *
 *   mic          opened FIRST, before any socket: a refused permission ends
 *                the attempt before the server mints anything or a voice
 *                chat is created (onMicReady is the go-ahead for both)
 *   audio        mic frames up once the session is live; agent audio played
 *                as it arrives, attributed to the turn its audio_start named
 *   tools        tool_call → tools.run (the app's own Connect clients) →
 *                tool_result
 *   barge-in     barge_in → playback dropped at once, and the server told how
 *                much of the turn was actually played (it turns that into
 *                the heard text: turn_cut)
 *   narration    narrate(text) → the server speaks it when nobody is talking
 *   transcript   every finished spoken turn, in spoken order, to onTurn (the
 *                call saves them into its voice chat): the person's turn at
 *                user_turn; an agent turn once its audio has finished playing,
 *                or, when the person cut it off, at turn_cut with only what
 *                they heard. The greeting is not saved; the server's notice
 *                before it ends a call is.
 *   ending       the server may end a live call (`ended`, after its spoken
 *                notice): the notice is left to finish playing.
 *   latency      per reply: the server's end of turn → its first audio byte
 *                sent (the latency event), and the end-of-turn event's arrival
 *                here → that audio actually playing
 *
 * Everything outside is injected (socket factory, AudioIO, tool runner,
 * clocks), so voiceSession.test.ts drives the whole flow against a fake socket.
 */

import { micProblemOf, type AudioIO, type MicFrame, type MicProblem } from "./audio";
import {
  DEFAULT_TUNING,
  buildSettings,
  type AgentFunction,
  type ServerEvent,
  type ServerLatency,
  type SessionEndReason,
  type SessionErrorCode,
  type TurnTuning,
} from "./voiceProtocol";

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

/** A finished spoken turn, as it is saved into the voice chat. */
export interface SpokenTurn {
  speaker: "person" | "agent";
  /** What was said; for an agent turn the person cut off, what they heard. */
  text: string;
  /** The person interrupted the agent mid-reply (agent turns only). */
  cut: boolean;
}

export interface VoiceSessionDeps {
  /** ws(s)://…/v1/voice/session (voiceSessionUrl). */
  url: string;
  /** ["bearer", <session token>], or [] for a cookie session. */
  protocols: () => Promise<string[]>;
  createSocket: SocketFactory;
  audio: AudioIO;
  tools: ToolRunner;
  /** The front agent's prompt, or how to build it (awaited when the server asks for settings). */
  prompt: string | (() => Promise<string>);
  tuning?: TurnTuning;
  greeting?: string;
  /** performance.now()-like clock (latency, playback). */
  now?: () => number;
  /** Date.now()-like clock (the call's start, for its remaining time). */
  wallNow?: () => number;
  /** The mic is open: the call is going ahead. */
  onMicReady?: () => void;
  /** Each finished spoken turn, in spoken order. */
  onTurn?: (turn: SpokenTurn) => void;
  onChange?: (state: VoiceState) => void;
}

export type TurnKind = "reply" | "followup" | "narration" | "greeting" | "notice";

export type TranscriptEntry =
  | { id: number; role: "user"; text: string }
  | {
      id: number;
      role: "agent";
      kind: TurnKind;
      text: string;
      turnId: number;
      cut: boolean;
      heardChars: number | null;
      narration: boolean;
    };

export interface ToolLogEntry {
  id: string;
  name: string;
  args: string;
  status: "running" | "ok" | "error" | "cancelled";
  result?: string;
  startedAt: number;
  ms?: number;
}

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
  /** Why the session could not start, when the server said (error.code). */
  errorCode: SessionErrorCode | null;
  /** Why the microphone could not be opened. */
  micProblem: MicProblem | null;
  /** The server ended the call (with the message it gave). */
  ended: { reason: SessionEndReason; message: string } | null;
  warnings: string[];
  transcript: TranscriptEntry[];
  partial: string;
  agentThinking: boolean;
  /** The agent's audio is playing. */
  agentSpeaking: boolean;
  tools: ToolLogEntry[];
  turns: TurnLatency[];
  /** Narrations sent and not yet spoken. */
  narrationQueue: string[];
  /** When the call went live (wall clock ms). */
  liveAt: number | null;
  /** How long the server lets the call run, from its session event. */
  maxSessionSeconds: number | null;
}

export function initialVoiceState(): VoiceState {
  return {
    status: "idle",
    model: null,
    error: null,
    errorCode: null,
    micProblem: null,
    ended: null,
    warnings: [],
    transcript: [],
    partial: "",
    agentThinking: false,
    agentSpeaking: false,
    tools: [],
    turns: [],
    narrationQueue: [],
    liveAt: null,
    maxSessionSeconds: null,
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
/** After an agent turn's audio runs out, how long before it counts as finished (a barge-in may still land). */
const FINISH_GRACE_MS = 250;

const SESSION_ERROR_CODES: readonly string[] = ["credit_exhausted", "spend_cap_reached", "no_billing_org", "concurrent_limit", "unavailable"];

interface AudioTurn {
  firstPlayAt: number | null;
  scheduledMs: number;
  cut: boolean;
}

type AgentEntry = Extract<TranscriptEntry, { role: "agent" }>;

/** A transcript entry on its way to onTurn: `turn` once finished (null: nothing to save). */
interface Outgoing {
  entryId: number;
  done: boolean;
  turn: SpokenTurn | null;
}

export class VoiceSession {
  private readonly d: Required<Omit<VoiceSessionDeps, "greeting" | "onChange" | "onMicReady" | "onTurn">> &
    Pick<VoiceSessionDeps, "greeting" | "onChange" | "onMicReady" | "onTurn">;
  private state: VoiceState = initialVoiceState();
  private ws: SocketLike | null = null;
  private nextId = 1;
  private agentEntries = new Map<number, AgentEntry>();
  private audioTurns = new Map<number, AudioTurn>();
  private audioTurnId: number | null = null;
  private eotAt = new Map<number, number>();
  private outgoing: Outgoing[] = [];
  private finishTimers = new Map<number, ReturnType<typeof setTimeout>>();
  private speakingTimer: ReturnType<typeof setTimeout> | null = null;

  constructor(deps: VoiceSessionDeps) {
    this.d = {
      ...deps,
      tuning: deps.tuning ?? DEFAULT_TUNING,
      now: deps.now ?? (() => performance.now()),
      wallNow: deps.wallNow ?? (() => Date.now()),
    };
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

  private fail(message: string, extra: Partial<Pick<VoiceState, "errorCode" | "micProblem">> = {}): void {
    this.state.status = "error";
    this.state.error = message;
    Object.assign(this.state, extra);
    this.teardown(false);
    this.emit();
  }

  // ── Lifecycle ─────────────────────────────────────────────────────────

  async start(): Promise<void> {
    if (this.state.status === "connecting" || this.state.status === "live") return;
    this.state = initialVoiceState();
    this.state.status = "connecting";
    this.emit();
    try {
      // Frames are dropped until the session is live (onMicFrame).
      await this.d.audio.startCapture((f) => this.onMicFrame(f));
    } catch (err) {
      const problem = micProblemOf(err);
      this.fail(
        problem === "denied"
          ? "Reliant isn't allowed to use your microphone."
          : problem === "missing"
            ? "No microphone was found."
            : `The microphone could not be opened: ${err instanceof Error ? err.message : String(err)}`,
        { micProblem: problem },
      );
      return;
    }
    if (this.state.status !== "connecting") {
      // Permission may resolve after teardown already ran, acquiring new resources.
      this.d.audio.stopCapture();
      this.d.audio.close();
      return;
    }
    this.d.onMicReady?.();
    let protocols: string[];
    try {
      protocols = await this.d.protocols();
    } catch (err) {
      this.fail(`Not signed in: ${err instanceof Error ? err.message : String(err)}`);
      return;
    }
    if (this.state.status !== "connecting") return;
    const ws = this.d.createSocket(this.d.url, protocols);
    ws.binaryType = "arraybuffer";
    this.ws = ws;
    ws.onmessage = (ev) => this.onMessage(ev.data);
    ws.onerror = () => {
      if (this.state.status === "connecting" && !this.state.error) {
        this.fail("The voice service could not be reached. Check your connection and try again.");
      }
    };
    ws.onclose = (ev) => {
      if (this.ws !== ws) return;
      if (this.state.status === "live" || this.state.status === "connecting") {
        const wasConnecting = this.state.status === "connecting";
        this.state.status = wasConnecting ? "error" : "ended";
        if (wasConnecting) {
          if (!this.state.errorCode && ev.reason && SESSION_ERROR_CODES.includes(ev.reason)) this.state.errorCode = ev.reason as SessionErrorCode;
          if (!this.state.error) this.state.error = `The voice session closed (${ev.code ?? "?"}${ev.reason ? ` ${ev.reason}` : ""}).`;
        }
        // A call the server ended lets its spoken notice finish playing.
        this.teardown(this.state.ended !== null);
        this.emit();
      }
    };
  }

  /** Hang up. Every finished or half-said turn goes to onTurn first. */
  stop(): void {
    if (this.state.status === "idle" || this.state.status === "ended" || this.state.status === "error") return;
    this.state.status = "ended";
    this.teardown(false);
    this.emit();
  }

  private teardown(letPlaybackFinish: boolean): void {
    if (!letPlaybackFinish) this.d.audio.interrupt();
    this.d.audio.stopCapture();
    for (const t of this.finishTimers.values()) clearTimeout(t);
    this.finishTimers.clear();
    if (this.speakingTimer) clearTimeout(this.speakingTimer);
    this.speakingTimer = null;
    this.state.agentSpeaking = false;
    this.state.agentThinking = false;
    this.state.partial = "";
    // What was being said when the call ended still counts.
    for (const entry of this.agentEntries.values()) this.finishAgent(entry, null);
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
    if (this.state.status !== "live") return;
    this.state.narrationQueue.push(text);
    this.send({ type: "narrate", text });
    this.emit();
  }

  // ── Transcript ────────────────────────────────────────────────────────

  private queueTurn(entryId: number, turn: SpokenTurn | null, done: boolean): void {
    this.outgoing.push({ entryId, done, turn });
    this.drainTurns();
  }

  /** Hands finished turns to onTurn in spoken order: an unfinished agent turn holds back what came after it. */
  private drainTurns(): void {
    while (this.outgoing.length > 0 && this.outgoing[0].done) {
      const next = this.outgoing.shift()!;
      if (next.turn && next.turn.text.trim()) this.d.onTurn?.(next.turn);
    }
  }

  /** An agent entry is finished: with what the person heard (cut), or whole. */
  private finishAgent(entry: AgentEntry, heard: string | null): void {
    const out = this.outgoing.find((o) => o.entryId === entry.id);
    if (!out || out.done) return;
    const timer = this.finishTimers.get(entry.turnId);
    if (timer) clearTimeout(timer);
    this.finishTimers.delete(entry.turnId);
    out.done = true;
    const cut = heard !== null || entry.cut;
    const text = heard ?? (entry.cut && entry.heardChars !== null ? entry.text.slice(0, entry.heardChars) : entry.text);
    out.turn = entry.kind === "greeting" ? null : { speaker: "agent", text: text.trim(), cut };
    this.drainTurns();
  }

  /** The agent turn is done generating: finished once its audio has played out, unless cut first. */
  private finishAfterPlayback(turnId: number): void {
    const entry = this.agentEntries.get(turnId);
    if (!entry) return;
    if (this.audioTurns.get(turnId)?.cut) return; // turn_cut finishes it
    const wait = Math.max(0, this.d.audio.playingUntil() - this.d.now()) + FINISH_GRACE_MS;
    const prev = this.finishTimers.get(turnId);
    if (prev) clearTimeout(prev);
    this.finishTimers.set(
      turnId,
      setTimeout(() => {
        this.finishTimers.delete(turnId);
        if (!this.audioTurns.get(turnId)?.cut) this.finishAgent(entry, null);
      }, wait),
    );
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
        this.state.maxSessionSeconds = typeof ev.max_session_seconds === "number" && ev.max_session_seconds > 0 ? ev.max_session_seconds : null;
        void this.sendSettings();
        this.emit();
        break;
      case "ready":
        if (this.state.status === "connecting") {
          this.state.status = "live";
          this.state.liveAt = this.d.wallNow();
          this.emit();
        }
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
      case "user_turn": {
        this.eotAt.set(ev.turn_id, this.d.now());
        this.state.partial = "";
        this.state.agentThinking = true;
        const id = this.nextId++;
        this.state.transcript.push({ id, role: "user", text: ev.text });
        this.queueTurn(id, { speaker: "person", text: ev.text, cut: false }, true);
        this.turn(ev.turn_id, "reply").userText = ev.text;
        this.turn(ev.turn_id, "reply").eager = ev.eager;
        this.emit();
        break;
      }
      case "agent_text": {
        const kind = ev.kind as TurnKind;
        let entry = this.agentEntries.get(ev.turn_id);
        if (!entry) {
          entry = { id: this.nextId++, role: "agent", kind, text: "", turnId: ev.turn_id, cut: false, heardChars: null, narration: kind === "narration" };
          this.agentEntries.set(ev.turn_id, entry);
          this.state.transcript.push(entry);
          this.queueTurn(entry.id, null, false);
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
        this.finishAfterPlayback(ev.turn_id);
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
          this.finishAgent(entry, ev.heard);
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
      case "ended":
        // The server's notice has been said (or is playing); the socket closes next.
        this.state.ended = { reason: ev.reason, message: ev.message };
        this.emit();
        break;
      case "error":
        this.state.warnings = [...this.state.warnings, ev.message];
        if (this.state.status === "connecting") this.fail(ev.message, { errorCode: ev.code ?? null });
        else this.emit();
        break;
      default:
        break;
    }
  }

  private async sendSettings(): Promise<void> {
    let prompt: string;
    try {
      prompt = typeof this.d.prompt === "string" ? this.d.prompt : await this.d.prompt();
    } catch (err) {
      this.fail(`The call could not be prepared: ${err instanceof Error ? err.message : String(err)}`);
      return;
    }
    this.send(buildSettings({ prompt, functions: this.d.tools.definitions, tuning: this.d.tuning, greeting: this.d.greeting }));
  }

  private turn(id: number, kind: TurnKind): TurnLatency {
    let t = this.state.turns.find((x) => x.id === id);
    if (!t) {
      t = { id, kind, userText: "", eager: false, serverFirstAudioMs: null, playedFirstAudioMs: null, server: {}, cut: false };
      this.state.turns.push(t);
    }
    return t;
  }

  private onAudio(pcm: ArrayBuffer): void {
    const id = this.audioTurnId;
    if (id === null) return;
    const at = this.audioTurns.get(id);
    if (!at || at.cut) return;
    const startsAt = this.d.audio.play(pcm);
    at.scheduledMs += this.d.audio.chunkMs(pcm);
    this.markSpeaking();
    if (at.firstPlayAt === null) {
      at.firstPlayAt = startsAt;
      const eot = this.eotAt.get(id);
      const t = this.turn(id, "reply");
      if (eot !== undefined) t.playedFirstAudioMs = Math.max(0, Math.round(startsAt - eot));
      this.emit();
    }
  }

  /** agentSpeaking: on with the first chunk, off when the queued audio runs out. */
  private markSpeaking(): void {
    if (this.speakingTimer) clearTimeout(this.speakingTimer);
    const left = Math.max(0, this.d.audio.playingUntil() - this.d.now());
    this.speakingTimer = setTimeout(() => {
      this.speakingTimer = null;
      this.state.agentSpeaking = false;
      this.emit();
    }, left);
    if (!this.state.agentSpeaking) {
      this.state.agentSpeaking = true;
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
    const entry = this.agentEntries.get(turnId);
    if (entry) entry.cut = true;
    this.send({ type: "played", turn_id: turnId, ms: Math.round(played) });
    if (this.speakingTimer) clearTimeout(this.speakingTimer);
    this.speakingTimer = null;
    this.state.agentSpeaking = false;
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
