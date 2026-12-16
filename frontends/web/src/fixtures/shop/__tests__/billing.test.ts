// Copyright (c) 2025 Reliant Labs

import { createClient } from "@connectrpc/connect";
import { afterEach, assert, expect, it } from "vitest";

import { timestampFromMs } from "@bufbuild/protobuf/wkt";

import { orgPlanLabel } from "@/components/Orgs/orgPlan";
import { PlanTier } from "@/gen/controlplane/controlplane/v1/shared_pb";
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

function billingClient(now = Date.UTC(2026, 10, 18, 15, 30)) {
  const pack = shopAppPack({ now });
  return createClient(BillingService, createFixtureTransport({ pack, now: demoNow, readOnly: true, readOnlyMessage: SHOP_READ_ONLY_MESSAGE }));
}

it("puts Acme on Compute M, a Pro plan as control-plane's pricing.yaml tiers it, so the org menu reads Pro", async () => {
  const billing = billingClient();
  const { subscription } = await billing.getCurrentUserComputeSubscription({});
  expect(subscription?.plan?.name).toBe("Compute M");
  expect(orgPlanLabel(subscription, DEMO_ORG)).toBe("Pro");
  const tiers = Object.fromEntries((await billing.listPlans({})).plans.map((plan) => [plan.id, plan.tier]));
  expect(tiers).toMatchObject({ plan_compute_s2: PlanTier.STARTER, plan_compute_m: PlanTier.PRO, plan_compute_l: PlanTier.PRO, plan_compute_xl: PlanTier.ENTERPRISE });
});

it("keeps the storage pool inside what the org has, its used bytes the counted rows' sum", async () => {
  const { pool, products } = await billingClient().getStorageUsage({});
  const counted = products.filter((p) => p.countsTowardPool).reduce((sum, p) => sum + (p.bytesNow ?? 0n), 0n);
  expect(pool!.usedBytes).toBe(counted);
  expect(pool!.usedBytes).toBeLessThanOrEqual(pool!.includedGib * 2n ** 30n);
});

it("spends about the Reliant AI the overview and GetLLMSpend report, over 30 days", async () => {
  const now = Date.UTC(2026, 10, 18, 15, 30);
  const billing = billingClient(now);
  const usage = await billing.listOrganizationUsage({ start: timestampFromMs(now - 30 * 86_400_000), end: timestampFromMs(now) });
  const llm = usage.points.filter((p) => p.category === "managed_llm").reduce((sum, p) => sum + Number(p.actualChargesUsdNanos ?? 0n) / 1e9, 0);
  const { overview } = await billing.getCurrentUserReliantOverview({});
  const reported = Number(overview!.currentPeriodSpendCents) / 100;
  expect(Math.abs(llm - reported) / reported).toBeLessThan(0.15);
});
