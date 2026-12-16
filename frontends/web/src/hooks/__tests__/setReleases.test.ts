// Copyright (c) 2026 Reliant Labs

/**
 * A set of apps' releases from ONE ListReleases.projects answer
 * (release-queries.ts toSetReleases, qualifyReleases): each release names the
 * member that cut it, a pre-project release (project "") names the set's
 * owner once, and a version two members cut is shown `app/version`.
 */

import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { describe, expect, it } from "vitest";

import { DeployReleaseSchema } from "@/gen/controlplane/controlplane/v1/deploy_pb";
import { ListDeployReleasesResponseSchema } from "@/gen/controlplane/services/deploy/v1/deploy_pb";

import { qualifyReleases, setReleaseLimit, setReleaseOwner, toSetReleases } from "../release-queries";

const release = (id: string, project: string, version: string, at: number) => create(DeployReleaseSchema, { id, project, version, createdAt: timestampFromMs(at) });

const answer = create(ListDeployReleasesResponseSchema, {
  releases: [
    release("r1", "shop", "v1.8.3", 5),
    release("r2", "billing", "v1.8.3", 4),
    release("r3", "search", "v2.0.0", 6),
    release("r4", "", "v0.9.0", 1),
    // Not a member: a server that ignores `projects` answers the org's.
    release("r5", "ledger", "v3.0.0", 7),
  ],
});

describe("a set's releases in one read", () => {
  it("names each release's member, the pre-project ones the owner's once, newest first", () => {
    const releases = toSetReleases(answer, ["shop", "billing", "search"], "billing");
    expect(releases.map((r) => `${r.project}:${r.version}`)).toEqual(["search:v2.0.0", "shop:v1.8.3", "billing:v1.8.3", "billing:v0.9.0"]);
  });

  it("shows a version two members cut as app/version, any other as is", () => {
    const releases = qualifyReleases(toSetReleases(answer, ["shop", "billing", "search"], "shop"));
    expect(releases.map((r) => r.version)).toEqual(["v2.0.0", "shop/v1.8.3", "billing/v1.8.3", "v0.9.0"]);
  });

  it("owns the pre-project releases by the console's app when it is a member, else the first member", () => {
    expect(setReleaseOwner(["shop", "billing"], "billing")).toBe("billing");
    expect(setReleaseOwner(["shop", "billing"], "ledger")).toBe("shop");
  });

  it("reads as many releases as the members' own reads did, within the server's 500", () => {
    expect(setReleaseLimit(3)).toBe(150);
    expect(setReleaseLimit(12)).toBe(500);
  });
});
