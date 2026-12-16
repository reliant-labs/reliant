// Copyright (c) 2026 Reliant Labs

/**
 * DEV-ONLY voice front-agent prototype: the Deepgram Voice Agent wire format.
 *
 * One WebSocket (wss://agent.deepgram.com/v1/agent/converse) carries the whole
 * call: binary linear16 mic audio up, binary linear16 agent audio down, JSON
 * control messages both ways. Verified against developers.deepgram.com
 * (2026-12-16): Settings, FunctionCallRequest/Response/Cancelled,
 * InjectAgentMessage (behavior default|queue|interrupt) and InjectionRefused,
 * UserStartedSpeaking, ConversationText, AgentThinking, AgentAudioDone,
 * LatencyReport, Error/Warning, KeepAlive.
 *
 * Everything the call needs is minted by control-plane's platform-api (POST
 * /api/dev/voice-proto/token, control-plane internal/voiceproto), which holds
 * the Deepgram key: a 60-second Deepgram grant, passed as the WebSocket
 * subprotocols ["bearer", <jwt>] (a browser cannot set an Authorization header
 * on a WebSocket; @deepgram/sdk does exactly this), and the think endpoint —
 * the LLM gateway's /v1/chat/completions with a call-scoped step key (one
 * model, a small budget, 30 minutes, billed to the user's org). No long-lived
 * key reaches the browser.
 *
 * The Voice Agent API sends NO interim user transcripts (ConversationText is
 * the confirmed turn only), so live partials come from an optional sidecar
 * Flux STT stream (/v2/listen) fed the same mic audio: FLUX_LISTEN_URL.
 */

export const DEEPGRAM_AGENT_URL = "wss://agent.deepgram.com/v1/agent/converse";

/** Mic audio: what both sockets are sent. */
export const INPUT_SAMPLE_RATE = 16000;
/** Agent audio: what the player is fed. */
export const OUTPUT_SAMPLE_RATE = 24000;

export function fluxListenUrl(opts: { eotThreshold: number; eagerEotThreshold: number }): string {
  const q = new URLSearchParams({
    model: "flux-general-en",
    encoding: "linear16",
    sample_rate: String(INPUT_SAMPLE_RATE),
    eot_threshold: String(opts.eotThreshold),
    eager_eot_threshold: String(opts.eagerEotThreshold),
  });
  return `wss://api.deepgram.com/v2/listen?${q.toString()}`;
}

/** The WebSocket subprotocols that carry a grant token. */
export function bearerProtocols(accessToken: string): string[] {
  return ["bearer", accessToken];
}

/** The think block platform-api hands out (control-plane internal/voiceproto.Think). */
export interface ThinkConfig {
  provider: string;
  model: string;
  url?: string;
  headers?: Record<string, string>;
}

/** POST /api/dev/voice-proto/token's answer (control-plane internal/voiceproto.TokenResponse). */
export interface TokenGrant {
  access_token: string;
  expires_in: number;
  /** Names the call: POST /api/dev/voice-proto/end revokes its think key. */
  call_id?: string;
  think: ThinkConfig;
  speak_model: string;
  think_expires_at?: string;
}

/** A function the agent may call, as Settings declares it. */
export interface AgentFunction {
  name: string;
  description: string;
  parameters: Record<string, unknown>;
  /** Hold the call until the user's turn is confirmed (side-effecting tools). */
  defer_until_eot?: boolean;
}

export interface TurnTuning {
  /** Flux end-of-turn confidence that confirms a turn (0.5–1.0; agent default 0.8). */
  eotThreshold: number;
  /** Flux eager end-of-turn: when the agent starts thinking speculatively (0.3–0.9, ≤ eot). */
  eagerEotThreshold: number;
  /** Hard turn end after this much silence. */
  eotTimeoutMs: number;
}

export const DEFAULT_TUNING: TurnTuning = { eotThreshold: 0.7, eagerEotThreshold: 0.4, eotTimeoutMs: 3000 };

export interface SettingsInput {
  think: ThinkConfig;
  speakModel: string;
  prompt: string;
  functions: AgentFunction[];
  tuning: TurnTuning;
  greeting?: string;
}

/** The Settings message, sent once after Welcome. */
export function buildSettings(input: SettingsInput): Record<string, unknown> {
  const think: Record<string, unknown> = {
    provider: { type: input.think.provider, model: input.think.model },
    prompt: input.prompt,
    functions: input.functions,
  };
  // The LLM gateway's OpenAI-compatible endpoint (provider open_ai): Deepgram
  // calls it, never a Deepgram-managed model.
  if (input.think.url) {
    think.endpoint = { url: input.think.url, headers: input.think.headers ?? {} };
  }
  const eager = Math.min(input.tuning.eagerEotThreshold, input.tuning.eotThreshold);
  return {
    type: "Settings",
    tags: ["reliant-voice-proto"],
    audio: {
      input: { encoding: "linear16", sample_rate: INPUT_SAMPLE_RATE },
      output: { encoding: "linear16", sample_rate: OUTPUT_SAMPLE_RATE, container: "none" },
    },
    agent: {
      listen: {
        provider: {
          type: "deepgram",
          model: "flux-general-en",
          version: "v2",
          eot_threshold: input.tuning.eotThreshold,
          eager_eot_threshold: eager,
          eot_timeout_ms: input.tuning.eotTimeoutMs,
        },
      },
      think,
      speak: { provider: { type: "deepgram", model: input.speakModel } },
      ...(input.greeting ? { greeting: input.greeting } : {}),
    },
  };
}

// ── Server → client messages the prototype reads ─────────────────────────

export interface FunctionCallItem {
  id: string;
  name: string;
  arguments: string;
  client_side: boolean;
}

export type AgentServerMessage =
  | { type: "Welcome"; request_id?: string }
  | { type: "SettingsApplied" }
  | { type: "UserStartedSpeaking" }
  | { type: "ConversationText"; role: "user" | "assistant"; content: string; conversational_behavior?: string }
  | { type: "AgentThinking"; content?: string }
  | { type: "AgentStartedSpeaking"; total_latency?: number; tts_latency?: number; ttt_latency?: number }
  | { type: "AgentAudioDone" }
  | { type: "FunctionCallRequest"; functions: FunctionCallItem[] }
  | { type: "FunctionCallCancelled"; functions: Array<{ id: string; name: string }> }
  | { type: "InjectionRefused" }
  | ({ type: "LatencyReport" } & Partial<Record<LatencyField, number>>)
  | { type: "Error"; description?: string; code?: string; message?: string }
  | { type: "Warning"; description?: string; code?: string; message?: string }
  | { type: string; [k: string]: unknown };

export type LatencyField =
  | "stt_latency"
  | "ttt_token_latency"
  | "ttt_text_latency"
  | "ttt_tool_latency"
  | "ttt_thinking_latency"
  | "tts_latency"
  | "total_latency";

/** Flux /v2/listen TurnInfo (the partials sidecar). */
export interface FluxTurnInfo {
  type: "TurnInfo";
  event: "Update" | "StartOfTurn" | "EagerEndOfTurn" | "TurnResumed" | "EndOfTurn" | string;
  turn_index: number;
  transcript: string;
}
