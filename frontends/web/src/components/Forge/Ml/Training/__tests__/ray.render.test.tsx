// Copyright (c) 2026 Reliant Labs

import "@/components/Forge/Ml/__tests__/jsdomShims";

/**
 * Training over KubeRay runs, as control-plane's ListMlRuns / GetMlRun return
 * them (internal/mltraining, no proto change): one run per RayJob and one per
 * standalone RayCluster, observed and UNTRACKED; the phase's orchestrator (and
 * the deprecated run-level one) "RayJob" / "RayCluster"; attempts are the Ray
 * clusters, world size one head plus the workers; params `ray.version` and
 * `ray.submission_mode`; no node ids, pod-start breakdown, steps, metrics or
 * recovery stages. The first suite's wire shapes are written by hand to that
 * contract (a TrainJob run beside them for contrast); the second renders the
 * real k3d recording in ./recorded/ray (control-plane#5119, README.md there).
 * Every figure a Ray run never has must read "not collected for Ray runs",
 * never 0 or an empty chart.
 */

import { fromJson, type JsonValue } from "@bufbuild/protobuf";
import { Code, ConnectError, createRouterTransport, type Transport } from "@connectrpc/connect";
import { cleanup, render, screen, within } from "@testing-library/react";
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { GetMlRunResponseSchema, ListMlRunsResponseSchema, MlEarlyAccessService } from "@/gen/controlplane/services/ml_early_access/v1/ml_early_access_pb";
import { OrganizationService } from "@/gen/controlplane/services/organization/v1/organization_pb";
import { createAppQueryClient } from "@/lib/query-client";
import { createTransportScope, TransportScopeProvider } from "@/lib/transportScope";

vi.mock("@/lib/analytics", () => ({ trackEvent: () => {} }));
vi.mock("@/services/controlPlane/orgs", () => ({ currentOrgId: async () => "org-ml" }));
vi.mock("@/components/Forge/Observability/charts/UPlotChart", () => ({ UPlotChart: () => <figure data-testid="chart" /> }));

import { MlGatedView } from "@/components/Forge/Ml/MlRoute";

import recordedList from "./recorded/ray/list_ml_runs.json";
import recordedRun from "./recorded/ray/get_ml_run.json";
import recordedCluster from "./recorded/ray/get_ml_run_raycluster.json";

const WL = { localQueue: "train-queue", clusterQueue: "train-cluster-queue", flavor: "a100", gpus: 4 };

/** A RayJob whose first Ray cluster's job failed; the RayJob retried on a second one, which succeeded. */
const distill = {
  id: "5d1c0e7a-0000-4000-8000-000000000001",
  name: "distill",
  project: "ml",
  state: "ML_RUN_STATE_SUCCEEDED",
  badges: ["ML_RUN_BADGE_UNTRACKED"],
  createdAt: "2026-12-15T09:00:00Z",
  startedAt: "2026-12-15T09:00:40Z",
  endedAt: "2026-12-15T09:40:00Z",
  currentPhaseKey: "train",
  accelerators: 4,
  acceleratorProduct: "NVIDIA A100-SXM4-40GB",
  restarts: 1,
  params: { "ray.version": "2.52.0", "ray.submission_mode": "K8sJobMode" },
  phases: [
    {
      key: "train",
      kind: "ML_PHASE_KIND_CUSTOM",
      label: "train",
      state: "ML_PHASE_STATE_SUCCEEDED",
      clusterId: "ml-ray-e2e",
      queueId: "train-queue",
      orchestrator: "RayJob",
      startedAt: "2026-12-15T09:00:00Z",
      endedAt: "2026-12-15T09:40:00Z",
      accelerators: 4,
      worldSize: 3,
      attempts: [
        {
          n: 1,
          state: "ML_PHASE_STATE_FAILED",
          endReason: "ML_ATTEMPT_END_REASON_UNKNOWN",
          endDetail: "Ray job raysubmit_8kQx2 FAILED: a worker died unexpectedly",
          queuedAt: "2026-12-15T09:00:00Z",
          admittedAt: "2026-12-15T09:00:05Z",
          runningAt: "2026-12-15T09:00:40Z",
          endedAt: "2026-12-15T09:10:00Z",
          worldSize: 3,
          spans: [
            { state: "queued", start: "2026-12-15T09:00:00Z", end: "2026-12-15T09:00:05Z" },
            { state: "starting", start: "2026-12-15T09:00:05Z", end: "2026-12-15T09:00:40Z" },
            { state: "running", start: "2026-12-15T09:00:40Z", end: "2026-12-15T09:10:00Z" },
          ],
          workload: { name: "rayjob-distill-3c9e1", ...WL, createdAt: "2026-12-15T09:00:00Z", admittedAt: "2026-12-15T09:00:05Z" },
        },
        {
          n: 2,
          state: "ML_PHASE_STATE_SUCCEEDED",
          endReason: "ML_ATTEMPT_END_REASON_COMPLETED",
          endDetail: "Ray job raysubmit_Lm4c9 SUCCEEDED",
          queuedAt: "2026-12-15T09:10:00Z",
          admittedAt: "2026-12-15T09:10:00Z",
          runningAt: "2026-12-15T09:11:00Z",
          endedAt: "2026-12-15T09:40:00Z",
          worldSize: 3,
          spans: [
            { state: "starting", start: "2026-12-15T09:10:00Z", end: "2026-12-15T09:11:00Z" },
            { state: "running", start: "2026-12-15T09:11:00Z", end: "2026-12-15T09:40:00Z" },
          ],
          workload: { name: "rayjob-distill-3c9e1", ...WL, createdAt: "2026-12-15T09:00:00Z", admittedAt: "2026-12-15T09:00:05Z" },
        },
      ],
    },
  ],
  clusterIds: ["ml-ray-e2e"],
  launchedVia: "observed",
  orchestrator: "RayJob",
};

/** A RayJob Kueue holds: suspended, so no Ray cluster yet; its one attempt is the Workload. */
const embed = {
  id: "5d1c0e7a-0000-4000-8000-000000000002",
  name: "embed",
  project: "ml",
  state: "ML_RUN_STATE_QUEUED",
  badges: ["ML_RUN_BADGE_UNTRACKED"],
  createdAt: "2026-12-15T10:00:00Z",
  currentPhaseKey: "train",
  params: { "ray.submission_mode": "K8sJobMode" },
  phases: [
    {
      key: "train",
      kind: "ML_PHASE_KIND_CUSTOM",
      label: "train",
      state: "ML_PHASE_STATE_QUEUED",
      clusterId: "ml-ray-e2e",
      queueId: "train-queue",
      orchestrator: "RayJob",
      attempts: [
        {
          n: 1,
          state: "ML_PHASE_STATE_QUEUED",
          queuedAt: "2026-12-15T10:00:00Z",
          spans: [{ state: "queued", start: "2026-12-15T10:00:00Z" }],
          workload: { name: "rayjob-embed-5f2c1", localQueue: "train-queue", createdAt: "2026-12-15T10:00:00Z" },
        },
      ],
    },
  ],
  clusterIds: ["ml-ray-e2e"],
  launchedVia: "observed",
  orchestrator: "RayJob",
};

/** A standalone RayCluster, running, CPU only, not queued by Kueue. */
const devCluster = {
  id: "5d1c0e7a-0000-4000-8000-000000000003",
  name: "dev-cluster",
  project: "ml",
  state: "ML_RUN_STATE_RUNNING",
  badges: ["ML_RUN_BADGE_UNTRACKED"],
  createdAt: "2026-12-15T08:00:00Z",
  startedAt: "2026-12-15T08:02:00Z",
  currentPhaseKey: "train",
  params: { "ray.version": "2.52.0" },
  phases: [
    {
      key: "train",
      kind: "ML_PHASE_KIND_CUSTOM",
      label: "train",
      state: "ML_PHASE_STATE_RUNNING",
      clusterId: "ml-ray-e2e",
      orchestrator: "RayCluster",
      startedAt: "2026-12-15T08:00:00Z",
      worldSize: 3,
      attempts: [
        {
          n: 1,
          state: "ML_PHASE_STATE_RUNNING",
          queuedAt: "2026-12-15T08:00:00Z",
          runningAt: "2026-12-15T08:02:00Z",
          worldSize: 3,
          spans: [
            { state: "starting", start: "2026-12-15T08:00:00Z", end: "2026-12-15T08:02:00Z" },
            { state: "running", start: "2026-12-15T08:02:00Z" },
          ],
        },
      ],
    },
  ],
  clusterIds: ["ml-ray-e2e"],
  launchedVia: "observed",
  orchestrator: "RayCluster",
};

/** A TrainJob beside them: its path must not change. */
const trainJob = {
  id: "5d1c0e7a-0000-4000-8000-000000000004",
  name: "resnet",
  project: "ml",
  state: "ML_RUN_STATE_SUCCEEDED",
  badges: ["ML_RUN_BADGE_UNTRACKED"],
  createdAt: "2026-12-14T08:00:00Z",
  startedAt: "2026-12-14T08:00:10Z",
  endedAt: "2026-12-14T09:00:00Z",
  currentPhaseKey: "train",
  accelerators: 2,
  phases: [
    {
      key: "train",
      kind: "ML_PHASE_KIND_CUSTOM",
      label: "train",
      state: "ML_PHASE_STATE_SUCCEEDED",
      orchestrator: "TrainJob",
      attempts: [{ n: 1, state: "ML_PHASE_STATE_SUCCEEDED", endReason: "ML_ATTEMPT_END_REASON_COMPLETED", queuedAt: "2026-12-14T08:00:00Z", runningAt: "2026-12-14T08:00:10Z", endedAt: "2026-12-14T09:00:00Z", worldSize: 2, nodeIds: ["n1"] }],
    },
  ],
  launchedVia: "observed",
  orchestrator: "TrainJob",
};

const RUNS = [devCluster, embed, distill, trainJob];

type Answer = "hand" | "recorded";

/** The recording's runs by name: GetMlRun answers the recorded detail for ray-retry, the list's row (as control-plane would) for the other. */
const recordedRuns = (recordedList as unknown as { runs: { id: string; name: string }[] }).runs;
const RECORDED_DETAIL = recordedRun as unknown as { run: { id: string; name: string } };
const RECORDED_CLUSTER = recordedCluster as unknown as { run: { id: string; name: string } };

function transport(answer: Answer): Transport {
  return createRouterTransport(({ service }) => {
    service(OrganizationService, { getMyOrgEntitlements: () => ({ features: [{ feature: "ml", enabled: true }] }) });
    service(MlEarlyAccessService, {
      listMlRuns: () => fromJson(ListMlRunsResponseSchema, (answer === "recorded" ? recordedList : { runs: RUNS }) as unknown as JsonValue),
      getMlRun: (req) => {
        if (answer === "recorded") {
          if (req.run === RECORDED_DETAIL.run.name || req.run === RECORDED_DETAIL.run.id) return fromJson(GetMlRunResponseSchema, recordedRun as unknown as JsonValue);
          if (req.run === RECORDED_CLUSTER.run.name || req.run === RECORDED_CLUSTER.run.id) return fromJson(GetMlRunResponseSchema, recordedCluster as unknown as JsonValue);
          const row = recordedRuns.find((r) => r.name === req.run || r.id === req.run);
          if (!row) throw new ConnectError("no such run", Code.NotFound);
          return fromJson(GetMlRunResponseSchema, { run: row } as unknown as JsonValue);
        }
        const run = RUNS.find((r) => r.name === req.run || r.id === req.run);
        if (!run) throw new ConnectError("no such run", Code.NotFound);
        return fromJson(GetMlRunResponseSchema, { run, health: [{ key: "tracking", status: "not-collected", title: "Not tracked" }] } as unknown as JsonValue);
      },
    });
  });
}

function mount(sub: string[] = [], search = "", answer: Answer = "hand") {
  const scope = createTransportScope({ id: `ml-ray-${answer}-${sub.join("-")}-${search}`, transport: transport(answer), queryClient: createAppQueryClient(), readOnly: true });
  scope.queryClient.setDefaultOptions({ queries: { retry: false } });
  const root = createRootRoute();
  const route = createRoute({ getParentRoute: () => root, path: "$", validateSearch: (s: Record<string, unknown>) => s, component: () => <MlGatedView view="runs" sub={sub} /> });
  const router = createRouter({ routeTree: root.addChildren([route]), history: createMemoryHistory({ initialEntries: [`/x${search}`] }) });
  render(
    <TransportScopeProvider scope={scope}>
      <RouterProvider router={router} />
    </TransportScopeProvider>,
  );
}

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: true, toFake: ["Date"] });
  vi.setSystemTime(new Date("2026-12-15T11:00:00Z"));
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

const noNumbersInvented = (el: HTMLElement) => {
  expect(el.textContent).not.toMatch(/NaN|\$0\b|\$—|0 tok|undefined|0×|× 0\b|step 0\b|Priority0/);
};
const rowOf = async (name: string) => (await within(await screen.findByTestId("ml-runs")).findByText(name)).closest("tr")!;

describe("ML Training on KubeRay runs", () => {
  it("list: each run's orchestrator and Ray version, Ray clusters as attempts, no steps or GPUs invented", async () => {
    mount();
    const distillRow = await rowOf("distill");
    expect(screen.getByTestId("ml-runs-orchestrator-distill")).toHaveTextContent("RayJobRay 2.52.0");
    expect(distillRow).toHaveTextContent("Succeeded");
    expect(distillRow).toHaveTextContent("1 restart");
    expect(distillRow).toHaveTextContent("4×A100");
    expect(within(distillRow).getByTitle("Steps: not collected for Ray runs")).toHaveTextContent("not collected");
    const gantt = within(screen.getByTestId("ml-mini-gantt-distill")).getAllByRole("link");
    expect(gantt.map((a) => a.getAttribute("title"))).toEqual(["train Ray cluster 1: Unknown", "train Ray cluster 2: Completed"]);

    expect(screen.getByTestId("ml-runs-orchestrator-dev-cluster")).toHaveTextContent("RayClusterRay 2.52.0");
    const devRow = await rowOf("dev-cluster");
    expect(devRow).toHaveTextContent("Running");
    expect(within(devRow).getByTitle("The Ray cluster requests no GPUs")).toHaveTextContent("none");
    expect((await rowOf("embed")).textContent).toContain("Queued");

    // The TrainJob keeps its path: its orchestrator, a dash for no steps, its GPUs.
    const resnet = await rowOf("resnet");
    expect(screen.getByTestId("ml-runs-orchestrator-resnet")).toHaveTextContent(/^TrainJob$/);
    expect(within(resnet).getByTitle("Observed job: no step reported")).toHaveTextContent("—");
    expect(resnet).toHaveTextContent("2×GPU");

    // A Ray cluster's pods are not GPUs: the running CPU-only cluster holds none.
    const kpis = screen.getByTestId("ml-runs-kpis");
    expect(kpis).toHaveTextContent("Active runs1");
    expect(kpis).toHaveTextContent("GPUs in use0");
    expect(screen.getByTestId("ml-runs-orchestrator")).toHaveTextContent("Orchestrator");
    noNumbersInvented(screen.getByTestId("ml-runs"));
  });

  it("list: the orchestrator filter keeps only that orchestrator's runs", async () => {
    mount([], "?orchestrator=RayCluster");
    await rowOf("dev-cluster");
    const table = screen.getByTestId("ml-runs");
    for (const name of ["distill", "embed", "resnet"]) expect(within(table).queryByText(name)).toBeNull();
  });

  it("detail: the orchestrator and Ray version in the header; steps not collected; GPUs and pods of the Ray cluster", async () => {
    mount(["distill"]);
    const page = await screen.findByTestId("ml-page-run");
    expect(await screen.findByTestId("ml-run-orchestrator")).toHaveTextContent("RayJob");
    expect(page).toHaveTextContent("observed from the cluster (RayJob)");
    expect(screen.getByTestId("ml-run-ray-version")).toHaveTextContent("Ray 2.52.0, K8sJobMode");
    const kpis = screen.getByTestId("ml-run-kpis");
    expect(kpis).toHaveTextContent("Step · whole runnot collectedsteps not collected for Ray runs");
    expect(kpis).toHaveTextContent("GPUs4×A1001 head + 2 workers on the Ray cluster");
    expect(kpis).toHaveTextContent("Goodputnot collected");
    // Time only: a step axis would draw every Ray cluster at step 0.
    expect(screen.queryByTestId("ml-run-axis-step")).toBeNull();
    expect(screen.getByTestId("ml-run-timeline-panel")).toHaveTextContent("steps not collected for Ray runs");
    expect(screen.getByTestId("ml-run-gantt")).toHaveTextContent("2 Ray clusters");
    noNumbersInvented(page);
  });

  it("detail: the failed Ray cluster and its retry, recovery not collected (never 'no attempt has failed')", async () => {
    mount(["distill"]);
    const failure = await screen.findByTestId("ml-failure-train-1");
    expect(failure).toHaveTextContent("train Ray cluster 1Unknown");
    expect(failure).toHaveTextContent("raysubmit_8kQx2 FAILED");
    expect(failure).toHaveTextContent("Retried as Ray cluster 2 → (the RayJob started a new Ray cluster)");
    expect(within(failure).getByTestId("ml-failure-recovery-not-collected")).toHaveTextContent("not collected for Ray runs");
    expect(screen.getByTestId("ml-run-failures")).toHaveTextContent("1 failure");
  });

  it("detail scoped to a Ray cluster: crumbs and scope say Ray cluster, the System tab shows it and what is not collected", async () => {
    mount(["distill", "phases", "train"], "?attempt=1&tab=system");
    const sys = await screen.findByTestId("ml-system-ray");
    expect(sys).toHaveTextContent("Ray cluster 1");
    expect(sys).toHaveTextContent("Pods1 head + 2 workers");
    expect(sys).toHaveTextContent("GPUs4 × NVIDIA A100-SXM4-40GB");
    expect(sys).toHaveTextContent("rayjob-distill-3c9e1");
    expect(sys).toHaveTextContent("raysubmit_8kQx2 FAILED");
    expect(screen.getByTestId("ml-run-system")).toHaveTextContent("Nodes, ranks, GPU series and the pod-start breakdown: not collected for Ray runs");
    expect(screen.getByTestId("ml-run-scope")).toHaveTextContent("Showing train Ray cluster 1");
    expect(screen.getByTestId("ml-run-kpis")).toHaveTextContent("Step · train Ray cluster 1");
    expect(screen.queryByTestId("ml-system-kpis")).toBeNull();
  });

  it("detail tabs: metrics and overview charts say not collected for Ray runs; config shows the Ray params", async () => {
    mount(["distill"], "?tab=metrics");
    expect(await screen.findByTestId("ml-run-metrics")).toHaveTextContent("Loss, throughput, step timers and per-rank metrics: not collected for Ray runs");
    cleanup();
    mount(["distill"]);
    expect(await screen.findByTestId("ml-run-loss")).toHaveTextContent("Loss: not collected for Ray runs");
    expect(screen.getByTestId("ml-run-throughput")).toHaveTextContent("Tokens/s and MFU: not collected for Ray runs");
    expect(screen.getByTestId("ml-run-step-breakdown")).toHaveTextContent("Step timers: not collected for Ray runs");
    expect(screen.queryByTestId("ml-run-loss-chart")).toBeNull();
    expect(screen.getByTestId("ml-run-workload")).toHaveTextContent("rayjob-distill-3c9e1");
    cleanup();
    mount(["distill"], "?tab=config");
    const params = await screen.findByTestId("ml-run-params");
    expect(params).toHaveTextContent("ray.version2.52.0cluster");
    expect(params).toHaveTextContent("ray.submission_modeK8sJobMode");
  });

  it("a standalone RayCluster: its orchestrator, no GPUs, no Kueue workload, nothing failed", async () => {
    mount(["dev-cluster"]);
    expect(await screen.findByTestId("ml-run-orchestrator")).toHaveTextContent("RayCluster");
    expect(screen.getByTestId("ml-run-kpis")).toHaveTextContent("GPUsnone1 head + 2 workers on the Ray cluster");
    expect(screen.getByTestId("ml-run-workload")).toHaveTextContent("No workload: Kueue does not queue this Ray cluster.");
    expect(screen.getByTestId("ml-run-failures")).toHaveTextContent("No Ray cluster of this run has failed.");
    noNumbersInvented(screen.getByTestId("ml-page-run"));
  });

  it("a queued RayJob: its Kueue workload, no Ray cluster started yet", async () => {
    mount(["embed"], "?tab=system");
    const sys = await screen.findByTestId("ml-system-ray");
    expect(sys).toHaveTextContent("Podsnot reported");
    expect(sys).toHaveTextContent("Kueue workloadrayjob-embed-5f2c1");
    expect(sys).toHaveTextContent("Running—");
    expect(screen.getByTestId("ml-page-run")).toHaveTextContent("Queued");
  });
});

describe("ML Training on the real KubeRay recording (control-plane#5119)", () => {
  beforeEach(() => vi.setSystemTime(new Date("2026-12-01T12:10:00Z")));

  it("list: the RayJob that retried and the standalone RayCluster, each with its orchestrator and Ray version", async () => {
    mount([], "", "recorded");
    const retry = await rowOf("ray-retry");
    expect(screen.getByTestId("ml-runs-orchestrator-ray-retry")).toHaveTextContent("RayJobRay 2.52.0");
    expect(retry).toHaveTextContent("Succeeded");
    expect(retry).toHaveTextContent("untracked");
    expect(retry).toHaveTextContent("1 restart");
    expect(within(retry).getByTitle("Steps: not collected for Ray runs")).toHaveTextContent("not collected");
    // CPU only: the recording sets no accelerators.
    expect(within(retry).getByTitle("The Ray cluster requests no GPUs")).toHaveTextContent("none");
    expect(within(screen.getByTestId("ml-mini-gantt-ray-retry")).getAllByRole("link").map((a) => a.getAttribute("title"))).toEqual(["train Ray cluster 1: Unknown", "train Ray cluster 2: Completed"]);
    const standalone = await rowOf("ray-standalone");
    expect(screen.getByTestId("ml-runs-orchestrator-ray-standalone")).toHaveTextContent("RayClusterRay 2.52.0");
    expect(standalone).toHaveTextContent("Running");
    const kpis = screen.getByTestId("ml-runs-kpis");
    expect(kpis).toHaveTextContent("Active runs1");
    expect(kpis).toHaveTextContent("GPUs in use0");
    expect(kpis).toHaveTextContent("$ not collected");
    noNumbersInvented(screen.getByTestId("ml-page-runs"));
  });

  it("detail: the RayJob's header, its two Ray clusters, the retry as a failure, the CPU Workload without invented GPUs or priority", async () => {
    mount(["ray-retry"], "", "recorded");
    const page = await screen.findByTestId("ml-page-run");
    expect(await screen.findByTestId("ml-run-orchestrator")).toHaveTextContent("RayJob");
    expect(page).toHaveTextContent("observed from the cluster (RayJob)");
    expect(screen.getByTestId("ml-run-ray-version")).toHaveTextContent("Ray 2.52.0, K8sJobMode");
    expect(page).toHaveTextContent("Untracked");
    const kpis = screen.getByTestId("ml-run-kpis");
    expect(kpis).toHaveTextContent("steps not collected for Ray runs");
    expect(kpis).toHaveTextContent("GPUsnone1 head + 1 worker on the Ray cluster");
    expect(kpis).toHaveTextContent("GPU-h · $not collected");
    expect(screen.getByTestId("ml-run-gantt")).toHaveTextContent("2 Ray clusters");
    expect(screen.queryByTestId("ml-run-axis-step")).toBeNull();
    const failure = screen.getByTestId("ml-failure-train-1");
    expect(failure).toHaveTextContent("train Ray cluster 1Unknown");
    expect(failure).toHaveTextContent("KubeRay retried rayjob ray-retry on a new RayCluster");
    expect(failure).toHaveTextContent("Retried as Ray cluster 2 →");
    const wl = screen.getByTestId("ml-run-workload");
    expect(wl).toHaveTextContent("rayjob-ray-retry-00002");
    expect(wl).toHaveTextContent("Local queueray-queue");
    expect(wl).toHaveTextContent("Cluster queueray-cluster-queue");
    expect(wl).toHaveTextContent("Flavorcpu");
    expect(wl).toHaveTextContent("Priority—");
    expect(wl).toHaveTextContent("Waited4.0s");
    expect(screen.getByTestId("ml-run-loss")).toHaveTextContent("Loss: not collected for Ray runs");
    noNumbersInvented(page);
  });

  it("detail scoped to Ray cluster 2: the System tab, and the Config tab's Ray params", async () => {
    mount(["ray-retry", "phases", "train"], "?attempt=2&tab=system", "recorded");
    const sys = await screen.findByTestId("ml-system-ray");
    expect(sys).toHaveTextContent("Ray cluster 2");
    expect(sys).toHaveTextContent("Pods1 head + 1 worker");
    expect(sys).toHaveTextContent("GPUsnone requested");
    expect(sys).toHaveTextContent("rayjob ray-retry succeeded");
    expect(screen.getByTestId("ml-run-scope")).toHaveTextContent("Showing train Ray cluster 2");
    cleanup();
    mount(["ray-retry"], "?tab=config", "recorded");
    const params = await screen.findByTestId("ml-run-params");
    expect(params).toHaveTextContent("ray.version2.52.0");
    expect(params).toHaveTextContent("ray.submission_modeK8sJobMode");
  });

  it("the standalone RayCluster: the head only, queued by Kueue on the cpu flavor, nothing failed", async () => {
    mount(["ray-standalone"], "", "recorded");
    expect(await screen.findByTestId("ml-run-orchestrator")).toHaveTextContent("RayCluster");
    expect(screen.getByTestId("ml-run-kpis")).toHaveTextContent("GPUsnone1 head on the Ray cluster");
    expect(screen.getByTestId("ml-run-workload")).toHaveTextContent("raycluster-ray-standalone-00001");
    expect(screen.getByTestId("ml-run-failures")).toHaveTextContent("No Ray cluster of this run has failed.");
    noNumbersInvented(screen.getByTestId("ml-page-run"));
  });

  it("the standalone RayCluster's System tab: Ray's own metrics as the live scrape recorded them", async () => {
    mount(["ray-standalone", "phases", "train"], "?attempt=1&tab=system", "recorded");
    const panel = await screen.findByTestId("ml-system-ray-metrics");
    expect(panel).toHaveTextContent("Nodes1 · 1 CPU");
    expect(panel).toHaveTextContent(/CPU utilisation\d+%/);
    expect(panel).toHaveTextContent(/Object store0 B of \d+(\.\d)? MiB/);
    expect(panel).toHaveTextContent(/Memory used\d+(\.\d)? GiB/);
    expect(panel.textContent).not.toMatch(/not collected|NaN|undefined/);
  });
});
