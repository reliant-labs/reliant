// Copyright (c) 2026 Reliant Labs

/**
 * AI sessions and users: ObservabilityService.ListAISessions (forge
 * obsquery.ListAISessions), one row per conversation (gen_ai.conversation.id)
 * or per user (user.id) over the AI spans in the window, with each group's
 * totals. Metadata only: no prompt, completion or tool argument is read.
 *
 * A row drills into its traces with two attribute filters, exactly as the
 * grouping reads the spans (AISessionSummary's DRILL-DOWN; forge
 * obsquery.AISessionBy.TraceFilters): a span carrying the row's key, and a
 * GenAI span. A user's row drills into that user's conversations with the
 * first alone, which keeps a conversation when any of its AI spans names the
 * user.
 */

import { timestampMs } from "@bufbuild/protobuf/wkt";

import type { AISessionSummary } from "@/gen/controlplane/services/observability/v1/observability_pb";

import { formatFilterToken } from "../obsFilters";
import type { AIGrouping } from "../obsSearch";
import { STEP_KEYS } from "./genaiTrace";

export interface AISessionRow {
  /** The conversation id, or the user id. */
  key: string;
  /** A user id the group's spans carry; under users, the key. */
  userId: string;
  users: number;
  conversations: number;
  firstSeenMs?: number;
  lastSeenMs?: number;
  traces: number;
  modelCalls: number;
  toolCalls: number;
  agentTurns: number;
  failed: number;
  inputTokens: number;
  outputTokens: number;
  cacheReadTokens: number;
  cacheWriteTokens: number;
  reasoningTokens: number;
  /** The reported cost in USD; undefined when no call reported one (never $0 for unknown). */
  costUsd?: number;
  /** How many model calls carried a cost: below modelCalls, the figure covers part of the spend. */
  costCalls: number;
  models: string[];
  modelCount: number;
}

export function toAISessionRow(s: AISessionSummary): AISessionRow {
  return {
    key: s.key,
    userId: s.userId,
    users: Number(s.users),
    conversations: Number(s.conversations),
    firstSeenMs: s.firstSeen ? timestampMs(s.firstSeen) : undefined,
    lastSeenMs: s.lastSeen ? timestampMs(s.lastSeen) : undefined,
    traces: Number(s.traces),
    modelCalls: Number(s.modelCalls),
    toolCalls: Number(s.toolCalls),
    agentTurns: Number(s.agentTurns),
    failed: Number(s.failed),
    inputTokens: Number(s.inputTokens),
    outputTokens: Number(s.outputTokens),
    cacheReadTokens: Number(s.cacheReadTokens),
    cacheWriteTokens: Number(s.cacheWriteTokens),
    reasoningTokens: Number(s.reasoningTokens),
    costUsd: s.costUsd,
    costCalls: Number(s.costCalls),
    models: [...s.models],
    modelCount: Number(s.modelCount),
  };
}

/** Whether a row's reported cost covers only some of its model calls. */
export function costIsPartial(row: Pick<AISessionRow, "costUsd" | "costCalls" | "modelCalls">): boolean {
  return row.costUsd !== undefined && row.costCalls < row.modelCalls;
}

/** The span attribute a row of each grouping is keyed by. */
function groupKeyOf(by: AIGrouping | undefined): string {
  return by === "users" ? STEP_KEYS.userId : STEP_KEYS.conversationId;
}

/** The attribute filter that keeps the spans carrying `key`, as a URL token (obsFilters.ts). */
export function aiKeyToken(by: AIGrouping | undefined, key: string): string {
  return formatFilterToken({ key: `span.attr.${groupKeyOf(by)}`, op: "eq", value: key });
}

/** The filter that keeps only traces with a GenAI span. */
export const GENAI_TRACE_TOKEN = formatFilterToken({ key: `span.attr.${STEP_KEYS.operation}`, op: "exists", value: "" });

/** A row's traces: the trace list narrowed to the row's key and to traces with a GenAI span. */
export function aiTraceTokens(by: AIGrouping | undefined, key: string): string[] {
  return [aiKeyToken(by, key), GENAI_TRACE_TOKEN];
}
