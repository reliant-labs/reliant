// Copyright (c) 2026 Reliant Labs

import "@/components/Forge/Ml/__tests__/jsdomShims";

/**
 * Ray's own metrics on a Ray run (KubeRay follow-up, unit 2): control-plane's
 * GetMlRun fills MlRun.summary with the run's newest Ray cluster's figures
 * from the scrape of its Ray nodes (internal/mltraining/raymetrics.go: the
 * `ray.*` keys), and forge ships a built-in Ray dashboard (id `ray`) with a
 * release that declares Ray's telemetry. The Ray run's System tab shows the
 * figures, says "not collected" for each that is absent (never 0), and links
 * to the Ray dashboard where a project of the org lists it.
 */

import { fromJson, type JsonValue } from "@bufbuild/protobuf";
import {
  Code,
  ConnectError,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import { cleanup, render, screen } from "@testing-library/react";
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from "@tanstack/react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import {
  DashboardService,
  ListDashboardsResponseSchema,
} from "@/gen/controlplane/services/dashboard/v1/dashboard_pb";
import {
  GetMlRunResponseSchema,
  ListMlRunsResponseSchema,
  MlEarlyAccessService,
} from "@/gen/controlplane/services/ml_early_access/v1/ml_early_access_pb";
import { OrganizationService } from "@/gen/controlplane/services/organization/v1/organization_pb";
import { createAppQueryClient } from "@/lib/query-client";
import {
  createTransportScope,
  TransportScopeProvider,
} from "@/lib/transportScope";

vi.mock("@/lib/analytics", () => ({ trackEvent: () => {} }));
vi.mock("@/services/controlPlane/orgs", () => ({
  currentOrgId: async () => "org-ml",
}));
vi.mock("@/components/Forge/Observability/charts/UPlotChart", () => ({
  UPlotChart: () => <figure data-testid="chart" />,
}));

import { MlGatedView } from "@/components/Forge/Ml/MlRoute";

import {
  RAY_DASHBOARD_ID,
  RAY_SUMMARY,
  rayDashboardOf,
  rayMetricsOf,
} from "../trainingModel";

const GIB = 1024 ** 3;

/** A standalone RayCluster: one head and two workers, scraped. */
const lab = (summary: Record<string, number>) => ({
  id: "5d1c0e7a-0000-4000-8000-0000000000aa",
  name: "lab",
  project: "shop",
  state: "ML_RUN_STATE_RUNNING",
  badges: ["ML_RUN_BADGE_UNTRACKED"],
  createdAt: "2026-12-15T09:00:00Z",
  startedAt: "2026-12-15T09:01:00Z",
  currentPhaseKey: "train",
  params: { "ray.version": "2.52.0" },
  summary,
  phases: [
    {
      key: "train",
      kind: "ML_PHASE_KIND_CUSTOM",
      label: "train",
      state: "ML_PHASE_STATE_RUNNING",
      clusterId: "ml-ray-e2e",
      orchestrator: "RayCluster",
      startedAt: "2026-12-15T09:00:00Z",
      worldSize: 3,
      summary,
      attempts: [
        {
          n: 1,
          state: "ML_PHASE_STATE_RUNNING",
          queuedAt: "2026-12-15T09:00:00Z",
          runningAt: "2026-12-15T09:01:00Z",
          worldSize: 3,
        },
      ],
    },
  ],
  clusterIds: ["ml-ray-e2e"],
  launchedVia: "observed",
  orchestrator: "RayCluster",
});

const FULL = {
  [RAY_SUMMARY.cpuUtilization]: 0.3,
  [RAY_SUMMARY.memoryUsed]: 4 * GIB,
  [RAY_SUMMARY.objectStoreUsed]: 0.5 * GIB,
  [RAY_SUMMARY.objectStore]: 2 * GIB,
  [RAY_SUMMARY.nodes]: 3,
  [RAY_SUMMARY.cpus]: 6,
};

/** The org's dashboards: shop ships the Ray dashboard in its release; another app ships its own overview. */
const DASHBOARDS = {
  dashboards: [
    {
      ref: {
        source: "DASHBOARD_SOURCE_GENERATED",
        projectId: "web",
        key: "overview",
      },
      source: "DASHBOARD_SOURCE_GENERATED",
      title: "web: overview",
      readOnly: true,
    },
    {
      ref: {
        source: "DASHBOARD_SOURCE_GENERATED",
        projectId: "shop",
        key: RAY_DASHBOARD_ID,
      },
      source: "DASHBOARD_SOURCE_GENERATED",
      title: "shop: Ray",
      readOnly: true,
      group: "platform",
    },
  ],
};

function transport(
  summary: Record<string, number>,
  dashboards: unknown,
): Transport {
  const run = lab(summary);
  return createRouterTransport(({ service }) => {
    service(OrganizationService, {
      getMyOrgEntitlements: () => ({
        features: [{ feature: "ml", enabled: true }],
      }),
    });
    service(MlEarlyAccessService, {
      listMlRuns: () =>
        fromJson(ListMlRunsResponseSchema, {
          runs: [run],
        } as unknown as JsonValue),
      getMlRun: (req) => {
        if (req.run !== run.name && req.run !== run.id)
          throw new ConnectError("no such run", Code.NotFound);
        return fromJson(GetMlRunResponseSchema, {
          run,
        } as unknown as JsonValue);
      },
    });
    service(DashboardService, {
      listDashboards: () =>
        fromJson(ListDashboardsResponseSchema, dashboards as JsonValue),
    });
  });
}

function mount(
  summary: Record<string, number>,
  dashboards: unknown = DASHBOARDS,
) {
  const scope = createTransportScope({
    id: `ml-ray-metrics-${JSON.stringify(summary)}-${JSON.stringify(dashboards).length}`,
    transport: transport(summary, dashboards),
    queryClient: createAppQueryClient(),
    readOnly: true,
  });
  scope.queryClient.setDefaultOptions({ queries: { retry: false } });
  const root = createRootRoute();
  const route = createRoute({
    getParentRoute: () => root,
    path: "$",
    validateSearch: (s: Record<string, unknown>) => s,
    component: () => (
      <MlGatedView view="runs" sub={["lab", "phases", "train"]} />
    ),
  });
  const router = createRouter({
    routeTree: root.addChildren([route]),
    history: createMemoryHistory({
      initialEntries: ["/x?attempt=1&tab=system"],
    }),
  });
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

describe("Ray metrics on a Ray run", () => {
  it("the System tab shows the Ray cluster's CPU, nodes, object store and memory, and opens shop's Ray dashboard", async () => {
    mount(FULL);
    const panel = await screen.findByTestId("ml-system-ray-metrics");
    expect(panel).toHaveTextContent("CPU utilisation30%");
    expect(panel).toHaveTextContent("Nodes3 · 6 CPUs");
    expect(panel).toHaveTextContent("Object store512 MiB of 2.0 GiB");
    expect(panel).toHaveTextContent("Memory used4.0 GiB");
    expect(panel.textContent).not.toMatch(/NaN|undefined/);
    const link = await screen.findByTestId("ml-system-ray-dashboard");
    expect(link.getAttribute("href")).toMatch(
      /\/p\/shop\/observability\/dashboards\/release\/ray$/,
    );
  });

  it("a figure not collected reads 'not collected', never 0", async () => {
    mount({ [RAY_SUMMARY.nodes]: 1, [RAY_SUMMARY.cpus]: 2 });
    const panel = await screen.findByTestId("ml-system-ray-metrics");
    expect(panel).toHaveTextContent("Nodes1 · 2 CPUs");
    expect(panel).toHaveTextContent("CPU utilisationnot collected");
    expect(panel).toHaveTextContent("Object storenot collected");
    expect(panel).toHaveTextContent("Memory usednot collected");
  });

  it("with no Ray metrics and no project shipping the Ray dashboard: says how to collect them, and links nowhere", async () => {
    mount({}, { dashboards: DASHBOARDS.dashboards.slice(0, 1) });
    const panel = await screen.findByTestId("ml-system-ray-metrics");
    expect(panel).toHaveTextContent(
      "Not collected: no Ray node of this run reported its metrics",
    );
    expect(panel).toHaveTextContent("deploy/ray skill");
    expect(panel).toHaveTextContent("the built-in Ray dashboard ships with it");
    expect(screen.queryByTestId("ml-system-ray-dashboard")).toBeNull();
  });
});

describe("Ray metrics model", () => {
  it("rayMetricsOf reads the ray.* summary keys, null for each absent or non-finite one, null when none", () => {
    const run = {
      summary: {
        [RAY_SUMMARY.cpuUtilization]: 0.5,
        [RAY_SUMMARY.memoryUsed]: Number.NaN,
        "val/loss": 2,
      },
    } as unknown as Parameters<typeof rayMetricsOf>[0];
    expect(rayMetricsOf(run)).toEqual({
      cpuUtilization: 0.5,
      objectStoreUsed: null,
      objectStore: null,
      memoryUsed: null,
      nodes: null,
      cpus: null,
    });
    expect(
      rayMetricsOf({ summary: { "val/loss": 2 } } as unknown as Parameters<
        typeof rayMetricsOf
      >[0]),
    ).toBeNull();
  });

  it("rayDashboardOf prefers the run's project, then a release dashboard; never a template or a project-less one", () => {
    const d = (kind: string, projectId: string, key = RAY_DASHBOARD_ID) => ({
      ref: { kind, projectId, key },
    });
    const list = [
      d("workspace", "other"),
      d("release", "other"),
      d("template", "shop"),
      d("release", ""),
      d("release", "shop"),
      d("release", "shop", "overview"),
    ];
    expect(rayDashboardOf(list, "shop")).toBe(list[4]);
    expect(rayDashboardOf(list, "nope")).toBe(list[1]);
    expect(
      rayDashboardOf([d("template", "x"), d("release", "")], "x"),
    ).toBeNull();
  });
});
