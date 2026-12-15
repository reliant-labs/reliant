// Copyright (c) 2026 Reliant Labs

import { describe, expect, it } from "vitest";

import type { OrganizationUsage } from "@/services/controlPlane/observability/organizationUsageApi";

import type { SeveralApp } from "../Console/severalProjects";
import { projectUsage, usageTotals } from "./usageAggregateModel";

describe("aggregate usage with unpriced projects", () => {
  it("includes entirely unpriced projects in the selection's lower bound", () => {
    const usage = {
      points: [
        { category: "hosted_apps", groupKey: "shop", listEquivalentUsdNanos: 4_000_000_000n, unpricedDimensions: [] },
        { category: "hosted_other", groupKey: "blog", unpricedDimensions: ["build_cpu_milli"] },
      ],
    } as unknown as OrganizationUsage;
    const apps = [{ app: "shop" }, { app: "blog" }] as SeveralApp[];
    const rows = projectUsage(usage, apps);
    expect(rows.get("blog")?.total).toBeUndefined();
    expect(rows.get("blog")?.points[0].unpricedDimensions).toEqual(["build_cpu_milli"]);
    expect(usageTotals(rows)).toEqual({
      total: "≥ $4.00",
      byCategory: { hosted_apps: "$4.00", databases: null, static_hosting: null, hosted_other: "measured, not priced" },
    });
    expect(usageTotals(projectUsage(usage, [apps[1]]))?.total).toBe("measured, not priced");
    expect(usageTotals(new Map())).toBeUndefined();
  });
});
