// Copyright (c) 2026 Reliant Labs

/**
 * React Query hooks for the GenAI lens, the AI sessions view and the review
 * inbox: a trace's scores (ScoresService.ListScores), the AI sessions and
 * users lists (ObservabilityService.ListAISessions), and the annotation
 * queues the caller reviews (ScoresService's queue rpcs), all on their
 * generated hooks.
 *
 * All are newer than the rest of the console's reads, so an older control
 * plane answers Unimplemented. That is an answer, never retried: the lens
 * shows no scores, and the sessions view and the inbox say the server cannot
 * list them.
 */

import { useCallback, useMemo } from "react";
import { Code, ConnectError } from "@connectrpc/connect";

import type { ListAISessionsResponse } from "@/gen/controlplane/services/observability/v1/observability_pb";
import { AISessionGrouping } from "@/gen/controlplane/services/observability/v1/observability_pb";
import type { ListAnnotationQueuesResponse, ListScoresResponse } from "@/gen/controlplane/services/scores/v1/scores_pb";
import { useListAISessions } from "@/hooks/controlplane/observability-service-hooks_gen";
import { useDecideAnnotationItem, useListAnnotationQueues, useListScores, useNextAnnotationItem } from "@/hooks/controlplane/scores-service-hooks_gen";
import { keepPreviousInOrg } from "@/lib/orgScope";
import { relativeWindow, wireScope } from "@/services/controlPlane/observability/api";
import { obsErrorMessage, obsRetry, obsRetryDelay } from "@/services/controlPlane/observability/errors";
import { obsCall } from "@/services/controlPlane/observability/obsInterceptors";
import type { ObsScope, Span } from "@/services/controlPlane/observability/types";
import { rangeMs, readRange, type RangePreset } from "@/services/controlPlane/observability/window";

import { toAISessionRow, type AISessionRow } from "@/components/Forge/Observability/genai/aiSessions";
import { toReviewQueue, type ReviewQueue } from "@/components/Forge/Observability/genai/annotationQueues";
import { conversationIdsOf, groupTraceScores, listTraceScoresRequest, type TraceScores } from "@/components/Forge/Observability/genai/scores";
import type { LensScores } from "@/components/Forge/Observability/genai/ScoresList";
import type { AIGrouping } from "@/components/Forge/Observability/obsSearch";

const obsRead = () => obsCall();

/** The request of a read that is disabled because there is no scope yet: it is never sent. */
const NO_SCOPE: ObsScope = { orgId: "", envIds: [], filters: [] };

/** Whether a failure is a control plane without the rpc (an older release). */
export function isUnimplemented(error: unknown): boolean {
  return error instanceof ConnectError && error.code === Code.Unimplemented;
}

/** obsRetry, but an rpc the server does not have is an answer. */
function newerRpcRetry(failureCount: number, error: unknown): boolean {
  return !isUnimplemented(error) && obsRetry(failureCount, error);
}

/**
 * The scores of one trace and of the conversations its spans carry, filed by
 * what they target. Off for a platform-scoped read (ScoresScope names no
 * platform) and until the trace's spans are in.
 */
export function useTraceScores(scope: ObsScope | null, traceId: string, spans: readonly Span[], enabled = true) {
  const conversationIds = useMemo(() => conversationIdsOf(spans), [spans]);
  const select = useCallback((res: ListScoresResponse): TraceScores => groupTraceScores(res, traceId, spans), [traceId, spans]);
  return useListScores(listTraceScoresRequest(scope ?? NO_SCOPE, traceId, conversationIds), {
    select,
    enabled: enabled && !!scope && !scope.platformScope && !!traceId && spans.length > 0,
    staleTime: 30_000,
    meta: { traceScoresOrgId: scope?.orgId, traceScoresTraceId: traceId },
    retry: newerRpcRetry,
    retryDelay: obsRetryDelay,
    callOptions: obsRead,
  });
}

/** A trace-scores read as the lens shows it. */
export function lensScoresOf(query: { data?: TraceScores; error: unknown; isLoading: boolean }): LensScores {
  if (query.data) return { state: "ready", scores: query.data };
  if (query.error) return isUnimplemented(query.error) ? { state: "unsupported" } : { state: "failed", message: obsErrorMessage(query.error) };
  return query.isLoading ? { state: "loading" } : { state: "unsupported" };
}

/**
 * The scores of one conversation (an annotation item whose target is a
 * conversation): every score that names it, filed as the lens files them.
 */
export function useConversationScores(scope: ObsScope | null, conversationId: string) {
  const select = useCallback((res: ListScoresResponse): TraceScores => groupTraceScores(res, "", []), []);
  return useListScores(listTraceScoresRequest(scope ?? NO_SCOPE, "", conversationId ? [conversationId] : []), {
    select,
    enabled: !!scope && !scope.platformScope && !!conversationId,
    staleTime: 30_000,
    retry: newerRpcRetry,
    retryDelay: obsRetryDelay,
    callOptions: obsRead,
  });
}

/**
 * The annotation queues the caller reviews (ListAnnotationQueues with
 * reviewing): the review inbox. One environment in scope narrows the read to
 * it; several are narrowed here, since the rpc names at most one. A control
 * plane without the rpc answers Unimplemented, never retried.
 */
export function useReviewQueues(scope: ObsScope | null) {
  const envIds = scope?.envIds ?? [];
  const envKey = envIds.join(",");
  const select = useCallback(
    (res: ListAnnotationQueuesResponse): ReviewQueue[] => {
      const wanted = new Set(envKey ? envKey.split(",") : []);
      return res.queues.filter((q) => wanted.size === 0 || wanted.has(q.environmentId)).map(toReviewQueue);
    },
    [envKey]
  );
  return useListAnnotationQueues(
    { orgId: scope?.orgId ?? "", environmentId: envIds.length === 1 ? envIds[0] : "", reviewing: true },
    {
      select,
      enabled: !!scope?.orgId && !scope.platformScope,
      staleTime: 15_000,
      placeholderData: keepPreviousInOrg(scope?.orgId ?? null),
      retry: newerRpcRetry,
      retryDelay: obsRetryDelay,
      callOptions: obsRead,
    }
  );
}

/**
 * Taking and deciding items: writes, so never retried, and their failures are
 * the inbox's to say (a refusal is a sentence there, not a toast).
 */
export function useReviewNext() {
  return useNextAnnotationItem({ meta: { silenceErrorToast: true }, retry: false });
}

export function useReviewDecide() {
  return useDecideAnnotationItem({ meta: { silenceErrorToast: true }, retry: false });
}

export interface AISessionsFilters {
  range: RangePreset;
  by: AIGrouping | undefined;
  failedOnly: boolean;
  /** The page shown: a next_page_token from the URL. Absent: the first page. */
  pageToken?: string;
}

export const AI_SESSIONS_PAGE_SIZE = 25;

export interface AISessionsPage {
  rows: AISessionRow[];
  nextPageToken: string;
}

function toAISessionsPage(res: ListAISessionsResponse): AISessionsPage {
  return { rows: res.sessions.map(toAISessionRow), nextPageToken: res.nextPageToken };
}

/**
 * One page of the AI sessions (or users) list, the group seen last first. The
 * window is the preset, relative to the server's clock, capped at the traces'
 * seven days; the page token is bound to the filters, not to the window.
 */
export function useAISessions(scope: ObsScope | null, filters: AISessionsFilters) {
  const window = relativeWindow(rangeMs(readRange(filters.range, "traces")));
  return useListAISessions(
    {
      scope: wireScope(scope ?? NO_SCOPE, window),
      groupBy: filters.by === "users" ? AISessionGrouping.AI_SESSION_GROUPING_USER : AISessionGrouping.AI_SESSION_GROUPING_CONVERSATION,
      failedOnly: filters.failedOnly || undefined,
      pageSize: AI_SESSIONS_PAGE_SIZE,
      pageToken: filters.pageToken ?? "",
    },
    {
      select: toAISessionsPage,
      enabled: !!scope && !scope.platformScope,
      staleTime: 15_000,
      // A page change keeps the page shown until the next arrives; another org's never.
      placeholderData: keepPreviousInOrg(scope?.orgId ?? null),
      retry: newerRpcRetry,
      retryDelay: obsRetryDelay,
      callOptions: obsRead,
    }
  );
}
