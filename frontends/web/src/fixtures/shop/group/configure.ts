// Copyright (c) 2026 Reliant Labs

/**
 * The group world's configure story (fixtures/shop/groupWorld.ts): per-app
 * tweaks (multiApp.ts groupTweak, registered when this module loads) and
 * overlays for reads the multi-app scenario does not route (`overlays`).
 * Both worlds load it: one app (shop, all its services) and the split group.
 *
 *   usage     GetProjectCost lists its drivers in the server's order (cost,
 *             then environment id, then deployment id: control-plane
 *             internal/orgcosts/project.go). In the split world each app pays
 *             for the services it runs: shop's month cut by SPLIT_KEEP, so the
 *             group's month is shop's whole one. `ledger` deploys nothing in
 *             this world (groupWorld.ts), so it has no cost to read.
 *   domains   a hostname belongs to one app: billing's and search's are
 *             `billing.example.com`… In the split world each binds the
 *             service its app runs.
 */

import { create, isMessage } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";

import { BillingService, GetProjectCostResponseSchema, type GetProjectCostRequest, type GetProjectCostResponse, type ProjectCostAmount, type ProjectCostDriver } from "@/gen/controlplane/services/billing/v1/billing_pb";
import { DomainService, type ListDomainsResponse } from "@/gen/controlplane/services/domain/v1/domain_pb";

import { serverDriverOrder } from "@/hooks/projectCostSet";

import { defineFixturePack, type FixturePack } from "../../transport";
import { billingScenarioHandlers } from "../handlers/billing";
import { serve } from "../handlers/serve";
import { GROUP_APPS, groupTweak, SPLIT_KEEP, type GroupApp } from "../multiApp";

const appOf = (name: string) => GROUP_APPS.find((app) => app.app === name);

const scaled = (amount: ProjectCostAmount | undefined, k: number): ProjectCostAmount | undefined =>
  amount && { ...amount, usdNanos: amount.usdNanos === undefined ? undefined : BigInt(Math.round(Number(amount.usdNanos) * k)) };
const scaledNanos = (value: bigint | undefined, k: number) => (value === undefined ? undefined : BigInt(Math.round(Number(value) * k)));

/**
 * The shop sample's month (`base`, unprefixed ids) as `app` pays it, under
 * its own ids: the drivers of the services it runs (`keep`), each
 * environment's daily cost in the share those drivers have of it (an
 * environment no driver names stays shop's), the month's figures in its
 * share of the whole.
 */
function costOf(base: GetProjectCostResponse, app: GroupApp, keep: (name: string) => boolean): GetProjectCostResponse {
  const own = (id: string) => (id ? `${app.prefix}${id}` : id);
  const list = (drivers: readonly ProjectCostDriver[]) => drivers.reduce((sum, driver) => sum + Number(driver.list?.usdNanos ?? 0n), 0);
  const kept = base.drivers.filter((driver) => keep(driver.deploymentName));
  const whole = list(base.drivers);
  const share = whole > 0 ? list(kept) / whole : app.app === "shop" ? 1 : 0;
  const envShare = (environmentId: string) => {
    const all = base.drivers.filter((driver) => driver.environmentId === environmentId);
    if (all.length === 0) return app.app === "shop" ? 1 : 0;
    const total = list(all);
    return total > 0 ? list(all.filter((driver) => keep(driver.deploymentName))) / total : 0;
  };
  const monthList = Number(scaled(base.monthToDateList, share)?.usdNanos ?? 0n);
  const days = (rows: GetProjectCostResponse["daily"]) =>
    rows.flatMap((day) => {
      const k = envShare(day.environmentId);
      return k > 0 ? [{ ...day, environmentId: own(day.environmentId), list: scaled(day.list, k) }] : [];
    });
  return {
    ...base,
    monthToDate: scaled(base.monthToDate, share),
    monthToDateList: scaled(base.monthToDateList, share),
    samePointLastPeriod: scaled(base.samePointLastPeriod, share),
    lastPeriod: scaled(base.lastPeriod, share),
    last24h: scaled(base.last24h, share),
    allowanceShare: scaled(base.allowanceShare, share),
    forecast: base.forecast && {
      ...base.forecast,
      amount: scaled(base.forecast.amount, share),
      list: scaled(base.forecast.list, share),
      lowUsdNanos: scaledNanos(base.forecast.lowUsdNanos, share),
      highUsdNanos: scaledNanos(base.forecast.highUsdNanos, share),
    },
    daily: days(base.daily),
    lastPeriodDaily: days(base.lastPeriodDaily),
    drivers: kept.map((driver) => ({
      ...driver,
      deploymentId: own(driver.deploymentId),
      environmentId: own(driver.environmentId),
      // Of the month's list total, as the server's share is.
      share: monthList > 0 ? Number(driver.list?.usdNanos ?? 0n) / monthList : 0,
    })),
  };
}

/** The service each split app's domains bind (module comment). */
const SPLIT_SERVES: Readonly<Record<string, string>> = { billing: "inventory", search: "worker" };

/**
 * shop's month with `inventory` among its drivers (the shop sample bills
 * none): what billing pays for in the split world. Cloned from prod's
 * `worker`, so its ids and environment are shop's own.
 */
function withInventory(answer: GetProjectCostResponse): GetProjectCostResponse {
  const worker = answer.drivers.find((driver) => driver.deploymentName === "worker");
  if (!worker || answer.drivers.some((driver) => driver.deploymentName === "inventory")) return answer;
  const inventory: ProjectCostDriver = {
    ...worker,
    deploymentName: "inventory",
    deploymentId: worker.deploymentId.replace(/worker$/, "inventory"),
    list: scaled(worker.list, 0.65),
    previousUsdNanos: scaledNanos(worker.previousUsdNanos, 0.65),
    share: worker.share * 0.65,
  };
  return { ...answer, drivers: [...answer.drivers, inventory] };
}

const withServerOrder = (answer: GetProjectCostResponse): GetProjectCostResponse => ({ ...answer, drivers: [...answer.drivers].sort(serverDriverOrder) });

// A hostname is one app's: billing's are billing.example.com and so on (module comment).
groupTweak(
  DomainService,
  "ListDomains",
  (app, answer, _method, { split }) => {
    const res = answer as ListDomainsResponse;
    const own = (hostname: string) => hostname.replace(/(^|\.)shop\.example\./, `$1${app.app}.example.`);
    const runs = SPLIT_SERVES[app.app];
    for (const domain of res.domains) {
      domain.hostname = own(domain.hostname);
      for (const record of domain.requiredRecords) record.name = own(record.name);
      if (domain.binding) {
        domain.binding.redirectTo &&= own(domain.binding.redirectTo);
        if (split && runs && domain.binding.target) domain.binding.target = runs;
      }
    }
    return answer;
  },
  (app) => app.app !== "shop",
);

/** The shop sample's own GetProjectCost (handlers/billing.ts), before any app's ids. */
async function shopSampleCost(req: GetProjectCostRequest): Promise<GetProjectCostResponse> {
  const handler = (billingScenarioHandlers() as Record<string, (req: unknown) => unknown>)[`${BillingService.typeName}/GetProjectCost`]!;
  const answer = await handler({ ...req, projectId: "shop" });
  return isMessage(answer, GetProjectCostResponseSchema) ? answer : create(GetProjectCostResponseSchema, answer as never);
}

export function overlays({ split }: { split: boolean }): FixturePack[] {
  return [
    defineFixturePack({
      name: "group-world-configure",
      scenario: {
        ...serve(BillingService, {
          getProjectCost: async (req) => {
            const app = appOf(req.projectId);
            // ledger deploys nothing here (module comment); in one app's world only shop is hosted.
            if (!app || (!split && app.app !== "shop")) throw new ConnectError("no hosted project", Code.NotFound);
            const keep = (split && SPLIT_KEEP[app.app]) || (() => true);
            return withServerOrder(costOf(withInventory(await shopSampleCost(req)), app, keep));
          },
        }),
      },
    }),
  ];
}
