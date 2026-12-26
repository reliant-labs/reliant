// Copyright (c) 2026 Reliant Labs

/**
 * One voice call, framework-free, over control-plane's voice session
 * (voiceProtocol.ts). The server runs the pipeline and the turn logic; this
 * side:
 *
 *   mic          opened FIRST, before any socket: a refused permission ends
 *                the attempt before the server mints anything or a voice
 *                chat is created (onMicReady is the go-ahead for both)
 *   audio        mic frames up once the session is live, what was said since
 *                the mic opened first; agent audio played
 *                as it arrives, attributed to the turn its audio_start named
 *   tools        listed anew for each connection (tools.prepare); tool_call →
 *                tools.run (the app's own Connect clients) → tool_result
 *   typing       typeText(line) → user_text: a turn like a spoken one, kept
 *                until the server takes it (a new connection gets it again)
 *   barge-in     barge_in → playback dropped at once, and the server told how
 *                much of the turn was actually played (it turns that into
 *                the heard text: turn_cut)
 *   narration    narrate(text) → the server speaks it when nobody is talking;
 *                sent between turns, never while one is being answered
 *   transcript   every finished spoken turn, in spoken order, to onTurn (the
 *                call saves them into its voice chat): the person's turn at
 *                user_turn; an agent turn once its audio has finished playing,
 *                or, when the person cut it off, at turn_cut with only what
 *                they heard. The greeting is not saved; the server's notice
 *                before it ends a call is.
 *   captions     an agent turn's text is revealed as it is spoken
 *                (TranscriptEntry.spokenChars), not as it is generated
 *   ending       the server may end a live call (`ended`, after its spoken
 *                notice): the notice is left to finish playing.
 *   reconnecting a socket that drops mid-call (a deploy, a network change) is
 *                opened again by itself, with the mic kept, for up to
 *                RECONNECT_FOR_MS; the transcript carries over
 *   mute         silence goes up instead of the mic, so the server's speech
 *                recognition stays connected
 *   latency      per reply: the server's end of turn → its first audio byte
 *                sent (the latency event), and the end-of-turn event's arrival
 *                here → that audio actually playing
 *
 * Everything outside is injected (socket factory, AudioIO, tool runner,
 * clocks), so voiceSession.test.ts drives the whole flow against a fake socket.
 */

import { micProblemOf, type AudioIO, type MicFrame, type MicProblem } from "./audio";
import { heldToSend, type HeldFrame } from "./heldAudio";
import {
  DEFAULT_TUNING,
  INPUT_SAMPLE_RATE,
  MAX_USER_TEXT_CHARS,
  buildSettings,
  resumeSessionUrl,
  type AgentFunction,
  type HistoryLine,
  type ServerEvent,
  type ServerLatency,
  type SessionEndReason,
  type SessionErrorCode,
  type ToolClass,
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

export interface ToolResult {
  content: string;
  isError?: boolean;
  /** The class of this result, when it is not the tool's own. */
  class?: ToolClass;
}

export interface ToolRunner {
  /** The tools to offer on a new connection, how the model is to use them, and what it is told of the person ("" when nobody said). */
  prepare(): Promise<{ definitions: AgentFunction[]; instructions: string; context?: string }>;
  run(name: string, argsJson: string): Promise<ToolResult>;
  /** The person spoke or typed: what was withheld after untrusted text may run again. */
  personSpoke(): void;
  /** Text others wrote reaches the model outside a tool's result (a spoken update). */
  untrustedText(): void;
  /** The tool's name for a person ("Search Gmail"), or null. */
  displayName(name: string): string | null;
}

/** A finished spoken turn, as it is saved into the voice chat. */
export interface SpokenTurn {
  /** The transcript entry's key: the saved row's id (client_turn_id). */
  key: string;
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
  /** The front agent's prompt, or how to build it (awaited each time the server asks for
   * settings). `said`: this call's lines so far, when it reconnected to a server that does not take them as history.
   * `instructions`: how to use the tools, as their list came with ("" for none). */
  prompt: string | ((said: HistoryLine[], instructions: string, context: string) => Promise<string>);
  tuning?: TurnTuning;
  greeting?: string;
  /** performance.now()-like clock (latency, playback). */
  now?: () => number;
  /** Date.now()-like clock (the call's start, for its remaining time). */
  wallNow?: () => number;
  /** A transcript entry's key (a UUID: it becomes the saved row's id). */
  newKey?: () => string;
  /** The mic is open: the call is going ahead. */
  onMicReady?: () => void;
  /** Each finished spoken turn, in spoken order. */
  onTurn?: (turn: SpokenTurn) => void;
  onChange?: (state: VoiceState) => void;
}

export type TurnKind = "reply" | "followup" | "narration" | "greeting" | "notice";

export type TranscriptEntry =
  | {
      id: number;
      key: string;
      at: number;
      role: "user";
      text: string;
      /** Typed, and not yet taken by the server. */
      pending?: boolean;
    }
  | {
      id: number;
      /** Names the turn from its first word to its saved row. */
      key: string;
      /** When it began (wall clock ms). */
      at: number;
      role: "agent";
      kind: TurnKind;
      text: string;
      turnId: number;
      cut: boolean;
      heardChars: number | null;
      /** How much of `text` has been said out loud so far. */
      spokenChars: number;
      /** Being generated or spoken: more may follow. */
      open: boolean;
      narration: boolean;
    };

export interface ToolLogEntry {
  id: string;
  /** Names this use on the page (ids repeat across connections). */
  key: string;
  /** The key of the transcript entry it came after. */
  after: string | null;
  /** The tool's name for a person, or null. */
  displayName: string | null;
  name: string;
  args: string;
  /** When it was asked for (wall clock ms). */
  at: number;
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

/** What is said before the server is ready is kept up to this long; past it the call no longer says it listens. */
const MAX_HELD_MS = 30_000;
/** linear16 mono from the mic. */
const PCM_BYTES_PER_MS = (INPUT_SAMPLE_RATE * 2) / 1000;

export type SessionStatus = "idle" | "connecting" | "live" | "reconnecting" | "ended" | "error";

/** A status update for the agent to say. */
export interface Narration {
  text: string;
  /** What it asks of the person, when that may be settled before it is said (dropNarration). */
  about?: string;
  /** This connection's server has it. */
  sent: boolean;
}

export interface VoiceState {
  /**
   * The person is heard: the server took the call. It may not be ready yet (it
   * waits for the call's chat and tools); what they say meanwhile is kept and
   * sent first.
   */
  hearing: boolean;
  /** The call failed after it had said to go ahead: what was kept meanwhile (speech or silence) was never sent. */
  unheard: boolean;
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
  /** The connection dropped mid-call and could not be brought back. */
  lost: boolean;
  /** The mic is muted. */
  muted: boolean;
  /** The server takes typed lines (typeText). */
  canType: boolean;
  warnings: string[];
  transcript: TranscriptEntry[];
  partial: string;
  /** The key the partial's turn will have once it is final. */
  partialKey: string | null;
  /** When the partial began (wall clock ms). */
  partialAt: number;
  agentThinking: boolean;
  /** The agent's audio is playing. */
  agentSpeaking: boolean;
  tools: ToolLogEntry[];
  turns: TurnLatency[];
  /** Narrations not yet spoken: sent, or held until the reply to the person is done. */
  narrationQueue: Narration[];
  /** When the call went live (wall clock ms). */
  liveAt: number | null;
  /** When the current connection went live: the server's time limit counts from here. */
  connectedAt: number | null;
  /** When the call ended (wall clock ms). */
  endedAt: number | null;
  /** How long the server lets the call run, from its session event. */
  maxSessionSeconds: number | null;
}

export function initialVoiceState(): VoiceState {
  return {
    status: "idle",
    hearing: false,
    unheard: false,
    model: null,
    error: null,
    errorCode: null,
    micProblem: null,
    ended: null,
    lost: false,
    muted: false,
    canType: false,
    warnings: [],
    transcript: [],
    partial: "",
    partialKey: null,
    partialAt: 0,
    agentThinking: false,
    agentSpeaking: false,
    tools: [],
    turns: [],
    narrationQueue: [],
    liveAt: null,
    connectedAt: null,
    endedAt: null,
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

/** How often the spoken part of a reply moves on while it plays. */
const REVEAL_TICK_MS = 100;
/** Speech rate assumed until a reply's whole length is known (Aura says ~15 characters a second). */
const CHARS_PER_MS = 0.0155;
/** An attempt that has not gone live by now is given up. */
const CONNECT_TIMEOUT_MS = 15_000;
/** How long a dropped call keeps trying to come back. */
const RECONNECT_FOR_MS = 60_000;
const RECONNECT_DELAYS_MS = [250, 1000, 2000, 4000];
/** The longest an update waits for the reply under way, its tools (20 s each at most) included. */
const HOLD_UPDATE_MS = 45_000;

/** Reasons a reconnect cannot get past: the call ends with them. */
const TERMINAL_CODES: readonly string[] = ["credit_exhausted", "spend_cap_reached", "no_billing_org"];

const SESSION_ERROR_CODES: readonly string[] = ["credit_exhausted", "spend_cap_reached", "no_billing_org", "concurrent_limit", "unavailable"];

/** The end of the word `at` falls in, so a caption never stops mid-word. */
function wordEnd(text: string, at: number): number {
  if (at <= 0) return 0;
  if (at >= text.length) return text.length;
  const space = text.slice(at).search(/\s/);
  return space < 0 ? text.length : at + space;
}

/** Root-mean-square level of a linear16 chunk, 0..1. */
function linear16Level(pcm: ArrayBuffer): number {
  const ints = new Int16Array(pcm, 0, Math.floor(pcm.byteLength / 2));
  let sum = 0;
  let n = 0;
  // Every eighth sample is plenty for a meter.
  for (let i = 0; i < ints.length; i += 8, n++) sum += (ints[i] / 0x8000) ** 2;
  return n ? Math.sqrt(sum / n) : 0;
}

interface AudioTurn {
  firstPlayAt: number | null;
  scheduledMs: number;
  cut: boolean;
  /** Everything of this turn has been generated and sent. */
  complete: boolean;
}

type AgentEntry = Extract<TranscriptEntry, { role: "agent" }>;
type UserEntry = Extract<TranscriptEntry, { role: "user" }>;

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
  /** The tools for the connection being opened. */
  private offer: ReturnType<ToolRunner["prepare"]> | null = null;
  private agentEntries = new Map<number, AgentEntry>();
  private audioTurns = new Map<number, AudioTurn>();
  private audioTurnId: number | null = null;
  private eotAt = new Map<number, number>();
  private outgoing: Outgoing[] = [];
  private finishTimers = new Map<number, ReturnType<typeof setTimeout>>();
  private speakingTimer: ReturnType<typeof setTimeout> | null = null;
  private revealTimer: ReturnType<typeof setInterval> | null = null;
  private connectTimer: ReturnType<typeof setTimeout> | null = null;
  private retryTimer: ReturnType<typeof setTimeout> | null = null;
  /** The person's turn being answered, its tools included; null when nothing is. */
  private answering: number | null = null;
  private answeringTimer: ReturnType<typeof setTimeout> | null = null;
  /** Turns that called a tool: another turn follows with what it answered. */
  private toolTurns = new Set<number>();
  /** Reconnect attempts since the drop, and when it dropped; null while connected. */
  private drop: { at: number; attempts: number } | null = null;
  /** The server's id for the last session, which the next connection resumes. */
  private sessionId: string | null = null;
  /** The server took the call up again as a resumed session. */
  private resumed = false;
  /** Latency rows of earlier connections: the server numbers turns from 1 on each. */
  private turnsBase = 0;
  /** What is being heard now, for level(): the mic's last level, and the agent audio still to play. */
  private micLevel = { rms: 0, at: 0 };
  /** When the mic was last unmuted: what was said before may still arrive. */
  private unmutedAt = -Infinity;
  private outLevels: Array<{ from: number; to: number; rms: number }> = [];
  /** The mic until the server is ready for it (onMicFrame). In memory only. */
  private held: HeldFrame[] = [];
  private heldBytes = 0;
  /** The server is ready, and more sound is needed to tell what of `held` is only the room (heldToSend). */
  private settling = false;
  /** The call said to go ahead, and its held audio has not been sent or discarded since. */
  private promised = false;

  constructor(deps: VoiceSessionDeps) {
    this.d = {
      ...deps,
      tuning: deps.tuning ?? DEFAULT_TUNING,
      now: deps.now ?? (() => performance.now()),
      wallNow: deps.wallNow ?? (() => Date.now()),
      newKey: deps.newKey ?? (() => crypto.randomUUID()),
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
    this.state.unheard = this.promised && this.held.length > 0;
    Object.assign(this.state, extra);
    this.teardown(false);
    this.emit();
  }

  // ── Lifecycle ─────────────────────────────────────────────────────────

  private active(): boolean {
    const s = this.state.status;
    return s === "connecting" || s === "live" || s === "reconnecting";
  }

  async start(): Promise<void> {
    if (this.active()) return;
    this.state = initialVoiceState();
    this.promised = false;
    this.state.status = "connecting";
    this.emit();
    try {
      // Frames are kept until the server is ready for them (onMicFrame).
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
    try {
      this.d.onMicReady?.();
    } catch (err) {
      // The caller may have lost permission to start while the mic was opening.
      this.fail(err instanceof Error ? err.message : String(err));
      return;
    }
    await this.connect();
  }

  /** Opens the socket: the call's first, or a dropped call's next try. */
  private async connect(): Promise<void> {
    let protocols: string[];
    try {
      protocols = await this.d.protocols();
    } catch (err) {
      if (this.drop) this.retryLater();
      else this.fail(`Not signed in: ${err instanceof Error ? err.message : String(err)}`);
      return;
    }
    if ((this.state.status !== "connecting" && this.state.status !== "reconnecting") || this.ws) return;
    const ws = this.d.createSocket(this.drop ? resumeSessionUrl(this.d.url, this.sessionId) : this.d.url, protocols);
    ws.binaryType = "arraybuffer";
    this.ws = ws;
    this.offer = this.d.tools.prepare();
    this.clearConnectTimer();
    this.connectTimer = setTimeout(() => this.onSocketGone(ws, null), CONNECT_TIMEOUT_MS);
    ws.onmessage = (ev) => {
      if (this.ws === ws) this.onMessage(ev.data);
    };
    ws.onerror = () => {
      // While live, onclose follows and reconnects.
      if (this.state.status !== "live") this.onSocketGone(ws, null);
    };
    ws.onclose = (ev) => this.onSocketGone(ws, ev);
  }

  private clearConnectTimer(): void {
    if (this.connectTimer) clearTimeout(this.connectTimer);
    this.connectTimer = null;
  }

  /** The socket closed, or never got through (`ev` null). */
  private onSocketGone(ws: SocketLike, ev: { code?: number; reason?: string } | null): void {
    if (this.ws !== ws) return;
    const code = ev?.reason && SESSION_ERROR_CODES.includes(ev.reason) ? (ev.reason as SessionErrorCode) : null;
    if (this.state.ended) {
      // The server ended the call: its spoken notice finishes playing.
      this.end(true);
    } else if (this.state.status === "connecting") {
      const message = ev
        ? `The voice session closed (${ev.code ?? "?"}${ev.reason ? ` ${ev.reason}` : ""}).`
        : "The voice service could not be reached. Check your connection and try again.";
      this.fail(this.state.error ?? message, { errorCode: this.state.errorCode ?? code });
    } else if (code && TERMINAL_CODES.includes(code)) {
      this.fail("The call could not continue.", { errorCode: code });
    } else {
      this.dropSocket();
      this.retryLater();
    }
  }

  /** Lets go of a dead socket and of every turn that was in flight on it. */
  private dropSocket(): void {
    const ws = this.ws;
    this.ws = null;
    this.state.hearing = false; // what is held already goes to the next connection
    this.settling = false;
    this.clearConnectTimer();
    try {
      ws?.close(1000, "reconnecting");
    } catch {
      // already closed
    }
    this.settleTurns();
    this.d.audio.interrupt();
    this.turnsBase = this.state.turns.length;
  }

  private retryLater(): void {
    if (!this.active()) return;
    const drop = (this.drop ??= { at: this.d.wallNow(), attempts: 0 });
    if (this.d.wallNow() - drop.at >= RECONNECT_FOR_MS) {
      this.state.lost = true;
      this.state.unheard = this.promised && this.held.length > 0;
      this.end(false);
      return;
    }
    this.state.status = "reconnecting";
    this.emit();
    const wait = RECONNECT_DELAYS_MS[Math.min(drop.attempts, RECONNECT_DELAYS_MS.length - 1)];
    drop.attempts++;
    if (this.retryTimer) clearTimeout(this.retryTimer);
    this.retryTimer = setTimeout(() => {
      this.retryTimer = null;
      void this.connect();
    }, wait);
  }

  /**
   * The network came back or the page woke: a live socket may be dead without
   * having closed, so open a new one, and a waiting retry goes now.
   */
  reconnect(): void {
    if (this.state.status === "live") {
      this.dropSocket();
      this.retryLater();
    } else if (this.state.status === "reconnecting" && this.retryTimer) {
      clearTimeout(this.retryTimer);
      this.retryTimer = null;
      void this.connect();
    }
  }

  private end(letPlaybackFinish: boolean): void {
    this.state.status = "ended";
    this.state.endedAt = this.d.wallNow();
    this.teardown(letPlaybackFinish);
    this.emit();
  }

  /** Hang up. Every finished or half-said turn goes to onTurn first. */
  stop(): void {
    if (this.active()) this.end(false);
  }

  /** Send silence instead of the mic, and nothing said before that is still here. The mic stays open, so unmuting is instant. */
  setMuted(muted: boolean): void {
    if (this.state.muted === muted) return;
    this.state.muted = muted;
    if (!muted) this.unmutedAt = this.d.now();
    this.micLevel.rms = 0;
    if (this.settling) this.sendAll(this.held); // said to a call that was listening
    if (muted) this.dropHeld();
    this.emit();
  }

  /** How loud the call is right now, 0..1: the agent while it speaks, else the person. */
  level(): number {
    const now = this.d.now();
    if (this.state.agentSpeaking) return this.outLevels.find((l) => now >= l.from && now < l.to)?.rms ?? 0;
    return now - this.micLevel.at < 300 ? this.micLevel.rms : 0;
  }

  private teardown(letPlaybackFinish: boolean): void {
    this.settleTurns(letPlaybackFinish);
    for (const e of this.pendingTyped()) this.settleTyped(e.key);
    if (!letPlaybackFinish) this.d.audio.interrupt();
    this.d.audio.stopCapture();
    this.state.hearing = false;
    this.dropHeld();
    if (this.retryTimer) clearTimeout(this.retryTimer);
    this.retryTimer = null;
    this.clearConnectTimer();
    const ws = this.ws;
    this.ws = null;
    try {
      ws?.close(1000, "call ended");
    } catch {
      // already closed
    }
  }

  /**
   * Finishes every turn still open on the current connection: what was being
   * said counts, cut where the person stopped hearing it (`allHeard`: it
   * plays to its end); of a reply that had not begun to sound, nothing. The
   * server's notice of why it ends the call is kept whole: it is shown too. What the person had begun to say is dropped: only the
   * server's final text of a turn is one.
   */
  private settleTurns(allHeard = false): void {
    this.forgetReply();
    for (const n of this.state.narrationQueue) n.sent = false;
    for (const t of this.finishTimers.values()) clearTimeout(t);
    this.finishTimers.clear();
    if (this.speakingTimer) clearTimeout(this.speakingTimer);
    this.speakingTimer = null;
    this.stopReveal();
    for (const entry of this.agentEntries.values()) {
      if (!entry.open) continue;
      const played = (this.audioTurns.get(entry.turnId)?.firstPlayAt ?? null) !== null;
      const whole = allHeard && (played || entry.kind === "notice");
      const heard = whole ? entry.text.length : played ? entry.spokenChars : 0;
      if (heard < entry.text.trimEnd().length) {
        entry.cut = true;
        entry.heardChars = heard;
      }
      this.finishAgent(entry, null);
    }
    this.agentEntries.clear();
    this.audioTurns.clear();
    this.eotAt.clear();
    this.audioTurnId = null;
    this.outLevels = [];
    this.state.agentSpeaking = false;
    this.state.agentThinking = false;
    this.clearPartial();
  }

  private clearPartial(): void {
    this.state.partial = "";
    this.state.partialKey = null;
  }

  private send(msg: Record<string, unknown>): void {
    if (this.ws && this.ws.readyState === OPEN) this.ws.send(JSON.stringify(msg));
  }

  /** Exposed for tests; the AudioIO calls it for each captured frame. */
  onMicFrame(frame: MicFrame): void {
    // Any of it said while muted, and all of it is silence.
    const muted = this.state.muted || frame.at - frame.pcm.byteLength / PCM_BYTES_PER_MS < this.unmutedAt;
    this.micLevel = { rms: muted ? 0 : frame.rms, at: this.d.now() };
    if (this.settling) {
      this.hold(muted ? { pcm: new ArrayBuffer(frame.pcm.byteLength), rms: 0 } : frame);
      this.sendHeld();
      return;
    }
    if (this.state.status === "live") {
      if (this.ws?.readyState === OPEN) this.ws.send(muted ? new ArrayBuffer(frame.pcm.byteLength) : frame.pcm);
      return;
    }
    // A call that starts keeps everything; one that dropped says so, and keeps what is said once it is taken again.
    if (muted || this.heldFull() || (this.state.status !== "connecting" && !this.state.hearing)) return;
    this.hold(frame);
    if (this.heldFull() && this.state.hearing) {
      this.state.hearing = false;
      this.emit();
    }
  }

  private hold({ pcm, rms }: HeldFrame): void {
    this.held.push({ pcm, rms });
    this.heldBytes += pcm.byteLength;
  }

  private heldFull(): boolean {
    return this.heldBytes >= MAX_HELD_MS * PCM_BYTES_PER_MS;
  }

  /** Sends what was said before the server was ready, in order, ahead of what is said now; its long silences are left out. What is said now joins it while it waits. */
  private sendHeld(): void {
    const send = heldToSend(this.held, this.settling);
    this.settling = true;
    if (send) this.sendAll(send);
  }

  private sendAll(frames: readonly HeldFrame[]): void {
    if (this.ws?.readyState !== OPEN) return;
    for (const { pcm } of frames) this.ws.send(pcm);
    this.dropHeld();
  }

  private dropHeld(): void {
    this.promised = false;
    this.settling = false;
    this.held = [];
    this.heldBytes = 0;
  }

  /** Have the agent say a status update when nobody is talking. */
  narrate(text: string, about?: string): void {
    if (this.state.status !== "live" && this.state.status !== "reconnecting") return;
    this.state.narrationQueue.push({ text, about, sent: false }); // sent again on a new connection if it was not spoken
    this.sendNarrations();
    this.emit();
  }

  /** What an update asked for is settled: it is not said, unless the server already has it. */
  dropNarration(about: string): void {
    const kept = this.state.narrationQueue.filter((n) => n.sent || n.about !== about);
    if (kept.length === this.state.narrationQueue.length) return;
    this.state.narrationQueue = kept;
    this.emit();
  }

  /**
   * Sends the updates that wait, in order. An update quotes sub-agents,
   * questions and approvals, so from here on nothing acts before the person
   * speaks. The server says it only after the reply under way; sent during
   * one, it would refuse what the person has just asked for, over words the
   * model has not seen.
   */
  private sendNarrations(): void {
    if (this.state.status !== "live" || this.answering !== null) return;
    for (const n of this.state.narrationQueue) {
      if (n.sent) continue;
      n.sent = true;
      this.d.tools.untrustedText();
      this.send({ type: "narrate", text: n.text });
    }
  }

  /** The reply to the person's turn `turnId` begins: updates wait for its end. */
  private answers(turnId: number): void {
    this.answering = turnId;
    this.answeringTimer = setTimeout(() => this.answered(), HOLD_UPDATE_MS);
  }

  /** The reply is over: the gap that waiting updates are sent in. */
  private answered(): void {
    this.forgetReply();
    this.sendNarrations();
  }

  private forgetReply(): void {
    this.answering = null;
    if (this.answeringTimer) clearTimeout(this.answeringTimer);
    this.answeringTimer = null;
    this.toolTurns.clear();
  }

  /** Turn `turnId` is over. The reply is not, when that was an earlier turn or a tool's answer is still to be said. */
  private turnOver(turnId: number, cut: boolean): void {
    if (this.answering !== null && turnId >= this.answering && (cut || !this.toolTurns.has(turnId))) this.answered();
  }

  /**
   * A line the person typed: said to the voice agent, answered aloud, and
   * saved like a spoken one. False when this call cannot take it (an older
   * server, too long): it is the caller's to send another way.
   */
  typeText(line: string): boolean {
    const text = line.trim();
    if (!text || !this.state.canType || !this.active() || [...text].length > MAX_USER_TEXT_CHARS) return false;
    const entry: UserEntry = { id: this.nextId++, key: this.d.newKey(), at: this.d.wallNow(), role: "user", text, pending: true };
    this.state.transcript.push(entry);
    this.queueTurn(entry.id, { key: entry.key, speaker: "person", text, cut: false }, false);
    if (this.state.status === "live") this.sendTyped(entry);
    this.emit();
    return true;
  }

  private sendTyped(entry: UserEntry): void {
    this.send({ type: "user_text", text: entry.text, client_turn_id: entry.key });
  }

  private pendingTyped(): UserEntry[] {
    return this.state.transcript.filter((e): e is UserEntry => e.role === "user" && !!e.pending);
  }

  /** The server has a typed line, or never will: it is a finished turn. Whether there was one. */
  private settleTyped(key: string): boolean {
    const at = this.state.transcript.findIndex((e) => e.role === "user" && e.key === key && e.pending);
    if (at < 0) return false;
    const entry = this.state.transcript[at] as UserEntry;
    this.state.transcript[at] = { ...entry, pending: false };
    const out = this.outgoing.find((o) => o.entryId === entry.id);
    if (out) out.done = true;
    this.drainTurns();
    return true;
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
    entry.open = false;
    entry.spokenChars = entry.text.length;
    const cut = heard !== null || entry.cut;
    const text = heard ?? (entry.cut && entry.heardChars !== null ? entry.text.slice(0, entry.heardChars) : entry.text);
    out.turn = entry.kind === "greeting" ? null : { key: entry.key, speaker: "agent", text: text.trim(), cut };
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
        if (this.audioTurns.get(turnId)?.cut) return;
        this.finishAgent(entry, null);
        this.emit();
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
        this.sessionId = ev.session_id || null;
        this.resumed = ev.resumed === true;
        this.state.canType = typeof ev.resumed === "boolean";
        this.state.model = `${ev.think_model ? `${ev.think_model} ` : ""}(tag ${ev.think_tag}) · STT ${ev.stt_model} · TTS ${ev.tts_model}`;
        this.state.maxSessionSeconds = typeof ev.max_session_seconds === "number" && ev.max_session_seconds > 0 ? ev.max_session_seconds : null;
        this.state.hearing = !this.heldFull();
        this.promised ||= this.state.hearing;
        void this.sendSettings();
        this.emit();
        break;
      case "ready":
        if (this.state.status === "connecting" || this.state.status === "reconnecting") {
          this.clearConnectTimer();
          this.drop = null;
          this.state.status = "live";
          this.state.hearing = true;
          this.sendHeld();
          this.state.connectedAt = this.d.wallNow();
          this.state.liveAt ??= this.state.connectedAt;
          this.sendNarrations();
          for (const e of this.pendingTyped()) {
            if (this.state.canType) this.sendTyped(e);
            else this.settleTyped(e.key);
          }
          this.emit();
        }
        break;
      case "user_partial":
        if (ev.text && !this.state.partialKey) {
          this.state.partialKey = this.d.newKey();
          this.state.partialAt = this.d.wallNow();
        }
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
        this.answered(); // before their words, which lift what an update withholds
        this.d.tools.personSpoke();
        this.answers(ev.turn_id);
        const reply = this.turn(ev.turn_id, "reply");
        reply.userText = reply.userText ? `${reply.userText}\n${ev.text}` : ev.text;
        reply.eager = ev.eager;
        this.state.agentThinking = true;
        if (ev.typed && ev.client_turn_id && this.settleTyped(ev.client_turn_id)) {
          this.emit();
          break;
        }
        const key = this.state.partialKey ?? this.d.newKey();
        const at = this.state.partialKey ? this.state.partialAt : this.d.wallNow();
        this.clearPartial();
        const id = this.nextId++;
        this.state.transcript.push({ id, key, at, role: "user", text: ev.text });
        this.queueTurn(id, { key, speaker: "person", text: ev.text, cut: false }, true);
        this.emit();
        break;
      }
      case "agent_text": {
        const kind = ev.kind as TurnKind;
        let entry = this.agentEntries.get(ev.turn_id);
        if (!entry) {
          entry = {
            id: this.nextId++,
            key: this.d.newKey(),
            at: this.d.wallNow(),
            role: "agent",
            kind,
            text: "",
            turnId: ev.turn_id,
            cut: false,
            heardChars: null,
            spokenChars: 0,
            open: true,
            narration: kind === "narration",
          };
          this.agentEntries.set(ev.turn_id, entry);
          this.state.transcript.push(entry);
          this.queueTurn(entry.id, null, false);
          if (kind === "narration") {
            this.state.narrationQueue.shift();
            // It waited for a quiet moment: the person may have spoken since it was sent.
            this.d.tools.untrustedText();
            this.answered(); // the server says one only when no reply is under way
          }
        }
        entry.text += ev.text;
        this.state.agentThinking = false;
        this.emit();
        break;
      }
      case "audio_start":
        this.audioTurnId = ev.turn_id;
        if (!this.audioTurns.has(ev.turn_id)) this.audioTurns.set(ev.turn_id, { firstPlayAt: null, scheduledMs: 0, cut: false, complete: false });
        this.turn(ev.turn_id, ev.kind as TurnKind);
        break;
      case "tool_refused":
        this.toolTurns.add(ev.turn_id);
        break;
      case "tool_call":
        this.toolTurns.add(ev.turn_id);
        this.runTool(ev.id, ev.name, ev.arguments);
        break;
      case "agent_done": {
        this.state.agentThinking = false;
        const audio = this.audioTurns.get(ev.turn_id);
        if (audio) audio.complete = true;
        this.finishAfterPlayback(ev.turn_id);
        this.turnOver(ev.turn_id, false);
        this.emit();
        break;
      }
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
        this.turnOver(ev.turn_id, true);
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
        if (ev.code === "user_text_too_long") {
          if (ev.client_turn_id) this.settleTyped(ev.client_turn_id);
          this.emit();
          break;
        }
        // A reconnect refused for good ends the call; any other refusal closes the socket, which tries again.
        if (this.state.status === "connecting" || (this.state.status === "reconnecting" && ev.code && TERMINAL_CODES.includes(ev.code))) {
          this.fail(ev.message, { errorCode: ev.code ?? null });
        } else this.emit();
        break;
      default:
        break;
    }
  }

  private async sendSettings(): Promise<void> {
    const ws = this.ws;
    const said = this.drop ? this.said() : [];
    let prompt: string;
    let functions: AgentFunction[];
    try {
      const offer = await (this.offer ??= this.d.tools.prepare());
      functions = offer.definitions;
      prompt = typeof this.d.prompt === "string" ? this.d.prompt : await this.d.prompt(this.resumed ? [] : said, offer.instructions, offer.context ?? "");
    } catch (err) {
      this.fail(`The call could not be prepared: ${err instanceof Error ? err.message : String(err)}`);
      return;
    }
    if (this.ws !== ws) return;
    this.send(buildSettings({ prompt, functions, tuning: this.d.tuning, greeting: this.drop ? "" : this.d.greeting, history: this.resumed ? said : undefined }));
  }

  /** The call so far, as the model should remember it: a cut reply up to where the person stopped hearing it. */
  private said(): HistoryLine[] {
    return this.state.transcript.flatMap((e): HistoryLine[] => {
      // A typed line the server has not taken yet is sent again, as itself.
      if (e.role === "user") return e.pending ? [] : [{ role: "user", content: e.text }];
      const content = (e.cut && e.heardChars !== null ? e.text.slice(0, e.heardChars) : e.text).trim();
      return e.kind === "greeting" || !content ? [] : [{ role: "assistant", content }];
    });
  }

  private turn(id: number, kind: TurnKind): TurnLatency {
    let t = this.state.turns.find((x, i) => i >= this.turnsBase && x.id === id);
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
    const ms = this.d.audio.chunkMs(pcm);
    at.scheduledMs += ms;
    const now = this.d.now();
    this.outLevels = this.outLevels.filter((l) => l.to > now);
    this.outLevels.push({ from: startsAt, to: startsAt + ms, rms: linear16Level(pcm) });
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
      this.stopReveal();
      this.state.agentSpeaking = false;
      this.emit();
    }, left);
    this.revealTimer ??= setInterval(() => {
      if (this.reveal()) this.emit();
    }, REVEAL_TICK_MS);
    if (!this.state.agentSpeaking) {
      this.state.agentSpeaking = true;
      this.emit();
    }
  }

  private stopReveal(): void {
    if (this.revealTimer) clearInterval(this.revealTimer);
    this.revealTimer = null;
    this.reveal();
  }

  /** Moves each playing turn's spokenChars to where its audio is. Whether any moved. */
  private reveal(): boolean {
    let moved = false;
    for (const [turnId, at] of this.audioTurns) {
      const entry = this.agentEntries.get(turnId);
      if (!entry || at.cut || at.firstPlayAt === null || !entry.open) continue;
      const played = Math.min(Math.max(0, this.d.now() - at.firstPlayAt), at.scheduledMs);
      const all = at.complete && played >= at.scheduledMs;
      const rate = at.complete && at.scheduledMs > 0 ? entry.text.length / at.scheduledMs : CHARS_PER_MS;
      const chars = all ? entry.text.length : wordEnd(entry.text, Math.ceil(played * rate));
      if (chars > entry.spokenChars) {
        entry.spokenChars = chars;
        moved = true;
      }
    }
    return moved;
  }

  private onBargeIn(turnId: number): void {
    this.stopReveal();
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
    const ws = this.ws;
    const entry: ToolLogEntry = {
      id,
      key: this.d.newKey(),
      after: this.state.transcript.at(-1)?.key ?? null,
      displayName: this.d.tools.displayName(name),
      name,
      args,
      at: this.d.wallNow(),
      status: "running",
      startedAt: this.d.now(),
    };
    this.state.tools.push(entry);
    this.emit();
    void this.d.tools.run(name, args).then((result) => {
      entry.ms = Math.round(this.d.now() - entry.startedAt);
      entry.result = result.content;
      entry.status = result.isError ? "error" : "ok";
      // A call of a connection since dropped: its session is gone.
      if (this.ws === ws) this.send({ type: "tool_result", id, content: result.content, ...(result.class ? { class: result.class } : {}) });
      this.emit();
    });
  }
}
