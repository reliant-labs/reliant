// Copyright (c) 2025 Reliant Labs

import { createClient } from "@connectrpc/connect";
import { afterEach, assert, expect, it } from "vitest";

import { BillingService, OrganizationUsageGroupBy } from "@/gen/controlplane/services/billing/v1/billing_pb";

import { createFixtureTransport } from "../../transport";
import { shopAppPack } from "../app";
import { SHOP_READ_ONLY_MESSAGE } from "../index";
import { DEMO_ORG, demoNow, resetDemoNowForTests } from "../shopStory";

afterEach(() => resetDemoNowForTests());

it.each([1, 18, 30])("reconciles shop's daily costs and month-to-date summaries on day %i", async (day) => {
  const transport = createFixtureTransport({
    pack: shopAppPack({ now: Date.UTC(2026, 10, day, 15, 30) }),
    now: demoNow,
    readOnly: true,
    readOnlyMessage: SHOP_READ_ONLY_MESSAGE,
  });
  const cost = await createClient(BillingService, transport).getProjectCost({ projectId: "shop" });
  const dailyTotal = cost.daily.reduce((total, entry) => {
    const usdNanos = entry.list?.usdNanos;
    assert.isDefined(usdNanos);
    return total + usdNanos;
  }, 0n);

  expect(cost.daily).not.toHaveLength(0);
  expect(cost.monthToDateList!.usdNanos).toBe(dailyTotal);
  // No allowances or caps alter the list price in this fixture.
  expect(cost.allowances).toEqual([]);
  expect(cost.caps).toEqual([]);
  expect(cost.monthToDate!.usdNanos).toBe(dailyTotal);
});

it("splits the hosted usage by project when asked, and keeps the org's own categories unattributed", async () => {
  const transport = createFixtureTransport({ pack: shopAppPack({ now: Date.UTC(2026, 10, 18, 15, 30) }), now: demoNow, readOnly: true, readOnlyMessage: SHOP_READ_ONLY_MESSAGE });
  const billing = createClient(BillingService, transport);
  const usage = await billing.listOrganizationUsage({ orgId: DEMO_ORG, groupBy: OrganizationUsageGroupBy.PROJECT });
  expect(usage.groupBy).toBe(OrganizationUsageGroupBy.PROJECT);
  const keys = (category: string) => new Set(usage.points.filter((point) => point.category === category).map((point) => point.groupKey));
  expect(keys("hosted_apps")).toEqual(new Set(["shop"]));
  expect(keys("databases")).toEqual(new Set(["shop"]));
  expect(keys("managed_llm")).toEqual(new Set([""]));
  expect(keys("observability")).toEqual(new Set([""]));
  // Grouped or not, a category's total is the same partition.
  const plain = await billing.listOrganizationUsage({ orgId: DEMO_ORG });
  const sum = (points: typeof usage.points, category: string) => points.filter((p) => p.category === category).reduce((n, p) => n + (p.listEquivalentUsdNanos ?? 0n), 0n);
  expect(sum(usage.points, "hosted_apps")).toBe(sum(plain.points, "hosted_apps"));
});
