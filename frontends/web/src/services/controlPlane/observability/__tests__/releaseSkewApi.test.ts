// Copyright (c) 2026 Reliant Labs

/**
 * The GetReleaseSkew wire mapping: one environment over a window relative to
 * the server's clock, the rows mapped field by field, a release the ledger
 * never promoted here kept as "no releases behind" (never 0, which would read
 * as live), and rates held to [0, 1]. It is a ClickHouse read, so it takes a
 * read slot.
 */

import { beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";

import { GetReleaseSkewResponseSchema } from "@/gen/controlplane/services/observability/v1/observability_pb";

import { getReleaseSkew, toReleaseSkew } from "../releaseSkewApi";
import { NO_READ_SLOT_RPCS, READ_SLOT_RPCS } from "../readSlots";

const client = { getReleaseSkew: vi.fn() };
vi.mock("../../client", () => ({ getControlPlaneClient: () => client }));

beforeEach(() => vi.clearAllMocks());

const response = () =>
  create(GetReleaseSkewResponseSchema, {
    envId: "env-prod",
    envName: "prod",
    liveRelease: "v3",
    liveSince: timestampFromMs(1_000_000),
    clients: [
      { release: "v3", sessions: 9n, requests: 120, share: 0.6, mismatchRate: 0, firstSeen: timestampFromMs(10_000), lastSeen: timestampFromMs(20_000), live: true, releasesBehind: 0 },
      { release: "v2", sessions: 3n, requests: 60, share: 0.3, skewedRequests: 30, mismatchRate: 0.5, lastSeen: timestampFromMs(15_000), releasesBehind: 1 },
      { release: "dev-build", sessions: 1n, requests: 5, share: 0.025, skewedRequests: 5, mismatchRate: 7 },
    ],
    backends: [{ service: "api", release: "v3", requests: 180, lastSeen: timestampFromMs(20_000) }],
    requests: 240,
    unattributedRequests: 40,
    mismatchRate: 0.25,
  });

describe("getReleaseSkew", () => {
  it("asks for one environment over a window relative to the server's clock", async () => {
    client.getReleaseSkew.mockResolvedValue(response());
    await getReleaseSkew({ orgId: "org-1", envId: "env-prod", lastMs: 3_600_000 });
    const req = client.getReleaseSkew.mock.calls[0][0];
    expect(req.scope.orgId).toBe("org-1");
    expect(req.scope.projectId).toBeUndefined();
    expect(req.scope.envIds).toEqual(["env-prod"]);
    expect(Number(req.scope.timeRange.relative.last.seconds)).toBe(3600);
  });

  it("takes a read slot", () => {
    expect(READ_SLOT_RPCS.has("getReleaseSkew")).toBe(true);
    expect(NO_READ_SLOT_RPCS.has("getReleaseSkew")).toBe(false);
  });
});

describe("toReleaseSkew", () => {
  it("maps the environment, its clients and its backends", () => {
    const skew = toReleaseSkew(response());
    expect(skew).toMatchObject({ envId: "env-prod", envName: "prod", liveRelease: "v3", liveSinceMs: 1_000_000, requests: 240, unattributedRequests: 40, mismatchRate: 0.25, truncated: false });
    expect(skew.clients[0]).toEqual({
      release: "v3", sessions: 9, requests: 120, share: 0.6, skewedRequests: 0, outdatedRequests: 0, mismatchRate: 0,
      firstSeenMs: 10_000, lastSeenMs: 20_000, live: true, releasesBehind: 0,
    });
    expect(skew.clients[1]).toMatchObject({ release: "v2", releasesBehind: 1, mismatchRate: 0.5, firstSeenMs: 0 });
    expect(skew.backends).toEqual([{ service: "api", release: "v3", requests: 180, lastSeenMs: 20_000 }]);
  });

  it("keeps a release the ledger never promoted here as unknown, and clamps a rate", () => {
    const dev = toReleaseSkew(response()).clients[2]!;
    expect(dev.releasesBehind).toBeNull();
    expect(dev.live).toBe(false);
    expect(dev.mismatchRate).toBe(1);
  });

  it("reads no live release when the ledger records none", () => {
    const res = response();
    res.liveRelease = "";
    res.liveSince = undefined;
    expect(toReleaseSkew(res)).toMatchObject({ liveRelease: "", liveSinceMs: null });
  });
});
