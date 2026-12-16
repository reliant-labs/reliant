// Copyright (c) 2026 Reliant Labs

import "@/components/Forge/Ml/__tests__/jsdomShims";

/**
 * Training over a Ray run whose Ray Train workers report through forge's SDK
 * (reliant_forge.train.ray): the real k3d recording in ./recorded/ray-sdk
 * (control-plane e2e/ml_ray TestMLRayTrainSDK, README.md there). control-plane
 * puts each Ray cluster's steps, loss and checkpoints on its attempt, so the
 * run is not UNTRACKED and reads as a TrainJob's: steps, the latest loss,
 * checkpoints by Ray cluster, the step-time breakdown, the steps a failed Ray
 * cluster lost. "Not collected for Ray runs" stays only where the data is
 * absent: recovery stages, nodes, ranks and pod start.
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

import recordedList from "./recorded/ray-sdk/list_ml_runs.json";
import recordedRun from "./recorded/ray-sdk/get_ml_run.json";

const RUN = "ray-train";

function transport(run: JsonValue = recordedRun as unknown as JsonValue): Transport {
  return createRouterTransport(({ service }) => {
    service(OrganizationService, { getMyOrgEntitlements: () => ({ features: [{ feature: "ml", enabled: true }] }) });
    service(MlEarlyAccessService, {
      listMlRuns: () => fromJson(ListMlRunsResponseSchema, recordedList as unknown as JsonValue),
      getMlRun: (req) => {
        const detail = run as unknown as { run: { id: string; name: string } };
        if (req.run !== detail.run.name && req.run !== detail.run.id) throw new ConnectError("no such run", Code.NotFound);
        return fromJson(GetMlRunResponseSchema, run);
      },
    });
  });
}

function mount(sub: string[] = [], search = "", run?: JsonValue) {
  const scope = createTransportScope({ id: `ml-ray-sdk-${sub.join("-")}-${search}-${run ? "edited" : ""}`, transport: transport(run), queryClient: createAppQueryClient(), readOnly: true });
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
  vi.setSystemTime(new Date("2026-12-01T12:10:00Z"));
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

const noNumbersInvented = (el: HTMLElement) => {
  expect(el.textContent).not.toMatch(/NaN|\$0\b|\$—|0 tok|undefined|0×|× 0\b|step 0\b|Priority0/);
};

describe("ML Training on the real Ray Train recording (forge's SDK inside Ray)", () => {
  it("list: the RayJob's steps like a TrainJob's, not untracked", async () => {
    mount();
    const row = (await within(await screen.findByTestId("ml-runs")).findByText(RUN)).closest("tr")!;
    expect(screen.getByTestId("ml-runs-orchestrator-ray-train")).toHaveTextContent("RayJobRay 2.52.0");
    expect(row).toHaveTextContent("Succeeded");
    expect(row).toHaveTextContent("30/30");
    expect(row).not.toHaveTextContent("untracked");
    expect(within(row).queryByTitle("Steps: not collected for Ray runs")).toBeNull();
    noNumbersInvented(screen.getByTestId("ml-page-runs"));
  });

  it("detail: steps, the step axis, the latest loss, the step breakdown, and what the failed Ray cluster lost", async () => {
    mount([RUN]);
    const page = await screen.findByTestId("ml-page-run");
    expect(await screen.findByTestId("ml-run-orchestrator")).toHaveTextContent("RayJob");
    expect(page).not.toHaveTextContent("Untracked");
    const kpis = screen.getByTestId("ml-run-kpis");
    expect(kpis).toHaveTextContent("30/30");
    expect(kpis).not.toHaveTextContent("not collected for Ray runs");
    // Steps are reported: the timeline offers the step axis, as for a TrainJob.
    expect(screen.getByTestId("ml-run-axis-step")).toBeInTheDocument();
    expect(screen.getByTestId("ml-run-gantt")).toHaveTextContent("2 Ray clusters");
    const loss = screen.getByTestId("ml-run-loss");
    expect(loss).not.toHaveTextContent("Loss: not collected for Ray runs");
    expect(screen.getByTestId("ml-run-loss-latest")).toHaveTextContent("Latest loss 0.01354 at step 30 (loss, from the step log)");
    const breakdown = screen.getByTestId("ml-run-step-breakdown");
    expect(breakdown).toHaveTextContent("forward");
    expect(breakdown).toHaveTextContent("optimizer");
    const failure = screen.getByTestId("ml-failure-train-1");
    expect(failure).toHaveTextContent("train Ray cluster 1Unknown");
    expect(failure).toHaveTextContent("Retried as Ray cluster 2 →");
    expect(within(failure).getByTestId("ml-failure-steps")).toHaveTextContent("at step 30 · 20 steps redone");
    // No recovery stages for a Ray run: Ray's pods are not collected.
    expect(within(failure).getByTestId("ml-failure-recovery-not-collected")).toHaveTextContent("Recovery stages: not collected for Ray runs");
    noNumbersInvented(page);
  });

  it("checkpoints: each on the Ray cluster that wrote it, durable", async () => {
    mount([RUN], "?tab=checkpoints");
    const table = await screen.findByTestId("ml-ckpt-table");
    const rows = within(table).getAllByRole("row");
    expect(rows).toHaveLength(3);
    expect(rows[1]).toHaveTextContent("15");
    expect(rows[1]).toHaveTextContent("a2");
    expect(rows[1]).toHaveTextContent("durable");
    expect(rows[2]).toHaveTextContent("10");
    expect(rows[2]).toHaveTextContent("a1");
    expect(rows[2]).toHaveTextContent("durable");
    expect(screen.getByTestId("ml-ckpt-kpis")).toHaveTextContent("2 durable");
    noNumbersInvented(screen.getByTestId("ml-run-checkpoints"));
  });

  it("metrics tab: the training workspace, not the Ray empty note", async () => {
    mount([RUN], "?tab=metrics");
    const metrics = await screen.findByTestId("ml-run-metrics");
    expect(metrics).not.toHaveTextContent("not collected for Ray runs");
  });

  it("system tab: nodes, ranks and pod start stay not collected for a Ray run", async () => {
    mount([RUN], "?tab=system");
    expect(await screen.findByTestId("ml-run-system")).toHaveTextContent("Nodes, ranks, GPU series and the pod-start breakdown: not collected for Ray runs");
  });

  it("scoped to one Ray cluster: no latest loss, since the run's newest is the retry's; scoped to the phase: the phase's own", async () => {
    mount([RUN, "phases", "train"], "?attempt=1");
    expect(await screen.findByTestId("ml-run-scope")).toHaveTextContent("Showing train Ray cluster 1");
    expect(await screen.findByTestId("ml-run-loss")).toBeInTheDocument();
    expect(screen.queryByTestId("ml-run-loss-latest")).toBeNull();
    cleanup();
    mount([RUN, "phases", "train"]);
    expect(await screen.findByTestId("ml-run-loss-latest")).toHaveTextContent("Latest loss 0.01354 at step 30 (loss, from the step log)");
  });

  it("a RayJob that exhausted its retries: both failed Ray clusters, the last one not retried", async () => {
    const run = structuredClone(recordedRun) as unknown as { run: { state: string; phases: { attempts: { state: string; endReason: string; endDetail?: string }[] }[] } };
    const last = run.run.phases[0].attempts[1];
    last.state = "ML_PHASE_STATE_FAILED";
    last.endReason = "ML_ATTEMPT_END_REASON_UNKNOWN";
    last.endDetail = "rayjob ray-train failed: retries exhausted";
    run.run.state = "ML_RUN_STATE_FAILED";
    mount([RUN], "", run as unknown as JsonValue);
    const strip = await screen.findByTestId("ml-run-failures");
    expect(strip).not.toHaveTextContent("No Ray cluster of this run has failed.");
    expect(within(strip).getByTestId("ml-failure-train-1")).toHaveTextContent("Retried as Ray cluster 2 →");
    const end = within(strip).getByTestId("ml-failure-train-2");
    expect(end).toHaveTextContent("train Ray cluster 2Unknown");
    expect(end).toHaveTextContent("rayjob ray-train failed: retries exhausted");
    expect(within(end).getByTestId("ml-failure-not-retried")).toHaveTextContent("No later Ray cluster retried it.");
  });

  it("a RayJob that failed on its first and only Ray cluster: the failure, never \"nothing failed\"", async () => {
    const run = structuredClone(recordedRun) as unknown as { run: { state: string; phases: { attempts: unknown[] }[] } };
    run.run.phases[0].attempts = run.run.phases[0].attempts.slice(0, 1);
    run.run.state = "ML_RUN_STATE_FAILED";
    mount([RUN], "", run as unknown as JsonValue);
    const strip = await screen.findByTestId("ml-run-failures");
    expect(strip).not.toHaveTextContent("No Ray cluster of this run has failed.");
    expect(strip).toHaveTextContent("1 failure");
    const end = within(strip).getByTestId("ml-failure-train-1");
    expect(end).toHaveTextContent("train Ray cluster 1Unknown");
    expect(within(end).getByTestId("ml-failure-not-retried")).toHaveTextContent("No later Ray cluster retried it.");
  });
});
