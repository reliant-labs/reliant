// Copyright (c) 2026 Reliant Labs

/**
 * activityRequest: the console's filters on ListActivity's wire fields. Each
 * filter is sent only when set (unset does not filter), the window rides in
 * the scope's time_range (relative for a preset, absolute bounds either of
 * which may be open), and a page token never drops a filter.
 */

import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { describe, expect, it } from "vitest";

import {
  ActivityActorKind,
  ListActivityFacetsRequestSchema,
  ListActivityFacetsResponseSchema,
  ListActivityRequestSchema,
  ListMembershipActivityRequestSchema,
} from "@/gen/controlplane/services/activity/v1/activity_pb";

import { activityFacetsRequest, activityRequest, membershipActivityRequest, toActivityFacets } from "../activityApi";

const SCOPE = { orgId: "org-acme", projectId: "shop", envIds: ["env-prod"] };

const wire = (req: Parameters<typeof activityRequest>[0]) => create(ListActivityRequestSchema, activityRequest(req));

describe("activityRequest", () => {
  it("sends the scope alone when nothing filters: all time, every actor", () => {
    const req = wire(SCOPE);
    expect(req.scope?.orgId).toBe("org-acme");
    expect(req.scope?.projectId).toBe("shop");
    expect(req.scope?.envIds).toEqual(["env-prod"]);
    expect(req.scope?.timeRange).toBeUndefined();
    for (const field of ["actorId", "actorKind", "verb", "targetKind", "targetId", "via", "query"] as const) expect(req[field]).toBeUndefined();
    expect(req.verbs).toEqual([]);
    expect(req.targetKinds).toEqual([]);
  });

  it("sends the free text trimmed, and a blank one not at all", () => {
    expect(wire({ ...SCOPE, query: "  refund  " }).query).toBe("refund");
    expect(wire({ ...SCOPE, query: "   " }).query).toBeUndefined();
  });

  it("sends several verbs and target kinds as lists", () => {
    const req = wire({ ...SCOPE, verbs: ["promote", "rollback"], targetKinds: ["release", "token"] });
    expect([req.verbs, req.targetKinds, req.verb, req.targetKind]).toEqual([["promote", "rollback"], ["release", "token"], undefined, undefined]);
  });

  it("maps each filter onto its field", () => {
    const req = wire({ ...SCOPE, actorId: "u-maya", actorKind: "machine", verb: "promote", targetKind: "release", targetId: "v1.8.4", via: "cli" });
    expect([req.actorId, req.actorKind, req.verb, req.targetKind, req.targetId, req.via]).toEqual(["u-maya", ActivityActorKind.MACHINE, "promote", "release", "v1.8.4", "cli"]);
  });

  it("sends a preset as a relative window the server resolves", () => {
    const range = wire({ ...SCOPE, window: { lastMs: 7 * 86_400_000 } }).scope?.timeRange;
    expect(range?.relative?.last?.seconds).toBe(BigInt(7 * 86_400));
    expect(range?.relative?.endsAgo).toBeUndefined();
    expect(range?.start).toBeUndefined();
    expect(range?.end).toBeUndefined();
  });

  it("sends a custom range as absolute bounds, either open", () => {
    const start = Date.UTC(2026, 10, 17, 9);
    const end = Date.UTC(2026, 10, 18, 9);
    const both = wire({ ...SCOPE, window: { startMs: start, endMs: end } }).scope?.timeRange;
    expect(both?.start).toEqual(timestampFromMs(start));
    expect(both?.end).toEqual(timestampFromMs(end));
    expect(both?.relative).toBeUndefined();
    const from = wire({ ...SCOPE, window: { startMs: start } }).scope?.timeRange;
    expect(from?.start).toEqual(timestampFromMs(start));
    expect(from?.end).toBeUndefined();
  });

  it("keeps every filter on a later page", () => {
    const req = wire({ ...SCOPE, actorId: "u-maya", via: "cli", query: "refund", verbs: ["cut"], window: { lastMs: 3_600_000 }, pageSize: 50, pageToken: "p2" });
    expect([req.pageToken, req.pageSize, req.actorId, req.via, req.query, req.verbs, req.scope?.timeRange?.relative?.last?.seconds]).toEqual(["p2", 50, "u-maya", "cli", "refund", ["cut"], BigInt(3600)]);
  });

  it("names no project when the scope has none (the org's feed), never the empty one", () => {
    expect(wire({ orgId: "org-acme", envIds: [] }).scope?.projectId).toBeUndefined();
  });
});

describe("activityFacetsRequest", () => {
  it("asks ListActivityFacets with the feed's scope and filters, under the same fields", () => {
    const filters = { query: "refund", actorKind: "user" as const, verbs: ["promote"], targetKinds: ["release"], via: "cli", window: { lastMs: 86_400_000 } };
    const facets = create(ListActivityFacetsRequestSchema, activityFacetsRequest({ ...SCOPE, ...filters }));
    const feed = wire({ ...SCOPE, ...filters });
    expect(facets.scope).toEqual(feed.scope);
    expect([facets.query, facets.actorKind, facets.verbs, facets.targetKinds, facets.via]).toEqual([feed.query, feed.actorKind, feed.verbs, feed.targetKinds, feed.via]);
  });
});

describe("toActivityFacets", () => {
  it("maps each list with its counts, names an actor by id when it has no name, and drops one with no id", () => {
    const res = create(ListActivityFacetsResponseSchema, {
      actors: [
        { actor: { id: "u-maya", name: "maya", kind: ActivityActorKind.USER }, count: 7n },
        { actor: { id: "token-ci", kind: ActivityActorKind.MACHINE }, count: 2n },
        { count: 1n },
      ],
      verbs: [{ value: "promote", count: 5n }],
      targetKinds: [{ value: "release", count: 5n }],
      vias: [{ value: "cli", count: 4n }],
      truncated: true,
    });
    expect(toActivityFacets(res)).toEqual({
      actors: [
        { id: "u-maya", name: "maya", kind: "user", count: 7 },
        { id: "token-ci", name: "token-ci", kind: "machine", count: 2 },
      ],
      verbs: [{ value: "promote", count: 5 }],
      targetKinds: [{ value: "release", count: 5 }],
      vias: [{ value: "cli", count: 4 }],
      truncated: true,
    });
  });
});

describe("membershipActivityRequest", () => {
  const wireMembership = (req: Parameters<typeof membershipActivityRequest>[0]) => create(ListMembershipActivityRequestSchema, membershipActivityRequest(req));

  it("sends the org alone when nothing searches", () => {
    const req = wireMembership({ orgId: "org-acme", pageSize: 50 });
    expect([req.orgId, req.pageSize, req.query, req.timeRange]).toEqual(["org-acme", 50, undefined, undefined]);
  });

  it("sends the search trimmed and a preset as a relative window", () => {
    const req = wireMembership({ orgId: "org-acme", query: " carol ", window: { lastMs: 7 * 86_400_000 } });
    expect(req.query).toBe("carol");
    expect(req.timeRange?.relative?.last?.seconds).toBe(BigInt(7 * 86_400));
  });
});
