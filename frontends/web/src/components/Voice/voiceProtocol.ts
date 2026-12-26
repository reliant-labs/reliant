// Copyright (c) 2026 Reliant Labs

/**
 * The browser side of control-plane's voice session (control-plane
 * internal/voicesession, `/v1/voice/session`).
 *
 * The browser talks ONLY to platform-api: one WebSocket carrying mic audio up
 * (linear16 16 kHz binary frames) and agent audio down (linear16 24 kHz),
 * plus JSON events both ways. The server runs the pipeline (Deepgram STT and
 * TTS on LiteLLM's pass-throughs, think on the LLM gateway) and holds every
 * key: the browser never connects to Deepgram or LiteLLM and never sees a
 * key. It authenticates with its own session token, passed as the
 * subprotocols ["bearer", <token>] (a browser cannot set a header on a
 * WebSocket).
 */

export const VOICE_SESSION_PATH = "/v1/voice/session";

/** Mic audio the server expects. */
export const INPUT_SAMPLE_RATE = 16000;
/** Agent audio the server sends. */
export const OUTPUT_SAMPLE_RATE = 24000;

/** ws(s)://<platform-api or the dev server's proxy>/v1/voice/session. A
 * relative base (forge sign-in's `/_api/@cp`) resolves against the page. */
export function voiceSessionUrl(base: string, page: string = globalThis.location?.href ?? "http://localhost/"): string {
  const u = new URL(base, page);
  u.protocol = u.protocol === "https:" ? "wss:" : "ws:";
  u.pathname = `${u.pathname.replace(/\/$/, "")}${VOICE_SESSION_PATH}`;
  u.search = "";
  u.hash = "";
  return u.toString();
}

/** The URL that picks a dropped session up again: the server ends (and bills) the old one and does not greet. */
export function resumeSessionUrl(url: string, sessionId: string | null): string {
  if (!sessionId) return url;
  const u = new URL(url);
  u.searchParams.set("resume", sessionId);
  return u.toString();
}

/** A line of the conversation so far, sent when a call reconnects. */
export interface HistoryLine {
  role: "user" | "assistant";
  content: string;
}

/** The server's bounds on settings.history; the newest lines are kept. */
const MAX_HISTORY_LINES = 60;
const MAX_HISTORY_CHARS = 24_000;

export function boundedHistory(lines: HistoryLine[]): HistoryLine[] {
  const kept: HistoryLine[] = [];
  let chars = 0;
  for (let i = lines.length - 1; i >= 0 && kept.length < MAX_HISTORY_LINES; i--) {
    chars += lines[i].content.length;
    if (chars > MAX_HISTORY_CHARS) break;
    kept.unshift(lines[i]);
  }
  return kept;
}

/** The WebSocket subprotocols that carry the session token. */
export function bearerProtocols(token: string | null): string[] {
  return token ? ["bearer", token] : [];
}

/** What a tool's result means for what may follow it (LightToolClass, as the socket spells it). */
export type ToolClass = "read" | "untrusted_read" | "action";

/** A tool the front agent may call (sent in settings; run in the browser). */
export interface AgentFunction {
  name: string;
  description: string;
  parameters: Record<string, unknown>;
  class?: ToolClass;
  /** Neither offered nor run after an untrusted_read result until the person speaks or types again. */
  withheldAfterUntrusted?: boolean;
  /** For a person: "Search Gmail". Not sent. */
  displayName?: string;
}

export interface TurnTuning {
  /** Flux end-of-turn confidence that confirms a turn (0.5–0.9). */
  eotThreshold: number;
  /** Flux eager end-of-turn: when the server starts thinking speculatively (0.3–0.9, ≤ eot). */
  eagerEotThreshold: number;
  /** Hard turn end after this much silence. */
  eotTimeoutMs: number;
}

export const DEFAULT_TUNING: TurnTuning = { eotThreshold: 0.7, eagerEotThreshold: 0.4, eotTimeoutMs: 3000 };

/** The first message the browser sends: what the server's agent says and can do. */
export function buildSettings(input: { prompt: string; functions: AgentFunction[]; tuning: TurnTuning; greeting?: string; history?: HistoryLine[] }) {
  return {
    type: "settings",
    prompt: input.prompt,
    tools: input.functions.map((f) => ({
      name: f.name,
      description: f.description,
      parameters: f.parameters,
      ...(f.class ? { class: f.class, withheld_after_untrusted: f.withheldAfterUntrusted ?? false } : {}),
    })),
    greeting: input.greeting ?? "",
    eot_threshold: input.tuning.eotThreshold,
    eager_eot_threshold: Math.min(input.tuning.eagerEotThreshold, input.tuning.eotThreshold),
    eot_timeout_ms: input.tuning.eotTimeoutMs,
    ...(input.history && input.history.length > 0 ? { history: boundedHistory(input.history) } : {}),
  };
}

/**
 * Why a session could not start (`error.code`; the socket then closes 1008
 * with the code as its reason). `unavailable` is worth retrying.
 */
export type SessionErrorCode = "credit_exhausted" | "spend_cap_reached" | "no_billing_org" | "concurrent_limit" | "unavailable";

/**
 * Why the SERVER ended a live call (`ended`; it speaks a short notice first,
 * then closes 1000). A hang-up by the person sends nothing.
 */
export type SessionEndReason = "credit_exhausted" | "spend_cap_reached" | "max_duration" | "metering_lost" | "recognition_lost" | ProviderEndReason;

/** The caller's own AI provider ended the call: its replies run on the account they connected. */
export type ProviderEndReason = "provider_limited" | "provider_signed_out" | "provider_refused" | "provider_unavailable";

/** The longest line `user_text` takes, in characters (code points). */
export const MAX_USER_TEXT_CHARS = 4000;

/** The server's default call length, when its session event names none. */
export const DEFAULT_MAX_SESSION_SECONDS = 1800;

/** Server → browser events (control-plane internal/voicesession session.go). */
export type ServerEvent =
  | {
      type: "session";
      session_id: string;
      think_model: string;
      think_tag: string;
      stt_model: string;
      tts_model: string;
      /** How long the server lets the call run. */
      max_session_seconds?: number;
      input_sample_rate?: number;
      output_sample_rate?: number;
      /** The session continues a dropped one (`?resume=`) and takes settings.history. Absent from an older server, which also takes no `user_text`. */
      resumed?: boolean;
    }
  | { type: "ready" }
  | { type: "user_partial"; text: string }
  | { type: "user_started"; text?: string }
  | { type: "eager"; turn_id: number; text: string }
  | { type: "resumed"; turn_id: number }
  | { type: "user_turn"; turn_id: number; text: string; eager: boolean; typed?: boolean; client_turn_id?: string }
  | { type: "agent_text"; turn_id: number; kind: string; text: string }
  | { type: "audio_start"; turn_id: number; kind: string }
  | { type: "tool_call"; turn_id: number; id: string; name: string; arguments: string }
  /** A call the server refused itself (untrusted text was just read): the model asks the person instead. Nothing to answer. */
  | { type: "tool_refused"; turn_id: number; id: string; name: string; reason: string }
  | { type: "agent_done"; turn_id: number }
  | { type: "barge_in"; turn_id: number }
  | { type: "turn_cut"; turn_id: number; heard: string; generated: string; played_ms: number }
  | ({ type: "latency"; turn_id: number; kind: string } & ServerLatency)
  | { type: "error"; message: string; code?: SessionErrorCode | "user_text_too_long"; client_turn_id?: string }
  | { type: "ended"; reason: SessionEndReason; message: string };

export interface ServerLatency {
  /** What streamed the reply, "model@provider" ("@reliant" on credits). */
  served_by?: string;
  eager_lead_ms?: number | null;
  eot_to_llm_first_token_ms?: number | null;
  eot_to_first_audio_sent_ms?: number | null;
  llm_first_token_to_audio_ms?: number | null;
  llm_total_ms?: number | null;
  llm_streamed?: boolean;
  tts_first_audio_before_llm_end?: boolean;
  /** Think, split: request sent vs end of turn (negative when eager), gateway time to headers, headers to first token. */
  eot_to_think_request_ms?: number | null;
  think_request_to_headers_ms?: number | null;
  think_headers_to_first_token_ms?: number | null;
}
