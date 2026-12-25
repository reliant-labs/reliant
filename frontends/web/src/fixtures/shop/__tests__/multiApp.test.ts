// Copyright (c) 2026 Reliant Labs
import { createClient } from "@connectrpc/connect";
import { beforeEach, describe, expect, it } from "vitest";

import { DeployAttemptState } from "@/gen/controlplane/controlplane/v1/deploy_pb";
import { DeployService } from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import { ObservabilityService, WorkloadHealth } from "@/gen/controlplane/services/observability/v1/observability_pb";
import { TestsService } from "@/gen/controlplane/services/tests/v1/tests_pb";
import { ProjectService } from "@/gen/reliant/v1/project_pb";

import { createFixtureTransport } from "../../transport";
import { SHOP_SERVE } from "..";
import { groupWorldPack } from "../groupWorld";
import { DEMO_ORG, demoNow, resetDemoNowForTests } from "../shopStory";

const transport = () => createFixtureTransport({ ...SHOP_SERVE, pack: groupWorldPack() });

describe("the group world (multi-app pack)", () => {
  beforeEach(() => resetDemoNowForTests(Date.UTC(2026, 10, 18, 15, 30)));

  it("lists every app's environments org-wide, and one app's for a read naming it", async () => {
    const deploy = createClient(DeployService, transport());
    const all = await deploy.listEnvironments({ orgId: DEMO_ORG });
    expect(all.environments.map((e) => `${e.project}/${e.name}`).sort()).toEqual(
      ["billing", "search", "shop"].flatMap((p) => ["dev", "prod", "staging"].map((n) => `${p}/${n}`)),
    );
    expect(new Set(all.environments.map((e) => e.id)).size).toBe(9);
    const billing = await deploy.listEnvironments({ orgId: DEMO_ORG, project: "billing" });
    expect(billing.environments.map((e) => e.project)).toEqual(["billing", "billing", "billing"]);
    expect((await deploy.listEnvironments({ orgId: DEMO_ORG, project: "ledger" })).environments).toEqual([]);
  });

  it("answers an environment's status from its own app", async () => {
    const deploy = createClient(DeployService, transport());
    const all = await deploy.listEnvironments({ orgId: DEMO_ORG });
    const prodOf = (app: string) => all.environments.find((e) => e.project === app && e.name === "prod")!;
    const status = await deploy.getStatus({ environmentId: prodOf("search").id, orgId: DEMO_ORG });
    expect(status.deployments.length).toBeGreaterThan(0);
    expect(status.deployments.every((d) => d.deployment?.environmentId === prodOf("search").id)).toBe(true);
  });

  it("merges releases across apps by plural project", async () => {
    const deploy = createClient(DeployService, transport());
    const res = await deploy.listReleases({ orgId: DEMO_ORG, projects: ["shop", "billing", "ledger"] });
    expect(new Set(res.releases.map((r) => r.project))).toEqual(new Set(["shop", "billing"]));
  });

  it("tells each app's story: a deploy in flight (billing), a crash-looping worker (search)", async () => {
    const deploy = createClient(DeployService, transport());
    const running = (await deploy.listDeployAttempts({ project: "billing", limit: 20 })).attempts.filter((a) => a.state === DeployAttemptState.RUNNING);
    expect(running).toHaveLength(1);
    expect((await deploy.listDeployAttempts({ project: "shop", limit: 20 })).attempts.some((a) => a.state === DeployAttemptState.RUNNING)).toBe(false);
    const obs = createClient(ObservabilityService, transport());
    const workloads = await obs.listWorkloads({ scope: { orgId: DEMO_ORG, projectIds: ["shop", "search"] } });
    const bad = workloads.workloads.filter((w) => w.health === WorkloadHealth.CRASH_LOOPING);
    expect(bad.map((w) => w.workload)).toEqual(["worker"]);
    expect(workloads.workloads.some((w) => w.envName === "prod" && w.health === WorkloadHealth.HEALTHY)).toBe(true);
  });

  it("orders a merged list newest first, as the server orders the union", async () => {
    const tests = createClient(TestsService, transport());
    const runs = (await tests.listTestRuns({ projects: ["shop", "billing", "search"] })).runs;
    const started = runs.map((r) => Number(r.startedAt?.seconds ?? 0n));
    expect(new Set(runs.map((r) => r.project)).size).toBeGreaterThan(1);
    expect(started).toEqual([...started].sort((a, b) => b - a));
  });

  it("rolls the tests portfolio up over the named projects only", async () => {
    const tests = createClient(TestsService, transport());
    const res = await tests.getTestPortfolio({ projects: ["shop", "billing", "search", "ledger"] });
    expect(res.projects.map((p) => p.project).sort()).toEqual(["billing", "ledger", "search", "shop"]);
    expect(res.totals?.projects).toBe(4);
  });

  it("lists the group and its four projects in the catalog", async () => {
    const projects = createClient(ProjectService, transport());
    const catalog = await projects.listProjectsWithApps({});
    const names = catalog.projects.map((p) => p.project?.name);
    expect(names).toEqual(expect.arrayContaining(["shop", "billing", "search", "ledger"]));
    expect(demoNow()).toBeGreaterThan(0);
  });
});
