// Copyright (c) 2026 Reliant Labs

/**
 * The shop pack's AI reads, on the wire: ObservabilityService.ListAISessions
 * and ScoresService.ListScores over the support assistant's story
 * (model/aiAssistant.ts). The assistant's traces themselves ride the
 * telemetry reads (GetTrace, ListTraces) through withAiAssistant.
 *
 * Kept out of observabilityHandlers on purpose: a component test that serves
 * its own fake through ObservabilityFixtures answers these reads itself, or
 * gets Unimplemented, an older control plane's answer.
 */

import { create } from "@bufbuild/protobuf";

import { AISessionGrouping, ListAISessionsResponseSchema, ObservabilityService, type ListAISessionsRequest } from "@/gen/controlplane/services/observability/v1/observability_pb";
import { ListScoresResponseSchema, ScoreSchema, ScoresService, type ListScoresRequest } from "@/gen/controlplane/services/scores/v1/scores_pb";

import { aiScores, aiSessionRows } from "../model/aiAssistant";
import { modelScope } from "./observability";
import { instantOf, msOf, type PackClock } from "./wire";

/** ListAISessions' default and largest page (the proto's). */
const DEFAULT_PAGE = 25;
const MAX_PAGE = 100;

export function aiAssistantHandlers({ clock }: { clock: PackClock }) {
  return {
    [`${ObservabilityService.typeName}/ListAISessions`]: async (req: ListAISessionsRequest) => {
      const now = instantOf(clock);
      const scope = modelScope(req.scope, clock);
      const rows = aiSessionRows(now, {
        window: scope.window,
        byUser: req.groupBy === AISessionGrouping.AI_SESSION_GROUPING_USER,
        key: req.key,
        failedOnly: req.failedOnly ?? false,
        filters: scope.filters,
      });
      const size = Math.min(req.pageSize > 0 ? req.pageSize : DEFAULT_PAGE, MAX_PAGE);
      const from = Number(req.pageToken.replace(/^ai:/, "")) || 0;
      return create(ListAISessionsResponseSchema, {
        sessions: rows.slice(from, from + size),
        nextPageToken: from + size < rows.length ? `ai:${from + size}` : "",
        effectiveTimeRange: { start: { seconds: BigInt(Math.floor(scope.window.startMs / 1000)) }, end: { seconds: BigInt(Math.floor(scope.window.endMs / 1000)) } },
      });
    },
    [`${ScoresService.typeName}/ListScores`]: async (req: ListScoresRequest) => {
      const now = instantOf(clock);
      const conversations = new Set(req.conversationIds);
      const range = req.scope?.timeRange;
      const startMs = range?.relative ? now - Number(range.relative.last?.seconds ?? 0n) * 1000 : msOf(range?.start);
      const endMs = range?.relative ? now : msOf(range?.end) || now;
      const scores = aiScores(now)
        .map((s) => create(ScoreSchema, s))
        .filter((s) => (req.traceId && s.traceId === req.traceId) || (s.conversationId && conversations.has(s.conversationId)))
        .filter((s) => !req.name || s.name === req.name)
        .filter((s) => {
          const at = msOf(s.timestamp);
          return at >= startMs && at < endMs;
        })
        .sort((a, b) => msOf(a.timestamp) - msOf(b.timestamp));
      const limit = req.limit > 0 ? req.limit : 1000;
      return create(ListScoresResponseSchema, { scores: scores.slice(0, limit), truncated: scores.length > limit });
    },
  };
}
