// Copyright (c) 2026 Reliant Labs

import "@/components/Forge/Ml/__tests__/jsdomShims";

/**
 * Inference over REAL answers: the protojson in ./recorded (README.md there),
 * recorded by control-plane's serving integration test from a real release
 * ledger and vLLM-shaped metrics. prod's service reports TTFT, ITL, e2e,
 * errors, tokens and KV cache; staging's reports nothing. SLO, cost, GPUs and
 * replicas have no source, so every unset number must read "not collected"
 * (never 0, NaN or "$0"). Also: no service yet is the how-to-get-one state,
 * and FEATURE_NOT_ENTITLED is the access page.
 */

import { fromJson, type JsonValue } from "@bufbuild/protobuf";
import { Code, ConnectError, createRouterTransport, type Transport } from "@connectrpc/connect";
import { cleanup, render, screen, within } from "@testing-library/react";
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { afterEach, describe, expect, it, vi } from "vitest";

import { GetMlInferenceServiceResponseSchema, ListMlInferenceServicesResponseSchema, MlEarlyAccessService } from "@/gen/controlplane/services/ml_early_access/v1/ml_early_access_pb";
import { OrganizationService } from "@/gen/controlplane/services/organization/v1/organization_pb";
import { createAppQueryClient } from "@/lib/query-client";
import { createTransportScope, TransportScopeProvider } from "@/lib/transportScope";
import type { MlView } from "@/components/Forge/Console/paths";

import listJson from "./recorded/list_ml_inference_services.json";
import serviceJson from "./recorded/get_ml_inference_service.json";

vi.mock("@/lib/analytics", () => ({ trackEvent: () => {} }));
vi.mock("@/services/controlPlane/orgs", () => ({ currentOrgId: async () => "org-ml" }));
vi.mock("@/components/Forge/Observability/charts/UPlotChart", () => ({ UPlotChart: () => <figure data-testid="chart" /> }));

import { MlGatedView } from "@/components/Forge/Ml/MlRoute";

const PROD = "shop.prod.support-assistant";
const STAGING = "shop.staging.support-assistant";

type Answer = "recorded" | "empty" | "not-entitled" | "older-server";

/** The recorded answer as a control plane before per-service verdicts sends it: no checks, detail, time or evidence. */
function olderServer(json: unknown): JsonValue {
  const copy = structuredClone(json) as { service: Record<string, unknown>; revisions: Record<string, unknown>[] };
  for (const k of ["checks", "verdict", "verdictDetail", "verdictCheckedAt", "verdictEvidence"]) delete copy.service[k];
  for (const r of copy.revisions) for (const k of ["checks", "verdict", "verdictDetail"]) delete r[k];
  return copy as unknown as JsonValue;
}

function transportFor(answer: Answer): Transport {
  const refuse = () => {
    throw new ConnectError("ml is not enabled", Code.PermissionDenied, new Headers({ "x-forge-error-reason": "FEATURE_NOT_ENTITLED" }));
  };
  return createRouterTransport(({ service }) => {
    service(OrganizationService, {
      getMyOrgEntitlements: () => ({ features: [{ feature: "ml", enabled: true }] }),
    });
    // Every other ML rpc (series, events and alerts go through other services) is left
    // unimplemented, as on a real control plane.
    service(MlEarlyAccessService, {
      listMlInferenceServices: () => (answer === "not-entitled" ? refuse() : answer === "empty" ? {} : fromJson(ListMlInferenceServicesResponseSchema, listJson as unknown as JsonValue)),
      getMlInferenceService: () => fromJson(GetMlInferenceServiceResponseSchema, answer === "older-server" ? olderServer(serviceJson) : (serviceJson as unknown as JsonValue)),
    });
  });
}

function mount(view: MlView, sub: string[] = [], answer: Answer = "recorded") {
  const scope = createTransportScope({ id: `ml-real-${view}-${sub.join("-")}`, transport: transportFor(answer), queryClient: createAppQueryClient(), readOnly: true });
  scope.queryClient.setDefaultOptions({ queries: { retry: false } });
  const root = createRootRoute();
  const route = createRoute({ getParentRoute: () => root, path: "$", validateSearch: (s: Record<string, unknown>) => s, component: () => <MlGatedView view={view} sub={sub} /> });
  const router = createRouter({ routeTree: root.addChildren([route]), history: createMemoryHistory({ initialEntries: ["/x"] }) });
  render(
    <TransportScopeProvider scope={scope}>
      <RouterProvider router={router} />
    </TransportScopeProvider>,
  );
}

afterEach(() => cleanup());

const noNumbersInvented = (el: HTMLElement) => {
  expect(el.textContent).not.toMatch(/NaN|\$0\b|\$—|0×|Infinity/);
};

describe("ML Inference on real ledger and vLLM data", () => {
  it("services: prod's measured SLIs, staging's not collected, no SLO, cost or GPUs invented", async () => {
    mount("inference");
    const table = await screen.findByTestId("ml-inference-services-table");
    const prod = within(table).getByTestId(`ml-inference-services-table-row-${PROD}`);
    expect(prod).toHaveTextContent("195 ms");
    expect(prod).toHaveTextContent("24 ms");
    expect(prod).toHaveTextContent("975 ms");
    expect(prod).toHaveTextContent("2.0%");
    expect(prod).toHaveTextContent("25%");
    expect(prod).toHaveTextContent("0.2");
    expect(prod).toHaveTextContent("no SLO");
    // Every inference check passed, but the env's promotion had no request telemetry: not proven, never a pass.
    expect(prod).toHaveTextContent("Not proven");
    expect(prod).toHaveTextContent("Inference checks: 6 pass");
    const staging = within(table).getByTestId(`ml-inference-services-table-row-${STAGING}`);
    expect(staging).toHaveTextContent("Not checked");
    expect(staging).not.toHaveTextContent("Inference checks");
    expect(within(staging).getAllByText("not collected").length).toBeGreaterThanOrEqual(6);
    expect(staging).not.toHaveTextContent("n/a");
    noNumbersInvented(table);
    const kpis = screen.getByTestId("ml-kpis");
    expect(kpis).toHaveTextContent("Requests/s now0.2");
    expect(kpis).toHaveTextContent("no price sheet");
    expect(kpis).toHaveTextContent("GPUs servingnot collected");
    noNumbersInvented(kpis);
  });

  it("service: the revision from the ledger, KPIs with not collected where nothing measured", async () => {
    mount("inference", [PROD]);
    const kpis = await screen.findByTestId("ml-kpis");
    expect(kpis).toHaveTextContent("TTFT p95 · 24h195 ms");
    expect(kpis).toHaveTextContent("no SLO declared");
    expect(kpis).toHaveTextContent("replicas and GPUs not collected");
    expect(kpis).toHaveTextContent("cost not collected");
    noNumbersInvented(kpis);
    expect(screen.getByTestId("ml-inference-tabs")).toBeInTheDocument();
  });

  it("service: the control plane's verdict with its six inference checks, not proven though every check passed", async () => {
    mount("inference", [PROD]);
    const health = await screen.findByTestId("ml-inference-release-health");
    expect(health).toHaveTextContent("Not proven");
    expect(health).toHaveTextContent("prod promotion of v2");
    expect(health).toHaveTextContent("no request telemetry");
    const rows = within(within(health).getByTestId("ml-inference-checks")).getAllByTestId(/^ml-inference-checks-row-/);
    expect(rows.map((r) => r.dataset.testid)).toEqual(
      ["inference_ttft", "inference_itl", "inference_e2e_latency", "inference_error_rate", "inference_throughput", "inference_kv_cache"].map((c) => `ml-inference-checks-row-${c}`),
    );
    expect(rows[0]).toHaveTextContent(/TTFT p95.*Pass195 ms195 ms≤ 293 ms/);
    noNumbersInvented(health);
  });

  it("service from an older control plane: the verdict says not checked, and no checks table, never an error", async () => {
    mount("inference", [PROD], "older-server");
    const health = await screen.findByTestId("ml-inference-release-health");
    expect(health).toHaveTextContent("Not checked");
    expect(health).toHaveTextContent("No release-health check has judged");
    expect(within(health).queryByTestId("ml-inference-checks")).toBeNull();
    expect(screen.queryByTestId("ml-error")).toBeNull();
  });

  it("service: the revisions tab lists the live release", async () => {
    mount("inference", [PROD]);
    await screen.findByTestId("ml-inference-tabs");
    expect(screen.getByTestId("ml-inference-tabs")).toHaveTextContent("Revisions1");
  });

  it("no service on the ledger: how to get one, never an empty table of zeros", async () => {
    mount("inference", [], "empty");
    expect(await screen.findByTestId("ml-inference-empty")).toHaveTextContent("forge.Manifests");
    expect(screen.queryByTestId("ml-inference-services-table")).toBeNull();
  });

  it("FEATURE_NOT_ENTITLED: the access page", async () => {
    mount("inference", [], "not-entitled");
    expect(await screen.findByTestId("ml-access-page")).toBeInTheDocument();
  });
});
