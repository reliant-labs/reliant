// Copyright (c) 2026 Reliant Labs

/**
 * The demo's ML story as the pack answers it (the ML fixture world,
 * model/ml/, served by handlers/ml.ts) and the org's ML entitlement
 * (handlers/organization.ts), asked through a real Connect client over the
 * shop pack's transport, read-only guard included: the story's key facts
 * hold, every answer names the same two clusters, nothing happens after the
 * page load, every answer survives protobuf binary, and a read outside the
 * pack is answered empty. Requesting access is refused, as every demo write
 * is. The forge tour's sample tells the same story under its own name.
 *
 * The world's referential integrity (every id any answer names resolves) is
 * mlWorld.test.ts's.
 */

import { toBinary, type DescMessage, type Message } from "@bufbuild/protobuf";
import { timestampMs, type Timestamp } from "@bufbuild/protobuf/wkt";
import { Code, createClient, type Client, type Transport } from "@connectrpc/connect";
import { afterAll, beforeAll, describe, expect, it } from "vitest";

import {
  GetMlFleetResponseSchema,
  GetMlStackResponseSchema,
  ListMlFindingsResponseSchema,
  ListMlInferenceServicesResponseSchema,
  ListMlModelsResponseSchema,
  ListMlRunsResponseSchema,
  MlComponentState,
  MlEarlyAccessService,
  MlFindingCategory,
  MlFindingSeverity,
  MlReleaseVerdict,
  MlRunState,
  MlSubjectKind,
} from "@/gen/controlplane/services/ml_early_access/v1/ml_early_access_pb";
import { OrganizationService } from "@/gen/controlplane/services/organization/v1/organization_pb";

import { createShopTransport, SHOP_READ_ONLY_MESSAGE } from "..";
import { BAD_GPU_INDEX, BAD_NODE, CLUSTERS, FINDINGS, IDLE_NODE, MODELS, POOLS, RELEASE_PROD, RUNS, SERVICES, VERSIONS } from "../model/ml/index";
import { DEMO_ORG, resetDemoNowForTests } from "../shopStory";

const NOW = Date.UTC(2026, 10, 10, 15, 0, 0);
const req = { orgId: DEMO_ORG };
const TRAIN = CLUSTERS.train.id;
const SERVE = CLUSTERS.serve.id;
const H100 = POOLS.h100.product;

/** Every timestamp in `value` (a message), with its path; a snooze's end is about the future by definition. */
function timestamps(value: unknown, out: { path: string; ms: number }[] = [], path = ""): { path: string; ms: number }[] {
  if (Array.isArray(value)) value.forEach((item, i) => timestamps(item, out, `${path}[${i}]`));
  else if (value && typeof value === "object") {
    if ((value as { $typeName?: string }).$typeName === "google.protobuf.Timestamp") out.push({ path, ms: timestampMs(value as Timestamp) });
    else for (const [key, item] of Object.entries(value)) if (key !== "snoozedUntil") timestamps(item, out, `${path}.${key}`);
  }
  return out;
}

let transport: Transport;
let ml: Client<typeof MlEarlyAccessService>;
let org: Client<typeof OrganizationService>;

beforeAll(() => {
  resetDemoNowForTests(NOW);
  transport = createShopTransport();
  ml = createClient(MlEarlyAccessService, transport);
  org = createClient(OrganizationService, transport);
});

afterAll(() => resetDemoNowForTests());

describe("the demo's ML story", () => {
  it("has ML enabled for shop's org, granted before now", async () => {
    const { features } = await org.getMyOrgEntitlements(req);
    expect(features).toHaveLength(1);
    expect(features[0]).toMatchObject({ feature: "ml", enabled: true });
    expect(timestampMs(features[0].grantedAt!)).toBeLessThan(NOW);
    expect(timestampMs(features[0].requestedAt!)).toBeLessThan(timestampMs(features[0].grantedAt!));
  });

  it("refuses a request for access, as every demo write", async () => {
    await expect(org.requestOrgEntitlement({ orgId: DEMO_ORG, feature: "ml" })).rejects.toMatchObject({ code: Code.PermissionDenied });
    await expect(org.requestOrgEntitlement({ orgId: DEMO_ORG, feature: "ml" })).rejects.toThrow(SHOP_READ_ONLY_MESSAGE);
  });

  it("shows two clusters, an H100 pool with ONE faulty GPU (Xid 79 on GPU 5), and an L4 pool with 2 idle GPUs", async () => {
    const fleet = await ml.getMlFleet(req);
    expect(fleet.clusters.map((c) => [c.id, c.provider])).toEqual([
      [TRAIN, "gke"],
      [SERVE, "eks"],
    ]);
    const h100 = fleet.pools.find((p) => p.id === POOLS.h100.id)!;
    expect(h100).toMatchObject({ clusterId: TRAIN, product: H100, nodeCount: 8, gpusTotal: 64, gpusFaulty: 1 });
    const { nodes } = await ml.getMlPool({ ...req, poolId: POOLS.h100.id });
    expect(nodes).toHaveLength(8);
    expect(nodes.every((n) => n.gpus === 8 && n.driverVersion.startsWith("550."))).toBe(true);

    expect(fleet.summary?.gpusFaulty).toBe(1);
    const worst = fleet.unhealthy[0];
    expect(worst).toMatchObject({ nodeId: `${TRAIN}/${BAD_NODE}`, findingId: FINDINGS.xid79 });
    expect(worst.reason).toMatch(/Xid 79: GPU has fallen off the bus/);
    expect(worst.subject).toMatchObject({ kind: MlSubjectKind.DEVICE, label: `${BAD_NODE} GPU ${BAD_GPU_INDEX}` });

    const l4 = fleet.pools.find((p) => p.id === POOLS.l4.id)!;
    expect(l4).toMatchObject({ clusterId: SERVE, product: "NVIDIA L4", gpusIdleAllocated: 2 });
    expect(fleet.topIdle.find((i) => i.nodeId === `${SERVE}/${IDLE_NODE}`)).toMatchObject({ gpus: 2, owner: "priya" });
    expect(fleet.pools.reduce((a, p) => a + p.gpusTotal, 0)).toBe(fleet.summary!.gpusTotal);
  });

  it("answers the deprecated GetMlMachines Unimplemented, as the service does", async () => {
    await expect(ml.getMlMachines(req)).rejects.toMatchObject({ code: Code.Unimplemented });
  });

  it("narrows to one cluster", async () => {
    const stack = await ml.getMlStack({ ...req, clusterId: TRAIN });
    expect(stack.clusters.map((c) => c.cluster?.id)).toEqual([TRAIN]);
    const { findings } = await ml.listMlFindings({ ...req, clusterId: TRAIN });
    expect(findings.length).toBeGreaterThan(0);
    expect(findings.every((f) => f.clusterIds.includes(TRAIN))).toBe(true);
    expect(findings.map((f) => f.id)).not.toContain(FINDINGS.idleNotebook);
  });

  it("finds the GPU Operator's DCGM exporter and Kueue adopted, installs JobSet and node-problem-detector, and has no Trainer on serve", async () => {
    const { clusters } = await ml.getMlStack(req);
    expect(clusters.map((c) => c.cluster?.id)).toEqual([TRAIN, SERVE]);
    const on = (cluster: string, key: string) => clusters.find((c) => c.cluster?.id === cluster)!.coverage.find((i) => i.key === key);
    expect(on(TRAIN, "accelerator-metrics")).toMatchObject({ state: MlComponentState.ADOPTED, version: "3.3.9-3.6.1", namespace: "gpu-operator" });
    expect(on(TRAIN, "accelerator-metrics")!.component).toMatch(/DCGM exporter \(GPU Operator v24\.9\.\d+\)/);
    expect(on(TRAIN, "queueing")).toMatchObject({ state: MlComponentState.ADOPTED, component: "Kueue", namespace: "kueue-system" });
    expect(on(TRAIN, "jobset")?.state).toBe(MlComponentState.INSTALLED);
    expect(on(TRAIN, "node-health")).toMatchObject({ state: MlComponentState.INSTALLED });
    expect(on(TRAIN, "node-health")!.component).toMatch(/node-problem-detector/);
    expect(on(TRAIN, "kubelet-tracing")?.state).toBe(MlComponentState.MISSING);
    expect(on(SERVE, "trainer")).toBeUndefined();
    expect(on(SERVE, "queueing")?.state).toBe(MlComponentState.NOT_APPLICABLE);
    for (const c of clusters) expect(c.discoverCommand).toBe(`reliant forge ml discover --cluster ${c.cluster!.id}`);
  });

  it("lists findings with the Xid-79 GPU first, the pod-start breakdown and kubelet tracing among them", async () => {
    const { findings } = await ml.listMlFindings(req);
    const known = new Set<string>(Object.values(FINDINGS));
    expect(findings.filter((f) => !known.has(f.id)).map((f) => f.id)).toEqual([]);
    const categories = findings.map((f) => f.category);
    expect(categories).toEqual([...categories].sort((a, b) => a - b));
    expect(findings[0]).toMatchObject({ id: FINDINGS.xid79, category: MlFindingCategory.HEALTH, severity: MlFindingSeverity.CRITICAL, clusterIds: [TRAIN] });
    expect(findings.find((f) => f.id === FINDINGS.idleNotebook)).toMatchObject({ category: MlFindingCategory.WASTE, clusterIds: [SERVE] });

    const start = findings.find((f) => f.id === FINDINGS.imagePull)!.startBreakdown!;
    expect(start.workload).toBe(SERVICES.prod.id);
    expect(start.stages.map((s) => s.stage)).toEqual(expect.arrayContaining(["scheduling", "image pull"]));
    expect(start.stages.every((s) => s.p50Seconds <= s.p95Seconds)).toBe(true);
    const tracing = findings.find((f) => f.id === FINDINGS.kubeletTracingOff)!;
    expect(tracing).toMatchObject({ category: MlFindingCategory.COVERAGE, severity: MlFindingSeverity.INFO });
    expect(tracing.clusterIds.sort()).toEqual([SERVE, TRAIN].sort());
  });

  it("runs: the v3 fine-tune degraded on 64 H100s, the v2 run that produced the served model, and the failed v1", async () => {
    const { runs } = await ml.listMlRuns(req);
    const known = new Set<string>(Object.values(RUNS).map((r) => r.id));
    expect(runs.filter((r) => !known.has(r.id)).map((r) => r.id)).toEqual([]);
    const run = (id: string) => runs.find((r) => r.id === id)!;
    expect(run(RUNS.v3.id)).toMatchObject({ name: RUNS.v3.name, state: MlRunState.DEGRADED, accelerators: 64, acceleratorProduct: H100, project: "shop", clusterIds: [TRAIN] });
    expect(run(RUNS.v3.id).restarts).toBeGreaterThan(0);
    const loss = run(RUNS.v3.id).objective!;
    expect(loss.key).toBe("val/loss");
    expect(loss.y.length).toBeGreaterThan(10);
    expect(loss.y.at(-1)!).toBeLessThan(loss.y[0]);
    expect(run(RUNS.v2.id).state).toBe(MlRunState.SUCCEEDED);
    expect(run(RUNS.v1.id).state).toBe(MlRunState.FAILED);
  });

  it("models: versions by sha256 digest, production on v2, which the v2 run produced and prod serves", async () => {
    const { models } = await ml.listMlModels(req);
    expect(models.map((m) => m.id)).toEqual([MODELS.support.id, MODELS.reranker.id]);
    expect(models[0]).toMatchObject({ name: MODELS.support.name, project: "shop", repository: MODELS.support.repository });
    expect(models[0].aliases.find((a) => a.name === "production")).toMatchObject({ versionId: VERSIONS.v2.id, env: "prod" });

    const { versions } = await ml.getMlModel({ ...req, modelId: MODELS.support.id });
    expect(versions.every((v) => /^sha256:[0-9a-f]{64}$/.test(v.digest))).toBe(true);
    expect(new Set(versions.map((v) => v.digest)).size).toBe(versions.length);
    const v1 = versions.find((v) => v.id === VERSIONS.v1.id)!;
    const v2 = versions.find((v) => v.id === VERSIONS.v2.id)!;
    expect(v2.digest).toBe(VERSIONS.v2.digest);
    expect(timestampMs(v2.createdAt!)).toBeGreaterThan(timestampMs(v1.createdAt!));
    expect(v2.runId).toBe(RUNS.v2.id);
    expect(v2.serving.map((s) => s.serviceId)).toContain(SERVICES.prod.id);
  });

  it("inference: vLLM serving v2 on the L4 pool in prod, its release check PASSED", async () => {
    const { services } = await ml.listMlInferenceServices(req);
    expect(services.map((s) => s.id)).toEqual([SERVICES.prod.id, SERVICES.staging.id, SERVICES.reranker.id]);
    const svc = services[0];
    expect(svc).toMatchObject({ env: "prod", clusterId: SERVE, poolId: POOLS.l4.id, modelVersionId: VERSIONS.v2.id, release: RELEASE_PROD, replicas: 4, verdict: MlReleaseVerdict.PASS });
    expect(svc.runtime).toMatch(/^vLLM /);
    expect(svc.ttftP95Ms).toBeGreaterThan(0);
    expect(svc.tokensPerSecond).toBeGreaterThan(0);
    expect(svc.kvCacheRatio).toBeGreaterThan(0);
  });

  it("names only its own clusters, tells nothing after now, and every answer survives the wire", async () => {
    const answers: [DescMessage, Message][] = [
      [GetMlFleetResponseSchema, await ml.getMlFleet(req)],
      [GetMlStackResponseSchema, await ml.getMlStack(req)],
      [ListMlFindingsResponseSchema, await ml.listMlFindings(req)],
      [ListMlRunsResponseSchema, await ml.listMlRuns(req)],
      [ListMlModelsResponseSchema, await ml.listMlModels(req)],
      [ListMlInferenceServicesResponseSchema, await ml.listMlInferenceServices(req)],
    ];
    const clusters = new Set<string>();
    JSON.stringify(
      answers.map(([, m]) => m),
      (k, v) => {
        if (k === "clusterId" && v) clusters.add(v as string);
        if (k === "clusterIds") for (const id of v as string[]) clusters.add(id);
        return typeof v === "bigint" ? String(v) : v;
      },
    );
    expect([...clusters].sort()).toEqual([SERVE, TRAIN].sort());
    for (const [schema, message] of answers) {
      expect(() => toBinary(schema, message)).not.toThrow();
      expect(timestamps(message).filter((t) => t.ms > NOW)).toEqual([]);
    }
  });

  it("answers another org's or another app's read empty", async () => {
    const foreign = { orgId: "org-someone-else" };
    expect((await ml.getMlFleet(foreign)).pools).toEqual([]);
    expect((await ml.listMlFindings(foreign)).findings).toEqual([]);
    expect((await org.getMyOrgEntitlements(foreign)).features).toEqual([]);
    expect((await ml.listMlRuns({ ...req, project: "not-shop" })).runs).toEqual([]);
    expect((await ml.listMlModels({ ...req, project: "not-shop" })).models).toEqual([]);
    expect((await ml.listMlRuns({ ...req, project: "shop" })).runs).toHaveLength((await ml.listMlRuns(req)).runs.length);
  });

  it("tells the same story for the forge tour's sample, every id prefixed", async () => {
    const sample = createClient(MlEarlyAccessService, createShopTransport({ app: "sample_shop", org: null, idPrefix: "sample_" }));
    const { runs } = await sample.listMlRuns({ orgId: "org-anyones", project: "sample_shop" });
    expect(runs).toHaveLength((await ml.listMlRuns(req)).runs.length);
    expect(runs.every((r) => r.project === "sample_shop" && r.id.startsWith("sample_") && r.clusterIds.every((c) => c.startsWith("sample_")))).toBe(true);
    const { models } = await sample.listMlModels({ orgId: "org-anyones", project: "sample_shop" });
    expect(models.map((m) => [m.id, m.project])).toEqual([
      [`sample_${MODELS.support.id}`, "sample_shop"],
      [`sample_${MODELS.reranker.id}`, "sample_shop"],
    ]);
    const stack = await sample.getMlStack({ orgId: "org-anyones", clusterId: `sample_${TRAIN}` });
    expect(stack.clusters.map((c) => c.cluster?.id)).toEqual([`sample_${TRAIN}`]);
  });
});
