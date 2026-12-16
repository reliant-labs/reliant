// Copyright (c) 2026 Reliant Labs

/**
 * DEV-ONLY voice front-agent prototype: one call, framework-free.
 *
 *   connect      token from the API server → agent socket (bearer subprotocol)
 *                → Welcome → Settings → SettingsApplied → mic streaming;
 *                optionally a Flux /v2/listen sidecar for live partials
 *   barge-in     UserStartedSpeaking while agent audio is still sounding →
 *                playback dropped at once, the reply marked cut, with the
 *                share of it that was heard (by playback time: Deepgram sends
 *                no per-word TTS timestamps)
 *   tools        FunctionCallRequest → tools.run → FunctionCallResponse,
 *                unless a FunctionCallCancelled named the id first
 *   narration    narrate(text) → InjectAgentMessage{behavior:"queue"},
 *                retried while the server answers InjectionRefused (the user
 *                is mid-turn)
 *   latency      per reply: end of the user's speech (the last mic frame
 *                above the VAD threshold) → the reply's first audio sounding,
 *                beside Deepgram's own LatencyReport for the turn
 *
 * Everything it touches from outside is injected (socket factory, AudioIO,
 * tool runner, clock), so voiceSession.test.ts drives the whole message flow
 * against a fake socket.
 */

import type { AudioIO, MicFrame } from "./audio";
import {
  DEEPGRAM_AGENT_URL,
  DEFAULT_TUNING,
  bearerProtocols,
  buildSettings,
  fluxListenUrl,
  type AgentFunction,
  type AgentServerMessage,
  type FluxTurnInfo,
  type FunctionCallItem,
  type LatencyField,
  type TokenGrant,
  type TurnTuning,
} from "./deepgramAgent";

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
  fetchToken(): Promise<TokenGrant>;
  createSocket: SocketFactory;
  audio: AudioIO;
  tools: ToolRunner;
  prompt: string;
  tuning?: TurnTuning;
  /** Open the Flux sidecar for live user partials (+1 STT stream). */
  partials?: boolean;
  greeting?: string;
  /** Mic RMS above which a frame counts as speech. */
  vadThreshold?: number;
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

export type DeepgramLatency = Partial<Record<LatencyField, number>>;

export type TurnKind = "reply" | "followup" | "narration" | "greeting";

export interface TurnLatency {
  id: number;
  /**
   * reply: the first audio after the user spoke (counts toward the averages);
   * followup: more agent speech in the same exchange (after a tool call);
   * narration: an injected update; greeting: the opening line.
   */
  kind: TurnKind;
  reply: boolean;
  userText: string;
  speechEndAt: number | null;
  firstAudioAt: number;
  /** End of speech → first agent audio sounding, ms (replies only). */
  clientMs: number | null;
  audioMs: number;
  cut: boolean;
  deepgram: DeepgramLatency;
}

export type SessionStatus = "idle" | "connecting" | "live" | "ended" | "error";

export interface VoiceState {
  status: SessionStatus;
  /** The think model, as the token route configured it. */
  model: string | null;
  error: string | null;
  warnings: string[];
  transcript: TranscriptEntry[];
  partial: string;
  agentThinking: boolean;
  tools: ToolLogEntry[];
  turns: TurnLatency[];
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
  avgDeepgramMs: number | null;
}

export function summarizeLatency(turns: TurnLatency[]): LatencySummary {
  const xs = turns.filter((t) => t.reply && t.clientMs !== null).map((t) => t.clientMs as number);
  const dg = turns.filter((t) => t.reply && t.deepgram.total_latency !== undefined).map((t) => (t.deepgram.total_latency as number) * 1000);
  const avg = (a: number[]) => (a.length ? a.reduce((s, x) => s + x, 0) / a.length : null);
  const sorted = [...xs].sort((a, b) => a - b);
  return {
    count: xs.length,
    avgMs: avg(xs),
    p50Ms: sorted.length ? sorted[Math.floor((sorted.length - 1) / 2)] : null,
    maxMs: sorted.length ? sorted[sorted.length - 1] : null,
    avgDeepgramMs: avg(dg),
  };
}

const OPEN = 1;
const KEEPALIVE_MS = 8000;
const INJECT_RETRY_MS = 1500;
const INJECT_MAX_TRIES = 20;
/** Agent audio still sounding past this margin is cut by a barge-in. */
const BARGE_MARGIN_MS = 40;

export class VoiceSession {
  private readonly d: Required<Omit<VoiceSessionDeps, "greeting" | "onChange">> & Pick<VoiceSessionDeps, "greeting" | "onChange">;
  private state: VoiceState = initialVoiceState();
  private agent: SocketLike | null = null;
  private sidecar: SocketLike | null = null;
  private keepAlive: ReturnType<typeof setInterval> | null = null;
  private nextId = 1;

  // Turn bookkeeping.
  private lastVoiceAt: number | null = null;
  private userSpokeSinceAgent = false;
  private lastUserText = "";
  private currentTurn: TurnLatency | null = null;
  private currentAgentEntry: Extract<TranscriptEntry, { role: "agent" }> | null = null;
  private agentAudioDone = true;
  private dgBuffer: DeepgramLatency = {};
  private pendingDg: DeepgramLatency | null = null;
  private narrationAccepted = false;

  // Tools and narration.
  private cancelled = new Set<string>();
  private injecting: { text: string; tries: number } | null = null;
  private injectTimer: ReturnType<typeof setTimeout> | null = null;

  constructor(deps: VoiceSessionDeps) {
    this.d = {
      tuning: DEFAULT_TUNING,
      partials: true,
      vadThreshold: 0.02,
      now: () => performance.now(),
      ...deps,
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
    let grant: TokenGrant;
    try {
      grant = await this.d.fetchToken();
    } catch (err) {
      this.fail(`Could not get a Deepgram token: ${err instanceof Error ? err.message : String(err)}`);
      return;
    }
    this.state.model = thinkLabel(grant);
    this.emit();
    const ws = this.d.createSocket(DEEPGRAM_AGENT_URL, bearerProtocols(grant.access_token));
    ws.binaryType = "arraybuffer";
    this.agent = ws;
    ws.onmessage = (ev) => this.onAgentMessage(ev.data, grant);
    ws.onerror = () => {
      if (this.state.status === "connecting") this.fail("The Deepgram socket failed to open (token, network or quota).");
    };
    ws.onclose = (ev) => {
      if (this.agent !== ws) return;
      if (this.state.status === "live" || this.state.status === "connecting") {
        this.state.status = this.state.status === "connecting" ? "error" : "ended";
        if (this.state.status === "error") this.state.error = `Deepgram closed the socket (${ev.code ?? "?"} ${ev.reason ?? ""})`;
        this.teardown();
        this.emit();
      }
    };
    if (this.d.partials) this.openSidecar(grant.access_token);
  }

  stop(): void {
    if (this.state.status === "idle" || this.state.status === "ended") return;
    this.state.status = "ended";
    this.teardown();
    this.emit();
  }

  private teardown(): void {
    if (this.keepAlive) clearInterval(this.keepAlive);
    this.keepAlive = null;
    if (this.injectTimer) clearTimeout(this.injectTimer);
    this.injectTimer = null;
    this.d.audio.interrupt();
    this.d.audio.stopCapture();
    const a = this.agent;
    const s = this.sidecar;
    this.agent = null;
    this.sidecar = null;
    try {
      a?.close(1000, "call ended");
    } catch {
      // already closed
    }
    try {
      s?.send(JSON.stringify({ type: "CloseStream" }));
      s?.close(1000, "call ended");
    } catch {
      // already closed
    }
  }

  private openSidecar(token: string): void {
    const ws = this.d.createSocket(
      fluxListenUrl({ eotThreshold: this.d.tuning.eotThreshold, eagerEotThreshold: this.d.tuning.eagerEotThreshold }),
      bearerProtocols(token),
    );
    ws.binaryType = "arraybuffer";
    this.sidecar = ws;
    ws.onmessage = (ev) => {
      if (typeof ev.data !== "string") return;
      let msg: FluxTurnInfo;
      try {
        msg = JSON.parse(ev.data) as FluxTurnInfo;
      } catch {
        return;
      }
      if (msg.type !== "TurnInfo") return;
      this.state.partial = msg.event === "EndOfTurn" ? "" : msg.transcript;
      this.emit();
    };
    ws.onerror = () => {
      this.state.warnings = [...this.state.warnings, "The live-partials stream failed; the call goes on without partials."];
      this.sidecar = null;
      this.emit();
    };
    ws.onclose = () => {
      if (this.sidecar === ws) this.sidecar = null;
    };
  }

  private sendJSON(msg: Record<string, unknown>): void {
    if (this.agent && this.agent.readyState === OPEN) this.agent.send(JSON.stringify(msg));
  }

  // ── Mic ───────────────────────────────────────────────────────────────

  /** Exposed for tests; the AudioIO calls it for each captured frame. */
  onMicFrame(frame: MicFrame): void {
    if (frame.rms >= this.d.vadThreshold) this.lastVoiceAt = frame.at;
    if (this.agent?.readyState === OPEN) this.agent.send(frame.pcm);
    if (this.sidecar?.readyState === OPEN) this.sidecar.send(frame.pcm);
  }

  // ── Agent socket ──────────────────────────────────────────────────────

  private onAgentMessage(data: unknown, grant: TokenGrant): void {
    if (data instanceof ArrayBuffer) {
      this.onAgentAudio(data);
      return;
    }
    if (typeof data !== "string") return;
    let msg: AgentServerMessage;
    try {
      msg = JSON.parse(data) as AgentServerMessage;
    } catch {
      return;
    }
    switch (msg.type) {
      case "Welcome":
        this.sendJSON(
          buildSettings({
            think: grant.think,
            speakModel: grant.speak_model,
            prompt: this.d.prompt,
            functions: this.d.tools.definitions,
            tuning: this.d.tuning,
            greeting: this.d.greeting,
          }),
        );
        break;
      case "SettingsApplied":
        void this.goLive();
        break;
      case "UserStartedSpeaking":
        this.onUserStartedSpeaking();
        break;
      case "ConversationText":
        this.onConversationText(msg as Extract<AgentServerMessage, { type: "ConversationText" }>);
        break;
      case "AgentThinking":
        this.state.agentThinking = true;
        this.emit();
        break;
      case "AgentStartedSpeaking": {
        const m = msg as Extract<AgentServerMessage, { type: "AgentStartedSpeaking" }>;
        if (typeof m.total_latency === "number") this.dgBuffer.total_latency ??= m.total_latency;
        break;
      }
      case "AgentAudioDone":
        this.agentAudioDone = true;
        this.currentAgentEntry = null;
        this.state.agentThinking = false;
        this.emit();
        break;
      case "FunctionCallRequest":
        this.onFunctionCallRequest((msg as Extract<AgentServerMessage, { type: "FunctionCallRequest" }>).functions ?? []);
        break;
      case "FunctionCallCancelled":
        for (const f of (msg as Extract<AgentServerMessage, { type: "FunctionCallCancelled" }>).functions ?? []) {
          this.cancelled.add(f.id);
          const entry = this.state.tools.find((t) => t.id === f.id);
          if (entry && entry.status === "running") entry.status = "cancelled";
        }
        this.emit();
        break;
      case "InjectionRefused":
        this.onInjectionRefused();
        break;
      case "LatencyReport":
        this.onLatencyReport(msg as DeepgramLatency);
        break;
      case "Error": {
        const m = msg as { description?: string; message?: string; code?: string };
        this.fail(`Deepgram error ${m.code ?? ""}: ${m.description ?? m.message ?? "unknown"}`.trim());
        break;
      }
      case "Warning": {
        const m = msg as { description?: string; message?: string; code?: string };
        this.state.warnings = [...this.state.warnings, `${m.code ?? "warning"}: ${m.description ?? m.message ?? ""}`];
        this.emit();
        break;
      }
      default:
        break;
    }
  }

  private async goLive(): Promise<void> {
    try {
      await this.d.audio.startCapture((f) => this.onMicFrame(f));
    } catch (err) {
      this.fail(`Microphone unavailable: ${err instanceof Error ? err.message : String(err)}`);
      return;
    }
    this.state.status = "live";
    this.keepAlive = setInterval(() => this.sendJSON({ type: "KeepAlive" }), KEEPALIVE_MS);
    this.emit();
    this.pumpNarration();
  }

  private onUserStartedSpeaking(): void {
    const now = this.d.now();
    const playing = this.d.audio.playingUntil() > now + BARGE_MARGIN_MS;
    if (playing && this.currentTurn) {
      // Barge-in: what was heard is the share of the reply's audio played so far.
      const heard = Math.max(0, Math.min(1, (now - this.currentTurn.firstAudioAt) / Math.max(this.currentTurn.audioMs, 1)));
      this.currentTurn.cut = true;
      const entry =
        this.currentAgentEntry ??
        [...this.state.transcript].reverse().find((e): e is Extract<TranscriptEntry, { role: "agent" }> => e.role === "agent" && e.turnId === this.currentTurn?.id) ??
        null;
      if (entry) {
        entry.cut = true;
        entry.heardChars = Math.floor(entry.text.length * heard);
      }
    }
    this.d.audio.interrupt();
    this.userSpokeSinceAgent = true;
    this.state.agentThinking = false;
    // A new reply turn starts with the next agent audio.
    this.currentTurn = null;
    this.currentAgentEntry = null;
    this.agentAudioDone = true;
    this.emit();
  }

  private onConversationText(msg: Extract<AgentServerMessage, { type: "ConversationText" }>): void {
    if (msg.role === "user") {
      this.lastUserText = msg.content;
      this.userSpokeSinceAgent = true;
      this.state.partial = "";
      this.state.transcript.push({ id: this.nextId++, role: "user", text: msg.content });
      this.emit();
      return;
    }
    const injected = this.injecting !== null && sameText(this.injecting.text, msg.content);
    if (injected) this.injectionAccepted();
    const live = this.currentTurn !== null && !this.agentAudioDone ? this.currentTurn : null;
    // Assistant text: one entry per agent utterance; an utterance may send several.
    if (!this.currentAgentEntry) {
      this.currentAgentEntry = {
        id: this.nextId++,
        role: "agent",
        text: msg.content,
        turnId: live?.id ?? -1,
        cut: false,
        heardChars: null,
        narration: injected || live?.kind === "narration",
      };
      this.state.transcript.push(this.currentAgentEntry);
    } else {
      this.currentAgentEntry.text = `${this.currentAgentEntry.text} ${msg.content}`.trim();
    }
    if (injected && live && live.kind === "followup") live.kind = "narration";
    this.emit();
  }

  private onAgentAudio(pcm: ArrayBuffer): void {
    const startsAt = this.d.audio.play(pcm);
    const ms = this.d.audio.chunkMs(pcm);
    if (!this.currentTurn || this.agentAudioDone) {
      // The first audio of a new agent utterance.
      const reply = this.userSpokeSinceAgent;
      const kind: TurnKind = reply
        ? "reply"
        : this.narrationAccepted
          ? "narration"
          : this.state.turns.length === 0
            ? "greeting"
            : "followup";
      const speechEndAt = reply ? this.lastVoiceAt : null;
      this.currentTurn = {
        id: this.nextId++,
        kind,
        reply,
        userText: reply ? this.lastUserText : "",
        speechEndAt,
        firstAudioAt: startsAt,
        clientMs: reply && speechEndAt !== null ? Math.max(0, Math.round(startsAt - speechEndAt)) : null,
        audioMs: 0,
        cut: false,
        deepgram: reply && this.pendingDg ? this.pendingDg : {},
      };
      if (reply) this.pendingDg = null;
      this.narrationAccepted = false;
      this.state.turns.push(this.currentTurn);
      if (this.currentAgentEntry && this.currentAgentEntry.turnId === -1) {
        this.currentAgentEntry.turnId = this.currentTurn.id;
        this.currentAgentEntry.narration ||= kind === "narration";
      }
      this.userSpokeSinceAgent = false;
      this.agentAudioDone = false;
      this.state.agentThinking = false;
    }
    this.currentTurn.audioMs += ms;
    this.emit();
  }

  private onLatencyReport(report: DeepgramLatency): void {
    // A turn's fields arrive as separate messages, starting with
    // ttt_token_latency (which repeats after a tool call) and ending with
    // total_latency; stt_latency streams on its own and is ignored here.
    for (const [k, v] of Object.entries(report)) {
      if (k === "type" || k === "stt_latency" || typeof v !== "number") continue;
      if (k === "ttt_token_latency" && this.dgBuffer.total_latency !== undefined) this.dgBuffer = {};
      (this.dgBuffer as Record<string, number>)[k] = v;
    }
    if (report.total_latency !== undefined) {
      const target = this.currentTurn;
      if (target && !this.agentAudioDone && target.reply && target.deepgram.total_latency === undefined) {
        target.deepgram = { ...this.dgBuffer };
      } else {
        this.pendingDg = { ...this.dgBuffer };
      }
      this.emit();
    }
  }

  // ── Tools ─────────────────────────────────────────────────────────────

  private onFunctionCallRequest(fns: FunctionCallItem[]): void {
    for (const fn of fns) {
      if (!fn.client_side) continue;
      const entry: ToolLogEntry = { id: fn.id, name: fn.name, args: fn.arguments, status: "running", startedAt: this.d.now() };
      this.state.tools.push(entry);
      this.emit();
      void this.d.tools.run(fn.name, fn.arguments).then((content) => {
        entry.ms = Math.round(this.d.now() - entry.startedAt);
        entry.result = content;
        if (this.cancelled.has(fn.id)) {
          entry.status = "cancelled";
        } else {
          entry.status = content.startsWith('{"error"') ? "error" : "ok";
          this.sendJSON({ type: "FunctionCallResponse", id: fn.id, name: fn.name, content });
        }
        this.emit();
      });
    }
  }

  // ── Narration ─────────────────────────────────────────────────────────

  /** Have the agent say `text` unprompted, after whatever it is saying now. */
  narrate(text: string): void {
    this.state.narrationQueue.push(text);
    this.emit();
    this.pumpNarration();
  }

  private pumpNarration(): void {
    if (this.state.status !== "live" || this.injecting || this.state.narrationQueue.length === 0) return;
    const text = this.state.narrationQueue[0];
    this.injecting = { text, tries: 1 };
    this.sendJSON({ type: "InjectAgentMessage", message: text, behavior: "queue" });
  }

  private onInjectionRefused(): void {
    if (!this.injecting) return;
    if (this.injecting.tries >= INJECT_MAX_TRIES) {
      this.state.warnings = [...this.state.warnings, `Gave up narrating: ${this.injecting.text}`];
      this.state.narrationQueue.shift();
      this.injecting = null;
      this.emit();
      this.pumpNarration();
      return;
    }
    const current = this.injecting;
    this.injectTimer = setTimeout(() => {
      if (this.injecting !== current || this.state.status !== "live") return;
      current.tries++;
      this.sendJSON({ type: "InjectAgentMessage", message: current.text, behavior: "queue" });
    }, INJECT_RETRY_MS);
  }

  private injectionAccepted(): void {
    this.state.narrationQueue.shift();
    this.injecting = null;
    this.narrationAccepted = true;
    queueMicrotask(() => this.pumpNarration());
  }
}

export function thinkLabel(grant: TokenGrant): string {
  let via = "Deepgram-managed";
  if (grant.think.url) {
    try {
      via = `custom endpoint ${new URL(grant.think.url).host}`;
    } catch {
      via = "custom endpoint";
    }
  }
  return `${grant.think.provider}/${grant.think.model} (${via}), speak ${grant.speak_model}`;
}

function sameText(a: string, b: string): boolean {
  const norm = (s: string) => s.toLowerCase().replace(/[^a-z0-9]+/g, " ").trim();
  const x = norm(a);
  const y = norm(b);
  return x === y || (y.length > 10 && x.startsWith(y)) || (x.length > 10 && y.startsWith(x));
}
