// Copyright (c) 2026 Reliant Labs

/**
 * Scores in the GenAI lens: control-plane's ScoresService (forge
 * docs/proposals/llm-agent-observability.md §6.1), read as the lens shows
 * them. A score is one judgment (a number, a pass/fail, a label or a text)
 * about one target (a span, a trace, a conversation, a model response or an
 * eval sample), from an end user's feedback, an LLM judge, a code evaluator,
 * a reviewer or the API. An end user's thumbs (the `ai_feedback` product
 * event) arrives as a boolean `user_feedback` score: 1 is up, 0 is down.
 *
 * A trace's view asks with its trace id and the conversation ids its spans
 * carry (ListScores), then files each score under the step it targets, the
 * whole trace, or the conversation. A score that names another trace of the
 * same conversation belongs to that trace's view, not this one.
 */

import { timestampMs } from "@bufbuild/protobuf/wkt";
import type { MessageInitShape } from "@bufbuild/protobuf";

import {
  ScoreSource,
  ScoreType,
  type ListScoresRequestSchema,
  type ListScoresResponse,
  type Score,
} from "@/gen/controlplane/services/scores/v1/scores_pb";
import type { ObsScope, Span } from "@/services/controlPlane/observability/types";

import { STEP_KEYS } from "./genaiTrace";

export type ScoreKind = "numeric" | "boolean" | "categorical" | "text" | "unknown";
export type ScoreSourceName = "user_feedback" | "llm_judge" | "code" | "human" | "api" | "unknown";
export type ScoreTarget = "span" | "trace" | "conversation" | "response" | "sample";

export interface ScoreView {
  id: string;
  name: string;
  kind: ScoreKind;
  /** A numeric score's number, or a boolean's 1 or 0. */
  value?: number;
  /** A categorical score's label. */
  label: string;
  /** A text score's text. */
  text: string;
  /** The value as a person reads it: "0.82", "Thumbs up", "pass", the text. */
  display: string;
  /** The rationale, from a judge or a reviewer. */
  comment: string;
  source: ScoreSourceName;
  /** A user id, token:<id>, or an evaluator's key. */
  author: string;
  target: ScoreTarget;
  traceId: string;
  spanId: string;
  conversationId: string;
  responseId: string;
  sampleId: string;
  timeMs?: number;
}

export const SCORE_SOURCE_LABEL: Record<ScoreSourceName, string> = {
  user_feedback: "User feedback",
  llm_judge: "LLM judge",
  code: "Code evaluator",
  human: "Reviewer",
  api: "API",
  unknown: "Unknown source",
};

const KIND_OF: Record<ScoreType, ScoreKind> = {
  [ScoreType.UNSPECIFIED]: "unknown",
  [ScoreType.NUMERIC]: "numeric",
  [ScoreType.BOOLEAN]: "boolean",
  [ScoreType.CATEGORICAL]: "categorical",
  [ScoreType.TEXT]: "text",
};

const SOURCE_OF: Record<ScoreSource, ScoreSourceName> = {
  [ScoreSource.UNSPECIFIED]: "unknown",
  [ScoreSource.USER_FEEDBACK]: "user_feedback",
  [ScoreSource.LLM_JUDGE]: "llm_judge",
  [ScoreSource.CODE]: "code",
  [ScoreSource.HUMAN]: "human",
  [ScoreSource.API]: "api",
};

/** A number for a person: up to two decimals, no trailing zeros. */
function formatScoreNumber(n: number): string {
  return Number.isInteger(n) ? String(n) : String(Number(n.toFixed(2)));
}

/** The value as a person reads it. A thumbs score reads as one. */
export function scoreDisplay(s: Pick<ScoreView, "kind" | "value" | "label" | "text" | "source">): string {
  switch (s.kind) {
    case "boolean":
      if (s.value === undefined) return "no value";
      if (s.source === "user_feedback") return s.value >= 1 ? "Thumbs up" : "Thumbs down";
      return s.value >= 1 ? "true" : "false";
    case "categorical":
      return s.label || "no label";
    case "text":
      return s.text || "no text";
    case "numeric":
      return s.value === undefined ? "no value" : formatScoreNumber(s.value);
    default:
      // An unknown type from a newer server: whatever it carries.
      return s.value !== undefined ? formatScoreNumber(s.value) : s.label || s.text || "no value";
  }
}

function targetOf(s: Score): ScoreTarget {
  if (s.spanId && s.traceId) return "span";
  if (s.traceId) return "trace";
  if (s.responseId) return "response";
  if (s.sampleId) return "sample";
  return "conversation";
}

/** One wire score as the lens reads it. */
export function toScoreView(s: Score): ScoreView {
  const kind = KIND_OF[s.type] ?? "unknown";
  const source = SOURCE_OF[s.source] ?? "unknown";
  const view: ScoreView = {
    id: s.id,
    name: s.name,
    kind,
    value: s.value,
    label: s.label,
    text: s.text,
    display: "",
    comment: s.comment,
    source,
    author: s.author,
    target: targetOf(s),
    traceId: s.traceId,
    spanId: s.spanId,
    conversationId: s.conversationId,
    responseId: s.responseId,
    sampleId: s.sampleId,
    timeMs: s.timestamp ? timestampMs(s.timestamp) : undefined,
  };
  view.display = scoreDisplay(view);
  return view;
}

/** A trace's scores, filed by what they target. */
export interface TraceScores {
  /** Scores of one step's span, by span id. */
  bySpan: ReadonlyMap<string, readonly ScoreView[]>;
  /** Scores of the whole trace, of a model response or an eval sample in it, or of a span it does not hold. */
  trace: readonly ScoreView[];
  /** Scores of the conversation the trace belongs to, not of this trace. */
  conversation: readonly ScoreView[];
  /** Every score above, oldest first. */
  all: readonly ScoreView[];
  /** More scores matched than one read returns. */
  truncated: boolean;
}

export const NO_SCORES: TraceScores = { bySpan: new Map(), trace: [], conversation: [], all: [], truncated: false };

/** ListScores' answer, filed for one trace and its spans. */
export function groupTraceScores(res: Pick<ListScoresResponse, "scores" | "truncated">, traceId: string, spans: readonly Span[]): TraceScores {
  const spanIds = new Set(spans.map((s) => s.spanId));
  const bySpan = new Map<string, ScoreView[]>();
  const trace: ScoreView[] = [];
  const conversation: ScoreView[] = [];
  const all: ScoreView[] = [];
  for (const wire of res.scores) {
    const score = toScoreView(wire);
    // Another trace of the same conversation: that trace's, not this one's.
    if (score.traceId && score.traceId !== traceId) continue;
    all.push(score);
    if (score.target === "span" && spanIds.has(score.spanId)) {
      const list = bySpan.get(score.spanId);
      if (list) list.push(score);
      else bySpan.set(score.spanId, [score]);
    } else if (score.traceId) {
      trace.push(score);
    } else if (score.target === "conversation") {
      conversation.push(score);
    } else {
      trace.push(score);
    }
  }
  return { bySpan, trace, conversation, all, truncated: res.truncated };
}

/** The most conversation ids one ListScores takes. */
export const MAX_SCORE_CONVERSATIONS = 50;

/** The gen_ai.conversation.id values a trace's spans carry, at most MAX_SCORE_CONVERSATIONS. */
export function conversationIdsOf(spans: readonly Span[]): string[] {
  const out = new Set<string>();
  for (const span of spans) {
    const id = span.attributes[STEP_KEYS.conversationId];
    if (id && id.length <= 256) out.add(id);
    if (out.size === MAX_SCORE_CONVERSATIONS) break;
  }
  return [...out].sort();
}

/** How far back a trace's scores are read: the traces' own retention, and ListScores' cap. */
export const SCORES_WINDOW_MS = 7 * 24 * 3_600_000;

/**
 * The ListScores request of one trace: its id and its conversations, in the
 * console's scope (org, project, environments, services), over the last
 * seven days as the server's clock reads them, so the key stays put.
 */
export function listTraceScoresRequest(scope: ObsScope, traceId: string, conversationIds: readonly string[]): MessageInitShape<typeof ListScoresRequestSchema> {
  return {
    scope: {
      orgId: scope.orgId,
      projectId: scope.projectId || undefined,
      ...(!scope.projectId && scope.projectIds?.length ? { projectIds: scope.projectIds } : {}),
      envIds: scope.envIds,
      timeRange: { relative: { last: { seconds: BigInt(SCORES_WINDOW_MS / 1000) } } },
    },
    traceId,
    conversationIds: [...conversationIds],
  };
}
