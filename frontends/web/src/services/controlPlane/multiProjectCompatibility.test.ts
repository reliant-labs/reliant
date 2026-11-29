// Copyright (c) 2026 Reliant Labs

import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { GetVulnerabilityPortfolioResponseSchema } from "@/gen/controlplane/services/vulnerability/v1/vulnerability_pb";
import { listChangesRequest } from "./changes/changesRequests";
import { changeOf } from "./changes/changesWire";
import { flakyRequest, runsRequest } from "./tests/wire";
import { portfolioOf, portfolioRequest } from "./vulnerabilities/wire";

// Aggregate pages can go away without retiring their shipped client contracts.
describe("deprecated multi-project client compatibility", () => {
  it("keeps test list scopes sorted and unique, without sending a single project too", () => {
    const request = { orgId: "org", project: "", projects: ["shop", "docs", "shop"], filters: {}, pageToken: "next" };
    for (const map of [runsRequest, flakyRequest]) {
      expect(map(request)).toMatchObject({ project: "", projects: ["docs", "shop"], pageToken: "next", orgId: "org" });
      expect(map({ orgId: null, project: "shop", filters: {} })).not.toHaveProperty("projects");
    }
  });

  it("retains changes project labels and multi-project serialization", () => {
    expect(listChangesRequest({ orgId: "org", projects: ["shop", "docs", "shop"] })).toMatchObject({ projects: ["docs", "shop"] });
    expect(changeOf({ project: "shop" }).project).toBe("shop");
    expect(changeOf({}).project).toBe("");
  });

  it("retains portfolio requests, results, and safe defaults for older servers", () => {
    expect(portfolioRequest({ orgId: "org", projects: ["shop", "docs", "shop"] })).toEqual({ orgId: "org", projects: ["shop", "docs"] });
    const result = portfolioOf(create(GetVulnerabilityPortfolioResponseSchema, {
      projects: [{ project: "shop", hasData: true, counts: { high: 2 }, environmentsCounted: 3 }],
      totals: { projects: 1, projectsWithData: 1, counts: { high: 2 } },
      truncated: true,
    }));
    expect(result.projects[0]).toMatchObject({ project: "shop", counts: { high: 2 }, environmentsCounted: 3 });
    expect(result.totals).toMatchObject({ projects: 1, projectsWithData: 1, counts: { high: 2 } });
    expect(result.truncated).toBe(true);
    expect(portfolioOf(create(GetVulnerabilityPortfolioResponseSchema)).totals).toMatchObject({ projects: 0, scanState: "none" });
  });
});
