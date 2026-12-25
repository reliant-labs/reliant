// Copyright (c) 2025 Reliant Labs

/**
 * ActivityService's ListActivity and ListActivityFacets over a model-level
 * ObservabilityApi: the feed a test fake (test/observabilityFixtures.tsx)
 * answers, encoded on the wire so the console's generated hooks
 * (hooks/observability-queries.ts useActivity, useActivityFacets) and their
 * `select` mappers (activityApi.ts) decode it. Facets count every event the
 * fake's feed selects for the same request (model/activity.ts). The shop
 * pack's own ActivityService is the console scenario's (handlers/console.ts),
 * over the same events (model/activity.ts) and the same encoder.
 */

import type { MessageInitShape } from "@bufbuild/protobuf";
import { mockService, type MockHandlers } from "@reliantlabs/forge-web-runtime/mock-transport";

import {
  ActivityActorKind,
  ActivityService,
  type ActivityEventSchema,
  type ActivityTimeRange,
  type ListActivityFacetsRequest,
  type ListActivityFacetsResponseSchema,
  type ListActivityRequest,
} from "@/gen/controlplane/services/activity/v1/activity_pb";
import type { ActivityEvent, ActivityFacetCounts, ActivityFilters } from "@/services/controlPlane/observability/activityApi";

import { activityFacetCounts } from "../model/activity";
import type { ObservabilityApi } from "@/services/controlPlane/observability/ObservabilityApiContext";

import { msOf, msOfDuration, ts } from "./wire";

const KIND = { user: ActivityActorKind.USER, machine: ActivityActorKind.MACHINE, system: ActivityActorKind.SYSTEM, unknown: ActivityActorKind.UNSPECIFIED } as const;

/** One model event on the wire. */
export function wireActivityEvent(e: ActivityEvent): MessageInitShape<typeof ActivityEventSchema> {
  return {
    id: e.id,
    at: ts(e.atMs),
    actor: { ...e.actor, kind: KIND[e.actor.kind] },
    verb: e.verb,
    target: e.target,
    env: e.env ?? undefined,
    via: e.via,
    detail: e.detail,
    project: e.project,
  };
}

const KIND_NAME: Partial<Record<ActivityActorKind, ActivityFilters["actorKind"]>> = {
  [ActivityActorKind.USER]: "user",
  [ActivityActorKind.MACHINE]: "machine",
  [ActivityActorKind.SYSTEM]: "system",
};

/** An ActivityTimeRange in the model's terms: relative, absolute bounds either of which may be open, or unset (all time). */
export function activityWindowOf(range: ActivityTimeRange | undefined): ActivityFilters["window"] {
  const last = msOfDuration(range?.relative?.last);
  if (last) return { lastMs: last, endsAgoMs: msOfDuration(range?.relative?.endsAgo) };
  if (range?.start || range?.end) return { startMs: range.start ? msOf(range.start) : undefined, endMs: range.end ? msOf(range.end) : undefined };
  return undefined;
}

/** ActivityFacetCounts on the wire. */
export function wireActivityFacets(f: ActivityFacetCounts): MessageInitShape<typeof ListActivityFacetsResponseSchema> {
  const values = (list: ActivityFacetCounts["verbs"]) => list.map((v) => ({ value: v.value, count: BigInt(v.count) }));
  return {
    actors: f.actors.map((a) => ({ actor: { id: a.id, name: a.name, kind: KIND[a.kind] }, count: BigInt(a.count) })),
    verbs: values(f.verbs),
    targetKinds: values(f.targetKinds),
    vias: values(f.vias),
    truncated: f.truncated,
  };
}

/** A ListActivityRequest's (or ListActivityFacetsRequest's: the same fields) filters and window in the model's terms (activityApi.ts ActivityFilters). */
export function activityFiltersOf(req: ListActivityRequest | ListActivityFacetsRequest): ActivityFilters {
  const window = activityWindowOf(req.scope?.timeRange);
  return {
    actorId: req.actorId,
    actorKind: req.actorKind === undefined ? undefined : KIND_NAME[req.actorKind],
    verb: req.verb,
    targetKind: req.targetKind,
    targetId: req.targetId,
    via: req.via,
    query: req.query,
    verbs: [...req.verbs],
    targetKinds: [...req.targetKinds],
    window,
  };
}

export function activityHandlers(fixtures: Pick<ObservabilityApi, "listActivity">): MockHandlers {
  return mockService(ActivityService, {
    listActivity: async (req) => {
      const scope = req.scope;
      const res = await fixtures.listActivity({
        orgId: scope?.orgId ?? "",
        projectId: scope?.projectId,
        envIds: [...(scope?.envIds ?? [])],
        ...activityFiltersOf(req),
        pageSize: req.pageSize,
        pageToken: req.pageToken,
      });
      return { events: res.events.map(wireActivityEvent), nextPageToken: res.nextPageToken };
    },
    // Every page of the same request, counted.
    listActivityFacets: async (req) => {
      const scope = req.scope;
      const events: ActivityEvent[] = [];
      let pageToken = "";
      do {
        const page = await fixtures.listActivity({
          orgId: scope?.orgId ?? "",
          projectId: scope?.projectId,
          envIds: [...(scope?.envIds ?? [])],
          ...activityFiltersOf(req),
          pageSize: 500,
          pageToken,
        });
        events.push(...page.events);
        pageToken = page.nextPageToken;
      } while (pageToken);
      return wireActivityFacets(activityFacetCounts(events));
    },
  });
}
