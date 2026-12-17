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

import { ActivityActorKind, ListActivityRequestSchema } from "@/gen/controlplane/services/activity/v1/activity_pb";

import { activityRequest } from "../activityApi";

const SCOPE = { orgId: "org-acme", projectId: "shop", envIds: ["env-prod"] };

const wire = (req: Parameters<typeof activityRequest>[0]) => create(ListActivityRequestSchema, activityRequest(req));

describe("activityRequest", () => {
  it("sends the scope alone when nothing filters: all time, every actor", () => {
    const req = wire(SCOPE);
    expect(req.scope?.orgId).toBe("org-acme");
    expect(req.scope?.projectId).toBe("shop");
    expect(req.scope?.envIds).toEqual(["env-prod"]);
    expect(req.scope?.timeRange).toBeUndefined();
    for (const field of ["actorId", "actorKind", "verb", "targetKind", "targetId", "via"] as const) expect(req[field]).toBeUndefined();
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
    const req = wire({ ...SCOPE, actorId: "u-maya", via: "cli", window: { lastMs: 3_600_000 }, pageSize: 50, pageToken: "p2" });
    expect([req.pageToken, req.pageSize, req.actorId, req.via, req.scope?.timeRange?.relative?.last?.seconds]).toEqual(["p2", 50, "u-maya", "cli", BigInt(3600)]);
  });

  it("names no project when the scope has none (the org's feed), never the empty one", () => {
    expect(wire({ orgId: "org-acme", envIds: [] }).scope?.projectId).toBeUndefined();
  });
});
