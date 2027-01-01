// Copyright (c) 2026 Reliant Labs

/**
 * Tasks' reads, and how fresh they are.
 *
 * Every read names its org and waits for it. A write made in this tab re-reads
 * every WorkService read at once (the generated hooks). What an agent or
 * another person did shows on the next focus, or within LIVE_REFRESH_MS while
 * the tab is in view: there is no push stream for tasks.
 */

import { useEffect, useMemo } from "react";

import type { WorkGoal, WorkLane, WorkTag } from "@/gen/reliant/v1/work_pb";
import { useListWorkGoalsInfinite, useListWorkLanes, useListWorkTags } from "@/hooks/work-service-hooks_gen";

/** How stale a task page in view can be for someone else's change. */
export const LIVE_REFRESH_MS = 30_000;

/** The options every read of changing work takes. */
export const LIVE = {
  staleTime: 10_000,
  refetchInterval: LIVE_REFRESH_MS,
  refetchIntervalInBackground: false,
  refetchOnWindowFocus: true,
} as const;

const NO_LANES: WorkLane[] = [];

/** The org's lanes, in board order. */
export function useLanes(orgId: string) {
  const q = useListWorkLanes({ orgId }, { ...LIVE, enabled: !!orgId });
  const lanes = useMemo(() => (q.data ? [...q.data.lanes].sort((a, b) => a.position - b.position) : NO_LANES), [q.data]);
  const byId = useMemo(() => new Map(lanes.map((lane) => [lane.id, lane])), [lanes]);
  return { lanes, byId, isPending: q.isPending, error: q.error, refetch: q.refetch };
}

/** The org's tags, by id. */
export function useTags(orgId: string) {
  const q = useListWorkTags({ orgId }, { ...LIVE, enabled: !!orgId });
  const byId = useMemo(() => new Map<string, WorkTag>((q.data?.tags ?? []).map((tag) => [tag.id, tag])), [q.data]);
  return { tags: q.data?.tags ?? [], byId };
}

/**
 * Every goal of the org, closed ones included: the tree needs all of them, so
 * the pages are read to the last one. `tagId` narrows it (with descendants).
 */
export function useGoals(orgId: string, { tagId }: { tagId?: string } = {}) {
  const q = useListWorkGoalsInfinite(
    { orgId, includeClosed: true, pageSize: 200, ...(tagId ? { tagId } : {}) },
    { ...LIVE, enabled: !!orgId },
  );
  const { hasNextPage, isFetchingNextPage, isError, fetchNextPage } = q;
  useEffect(() => {
    if (hasNextPage && !isFetchingNextPage && !isError) void fetchNextPage();
  }, [hasNextPage, isFetchingNextPage, isError, fetchNextPage]);
  const goals = useMemo<WorkGoal[]>(() => q.data?.pages.flatMap((page) => page.goals) ?? [], [q.data]);
  const byId = useMemo(() => new Map(goals.map((goal) => [goal.id, goal])), [goals]);
  return { goals, byId, isPending: q.isPending, error: q.error, refetch: q.refetch };
}

/** A goal and every goal under it. */
export function withDescendants(goals: readonly WorkGoal[], id: string): Set<string> {
  const out = new Set([id]);
  for (let grew = true; grew; ) {
    grew = false;
    for (const goal of goals) {
      if (!out.has(goal.id) && out.has(goal.parentGoalId)) {
        out.add(goal.id);
        grew = true;
      }
    }
  }
  return out;
}
