// Copyright (c) 2026 Reliant Labs

/**
 * The activity feed over a set of apps (hooks/appSet.tsx). ActivityService's
 * scope names one project (it has no `project_ids`), so the set's feed is
 * every member's feed merged newest first (mergedInfinite.ts), in the shape
 * useActivity answers: the feed component reads either unchanged. Every
 * member's feed carries the org-wide events too: each is listed once.
 *
 * Outside a set, or for a scope that names neither the set's app nor one of
 * its environments, it is useActivity itself.
 */

import { useMemo } from "react";

import { activityServiceKeys, activityServiceQueries } from "@/hooks/controlplane/activity-service-hooks_gen";
import { activityRequest, toActivityList, type ActivityEvent, type ActivityList } from "@/services/controlPlane/observability/activityApi";
import type { DeliveryScope } from "@/services/controlPlane/observability/deliveryTypes";
import { obsRetry, obsRetryDelay } from "@/services/controlPlane/observability/errors";

import { appOfEnvId, expandEnvIds, isMergedEnvId, qualify, useAppSet, type AppSetValue, type NameKind } from "./appSet";
import { useMergedInfinite, type MergeStream } from "./mergedInfinite";
import { ACTIVITY_PAGE_SIZE, useActivity } from "./observability-queries";

/**
 * The one-project scopes a set reads for `scope`: each member's (only its own
 * environments when the scope names some; a member with none of them has
 * nothing to say). Null: not a set read, the scope is read as it is.
 */
export function memberActivityScopes(set: AppSetValue | null, scope: DeliveryScope | null): DeliveryScope[] | null {
  if (!set || !scope) return null;
  const focus = scope.projectId === set.focus;
  if (!focus && !scope.envIds.some(isMergedEnvId)) return null;
  const envIds = expandEnvIds(set, scope.envIds);
  const apps = focus ? set.members.map((member) => member.app) : [scope.projectId ?? ""];
  const scopes: DeliveryScope[] = [];
  for (const app of apps) {
    const own = focus ? envIds.filter((id) => appOfEnvId(set, id) === app) : envIds;
    if (scope.envIds.length > 0 && own.length === 0) continue;
    scopes.push({ orgId: scope.orgId, projectId: app, envIds: own });
  }
  return scopes;
}

/** The target kinds whose label is a name the set qualifies when two members use it (appSet.tsx `naming`). */
const NAMED_TARGETS: Readonly<Record<string, NameKind>> = { release: "versions", service: "workloads", workload: "workloads", job: "workloads" };

/** `event` of `app` as the set shows it: its target's name `app/name` when another member uses that name. */
function inSet(set: AppSetValue | null, app: string, event: ActivityEvent): ActivityEvent {
  const kind = NAMED_TARGETS[event.target.kind];
  if (!kind || !event.target.label) return event;
  const label = qualify(set, kind, app, event.target.label);
  return label === event.target.label ? event : { ...event, target: { ...event.target, label } };
}

const newerFirst = (a: ActivityEvent, b: ActivityEvent) => a.atMs > b.atMs;
const eventId = (event: ActivityEvent) => event.id;
const activityPage = (events: ActivityEvent[], more: boolean): ActivityList => ({ events, nextPageToken: more ? "more" : "" });

/** useActivity, over the set in effect when the scope names it (module comment). */
export function useActivityFeed(scope: DeliveryScope | null, target: { kind?: string; id?: string } = {}, options: { enabled?: boolean } = {}) {
  const set = useAppSet();
  const scopes = useMemo(() => memberActivityScopes(set, scope), [set, scope]);
  const one = useActivity(scopes ? null : scope, target, options);
  const streams = useMemo<MergeStream<ActivityEvent>[]>(
    () =>
      (scopes ?? []).map((memberScope) => ({
        id: memberScope.projectId ?? "",
        fetch: async (pageToken, { client }) => {
          const req = activityRequest({ ...memberScope, targetKind: target.kind, targetId: target.id, pageSize: ACTIVITY_PAGE_SIZE, pageToken });
          const page = toActivityList(await client.fetchQuery(activityServiceQueries.listActivity(req)));
          return { items: page.events.map((event) => inSet(set, memberScope.projectId ?? "", event)), next: page.nextPageToken };
        },
      })),
    [scopes, target.kind, target.id, set]
  );
  const merged = useMergedInfinite({
    // Under the generated listActivity prefix, so activityKeys.root() re-reads it with every feed.
    queryKey: [...activityServiceKeys.listActivity.all, "app-set", scopes ?? [], target.kind ?? "", target.id ?? ""],
    streams,
    size: ACTIVITY_PAGE_SIZE,
    before: newerFirst,
    idOf: eventId,
    enabled: !!scopes && (options.enabled ?? true),
    staleTime: 30_000,
    retry: obsRetry,
    retryDelay: obsRetryDelay,
    page: activityPage,
  });
  // The feed reads pages, their events and the paging state: the merged answer has each, in the same shape.
  return scopes ? (merged as unknown as typeof one) : one;
}
