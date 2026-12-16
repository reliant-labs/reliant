// Copyright (c) 2026 Reliant Labs

/** A set's GetProjectCost (hooks/projectCostSet.ts): the members' answers added up in the one-app shape. */

import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { GetProjectCostResponseSchema, ProjectCostAmountSchema } from "@/gen/controlplane/services/billing/v1/billing_pb";
import type { LiveEnv } from "@/services/forge/live";

import { mergedEnvId, mergeLiveEnvs, type AppSetValue } from "../appSet";
import { mergeProjectCosts, sumCostAmounts } from "../projectCostSet";

const env = (project: string, name: string): LiveEnv => ({ id: `${project}-${name}`, name, project, kind: "persistent", holds: [] }) as unknown as LiveEnv;

function setOf(byApp: { app: string; envs: LiveEnv[] }[]): AppSetValue {
  const naming = { workloads: new Map(), versions: new Map() };
  const merged = mergeLiveEnvs("shop", byApp, naming);
  return {
    focus: "shop",
    members: byApp.map(({ app }) => ({ app, name: app, key: `p-${app}`, projectId: `p-${app}` })),
    beyondCap: 0,
    appOfEnv: merged.appOfEnv,
    membersOfEnv: merged.membersOfEnv,
    liveView: {} as never,
    naming,
  };
}

const usd = (dollars: number | undefined, basis = "estimated") => create(ProjectCostAmountSchema, { usdNanos: dollars === undefined ? undefined : BigInt(dollars * 1e9), basis });

describe("sumCostAmounts", () => {
  it("adds measured figures, keeps one basis, and is a floor when a member has none", () => {
    expect(sumCostAmounts([usd(2), usd(3)])).toMatchObject({ usdNanos: 5_000_000_000n, basis: "estimated", lowerBound: false });
    expect(sumCostAmounts([usd(2), undefined])).toMatchObject({ usdNanos: 2_000_000_000n, lowerBound: true });
    expect(sumCostAmounts([usd(2, "invoiced"), usd(1, "estimated")])?.basis).toBe("estimated");
    expect(sumCostAmounts([usd(undefined), usd(undefined)])?.usdNanos).toBeUndefined();
    expect(sumCostAmounts([undefined, undefined])).toBeUndefined();
  });
});

describe("mergeProjectCosts", () => {
  it("sums the members, puts each row in the set's environment, and names a shared workload app/name", () => {
    const set = setOf([
      { app: "shop", envs: [env("shop", "prod")] },
      { app: "blog", envs: [env("blog", "prod")] },
    ]);
    const answer = (app: string, dollars: number) =>
      create(GetProjectCostResponseSchema, {
        monthToDate: usd(dollars),
        monthToDateList: usd(dollars, "list"),
        daily: [{ category: "compute", environmentId: `${app}-prod`, list: usd(dollars, "list") }],
        drivers: [
          { deploymentId: `${app}-api`, deploymentName: "api", environmentId: `${app}-prod`, environmentName: "prod", list: usd(dollars, "list"), share: 1 },
          { deploymentId: `${app}-only`, deploymentName: `${app}-only`, environmentId: `${app}-prod`, environmentName: "prod", list: usd(0, "list"), share: 0 },
        ],
      });
    const merged = mergeProjectCosts(set, [
      { app: "shop", data: answer("shop", 3) },
      { app: "blog", data: answer("blog", 1) },
    ]);
    expect(merged.monthToDate?.usdNanos).toBe(4_000_000_000n);
    expect(merged.daily.map((day) => day.environmentId)).toEqual([mergedEnvId("prod"), mergedEnvId("prod")]);
    // In the server's order (cost, then environment, then deployment id), as one app's are.
    expect(merged.drivers.map((d) => [d.deploymentName, d.share])).toEqual([
      ["shop/api", 0.75],
      ["blog/api", 0.25],
      ["blog-only", 0],
      ["shop-only", 0],
    ]);
    // One answer is itself.
    const one = answer("shop", 3);
    expect(mergeProjectCosts(null, [{ app: "shop", data: one }])).toBe(one);
  });
});
