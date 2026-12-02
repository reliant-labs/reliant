// Copyright (c) 2026 Reliant Labs

import "@/components/Forge/Ml/__tests__/jsdomShims";

/**
 * Training over REAL answers: the protojson in ./recorded (README.md there),
 * shaped like control-plane's ListMlRuns / GetMlRun derived from Kueue
 * Workload, JobSet, TrainJob, Pod and Event inventory plus SDK telemetry. Real
 * runs are sparse: one implicit "train" phase, attempts with end reasons, a
 * recommend-mode recovery, no cost, experiment, tokens, insights, layer stats,
 * hooks or spares, goodput NaN. Every unset figure must read "not collected"
 * (never 0, NaN or "$0"). Also: no run (empty list), an older control plane
 * (Unimplemented) and a run without SDK telemetry (UNTRACKED).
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

import listJson from "./recorded/list_ml_runs.json";
import runJson from "./recorded/get_ml_run.json";
import e2eListJson from "./recorded/e2e/list_ml_runs.json";
import e2eRunJson from "./recorded/e2e/get_ml_run.json";

vi.mock("@/lib/analytics", () => ({ trackEvent: () => {} }));
vi.mock("@/services/controlPlane/orgs", () => ({ currentOrgId: async () => "org-ml" }));
vi.mock("@/components/Forge/Observability/charts/UPlotChart", () => ({ UPlotChart: () => <figure data-testid="chart" /> }));

import { MlGatedView } from "@/components/Forge/Ml/MlRoute";

type RunJson = { run: { name: string; badges?: string[]; phases: { attempts: { recovery?: { stages: unknown[] } }[] }[] } };
const RUN = (runJson as unknown as RunJson).run.name;

type Answer = "e2e" | "recorded" | "empty" | "unimplemented" | "untracked";

/** Synthetic variant of the recording: no SDK telemetry, so recovery collapses to one "first step" stage and the run is badged UNTRACKED. */
function untrackedRun(): JsonValue {
  const r = structuredClone(runJson) as unknown as RunJson & { run: Record<string, unknown> };
  r.run.badges = ["ML_RUN_BADGE_UNTRACKED"];
  for (const k of ["step", "totalSteps"]) delete r.run[k];
  const attempts = r.run.phases[0].attempts as Record<string, unknown>[];
  for (const a of attempts) for (const k of ["startStep", "endStep", "stepsLost", "resumedFromCheckpointId"]) delete a[k];
  const rec = attempts[1].recovery as Record<string, unknown>;
  rec.stages = [{ stage: "detect", seconds: 4 }, { stage: "drain", seconds: 6 }, { stage: "reschedule", seconds: 3 }, { stage: "image pull", seconds: 2 }, { stage: "first step", seconds: 25, detail: "estimated from container start" }];
  delete rec.resumedFromCheckpointId;
  delete rec.resumedStep;
  (r as unknown as Record<string, unknown>).checkpoints = [];
  return r as unknown as JsonValue;
}

function transportFor(answer: Answer): Transport {
  const unimplemented = () => {
    throw new ConnectError("not implemented", Code.Unimplemented);
  };
  return createRouterTransport(({ service }) => {
    service(OrganizationService, {
      getMyOrgEntitlements: () => ({ features: [{ feature: "ml", enabled: true }] }),
    });
    service(MlEarlyAccessService, {
      listMlRuns: () => (answer === "unimplemented" ? unimplemented() : answer === "empty" ? {} : fromJson(ListMlRunsResponseSchema, (answer === "e2e" ? e2eListJson : listJson) as unknown as JsonValue)),
      getMlRun: () => (answer === "unimplemented" ? unimplemented() : fromJson(GetMlRunResponseSchema, answer === "untracked" ? untrackedRun() : ((answer === "e2e" ? e2eRunJson : runJson) as unknown as JsonValue))),
    });
  });
}

function mount(sub: string[] = [], answer: Answer = "recorded", search = "") {
  const scope = createTransportScope({ id: `ml-train-real-${sub.join("-")}-${answer}`, transport: transportFor(answer), queryClient: createAppQueryClient(), readOnly: true });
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
  vi.setSystemTime(new Date("2026-11-26T10:20:00Z"));
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

const noNumbersInvented = (el: HTMLElement) => {
  expect(el.textContent).not.toMatch(/NaN|\$0\b|\$—|0 tok|undefined|@ \(\)/);
};

describe("ML Training on real cluster data", () => {
  it("list: the observed run, its state, 1 restart, the attempts mini-timeline; unpriced figures read not collected", async () => {
    mount();
    const kpis = await screen.findByTestId("ml-runs-kpis");
    expect(kpis).toHaveTextContent("Active runs1");
    expect(kpis).toHaveTextContent("GPUs in use2");
    expect(kpis).toHaveTextContent("Goodput (active)not collected");
    expect(kpis).toHaveTextContent("$ not collected");
    const row = within(screen.getByTestId("ml-runs")).getByText(RUN).closest("tr")!;
    expect(row).toHaveTextContent("Running");
    expect(row).toHaveTextContent("1 restart");
    expect(row).toHaveTextContent("observed");
    expect(row).toHaveTextContent("1,500/5,000");
    expect(row).toHaveTextContent("81%");
    expect(within(row).getAllByText("not collected")).toHaveLength(1); // cost
    const resnet = within(screen.getByTestId("ml-runs")).getByText("resnet").closest("tr")!;
    expect(resnet).toHaveTextContent("Succeeded");
    expect(resnet).toHaveTextContent("untracked");
    expect(within(resnet).getAllByText("not collected")).toHaveLength(2); // goodput unset on an observed run, cost
    const gpt = within(screen.getByTestId("ml-runs")).getByText("gpt").closest("tr")!;
    expect(gpt).toHaveTextContent("Queued");
    const gantt = screen.getByTestId(`ml-mini-gantt-${RUN}`);
    expect(within(gantt).getAllByRole("link")).toHaveLength(2);
    expect(within(gantt).getAllByRole("link")[0]).toHaveAttribute("title", "train attempt 1: Unknown");
    noNumbersInvented(screen.getByTestId("ml-page-runs"));
  });

  it("detail: two attempts, attempt 1's end, attempt 2's recovery waterfall and resume, recommend-mode remediation", async () => {
    mount([RUN]);
    const failure = await screen.findByTestId("ml-failure-train-1");
    expect(failure).toHaveTextContent("train attempt 1Unknown");
    expect(failure).toHaveTextContent("pod llama-ft-node-0-1-a0 deleted (exit 137)");
    expect(failure).toHaveTextContent("at step 1,200 · 200 steps redone");
    expect(failure).toHaveTextContent("Back to training in 1m 40s");
    for (const stage of ["detect 10s", "drain 15s", "reschedule 15s", "image pull 30s", "NCCL init 10s", "checkpoint load 10s", "first step 10s"]) expect(failure).toHaveTextContent(stage);
    expect(failure).toHaveTextContent("recommendation");
    expect(failure).not.toHaveTextContent("automatic");
    expect(failure).not.toHaveTextContent("queue requeue");
    expect(failure).toHaveTextContent("Checkpoint more often");
    expect(failure).toHaveTextContent("Resumed fromstep 1,000");
    expect(failure).toHaveTextContent("$ not collected");
    expect(screen.getByTestId("ml-run-gantt")).toHaveTextContent("2 attempts");
    expect(screen.getByTestId("ml-page-run")).toHaveTextContent("torch-distributed·started");
    expect(screen.getByTestId("ml-page-run")).toHaveTextContent("observed from the cluster");
    const kpis = screen.getByTestId("ml-run-kpis");
    expect(kpis).toHaveTextContent("1,500/5,000");
    expect(kpis).toHaveTextContent("Goodput81%");
    expect(kpis).toHaveTextContent("GPU-h · $not collectedno price sheet");
    expect(kpis).toHaveTextContent("Duration19m");
    noNumbersInvented(screen.getByTestId("ml-page-run"));
  });

  it("detail overview: the Kueue workload's queue, cluster queue, priority, flavor and admission; no cost breakdown", async () => {
    mount([RUN]);
    const wl = await screen.findByTestId("ml-run-workload");
    expect(wl).toHaveTextContent("trainjob-llama-ft-7c1");
    expect(wl).toHaveTextContent("Local queueteam-a-queue");
    expect(wl).toHaveTextContent("Cluster queuecq-gpu");
    expect(wl).toHaveTextContent("Priority100 · high");
    expect(wl).toHaveTextContent("Flavora100-80gb × 4");
    expect(wl).toHaveTextContent("AdmittedNov 26");
    expect(wl).toHaveTextContent("Waited5.0s");
    expect(screen.getByTestId("ml-run-goodput")).toHaveTextContent("Not collected");
    expect(screen.getByTestId("ml-run-insights")).toHaveTextContent("No insights");
    expect(screen.getByTestId("ml-run-key-numbers")).toHaveTextContent("None reported");
  });

  it("checkpoints: durable and partial, by attempt; blocking time not collected", async () => {
    mount([RUN], "recorded", "?tab=checkpoints");
    const table = await screen.findByTestId("ml-ckpt-table");
    const rows = within(table).getAllByRole("row");
    expect(rows).toHaveLength(4);
    expect(rows[1]).toHaveTextContent("1,500");
    expect(rows[1]).toHaveTextContent("a2");
    expect(rows[1]).toHaveTextContent("partial");
    expect(rows[2]).toHaveTextContent("durable");
    expect(rows[3]).toHaveTextContent("durable");
    expect(within(table).getAllByText("not collected")).toHaveLength(3);
    expect(screen.getByTestId("ml-ckpt-kpis")).toHaveTextContent("2 durable · 1 partial");
    noNumbersInvented(screen.getByTestId("ml-run-checkpoints"));
  });

  it("cost and system tabs: not collected, never $0 or an invented straggler verdict", async () => {
    mount([RUN], "recorded", "?tab=cost");
    expect(await screen.findByTestId("ml-run-cost")).toHaveTextContent("Not collected: this run has no cost data");
    cleanup();
    mount([RUN], "recorded", "?tab=system");
    const kpis = await screen.findByTestId("ml-system-kpis");
    expect(kpis).toHaveTextContent("Stragglernot collected");
    expect(screen.getAllByTestId("ml-system-straggler")[0]).toHaveTextContent("Not collected");
    expect(screen.getByTestId("ml-system-ranks")).toHaveTextContent("No per-rank data");
    expect(document.body).not.toHaveTextContent("of 80 GB");
    cleanup();
    mount([RUN], "recorded", "?tab=automations");
    expect(await screen.findByText(/emits no hook events/)).toBeInTheDocument();
  });

  it("a run without SDK telemetry: UNTRACKED, one collapsed first-step stage, steps and resume not collected", async () => {
    mount([RUN], "untracked");
    const failure = await screen.findByTestId("ml-failure-train-1");
    expect(screen.getByTestId("ml-page-run")).toHaveTextContent("Untracked");
    expect(failure).toHaveTextContent("first step 25s");
    expect(failure).not.toHaveTextContent("NCCL init");
    expect(within(failure).getByTestId("ml-failure-steps-not-collected")).toHaveTextContent("steps not collected");
    expect(failure).not.toHaveTextContent("at step 0");
    expect(failure).toHaveTextContent("Resumed fromnot collected");
    expect(screen.getByTestId("ml-run-kpis")).toHaveTextContent("no steps reported");
    noNumbersInvented(screen.getByTestId("ml-page-run"));
  });

  it("no run yet: the empty list, never zeros", async () => {
    mount([], "empty");
    expect(await screen.findByTestId("ml-runs-kpis")).toHaveTextContent("Active runs0");
    expect(screen.queryByText(RUN)).toBeNull();
    noNumbersInvented(screen.getByTestId("ml-page-runs"));
  });

  it("an older control plane (Unimplemented): the no-data state", async () => {
    mount([], "unimplemented");
    expect(await screen.findByTestId("ml-no-data")).toHaveTextContent("No training runs yet");
    cleanup();
    mount([RUN], "unimplemented");
    expect(await screen.findByTestId("ml-no-data")).toBeInTheDocument();
  });

  it("the k3d e2e recording (control-plane#4657): a gloo TrainJob killed mid-run, resumed and completed", async () => {
    mount(["gloo-resume"], "e2e");
    const failure = await screen.findByTestId("ml-failure-train-1");
    expect(screen.getByTestId("ml-run-gantt")).toHaveTextContent("2 attempts");
    expect(screen.getByTestId("ml-page-run")).toHaveTextContent("observed from the cluster (TrainJob)");
    expect(failure).toHaveTextContent("train attempt 1Unknown");
    expect(failure).toHaveTextContent(/pod gloo-resume-node-0-1-\w+ deleted \(exit 1\)/);
    expect(failure).toHaveTextContent("at step 72 · 13 steps redone");
    expect(failure).toHaveTextContent("Back to training in 11s");
    for (const stage of ["detect 5.0s", "drain 0.1s", "reschedule 0s", "image pull 0.9s", "NCCL init 3.2s", "checkpoint load 1.3s", "first step 0.3s"]) expect(failure).toHaveTextContent(stage);
    expect(failure).toHaveTextContent("Resumed fromstep 59");
    expect(failure).toHaveTextContent("recommendation");
    const wl = screen.getByTestId("ml-run-workload");
    expect(wl).toHaveTextContent("Local queuetrain-queue");
    expect(wl).toHaveTextContent("Cluster queuetrain-cluster-queue");
    noNumbersInvented(screen.getByTestId("ml-page-run"));
    cleanup();
    mount([], "e2e");
    const row = (await screen.findByText("gloo-resume")).closest("tr")!;
    expect(row).toHaveTextContent("1 restart");
    expect(within(screen.getByTestId("ml-mini-gantt-gloo-resume")).getAllByRole("link")).toHaveLength(2);
  });
});
