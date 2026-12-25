// Copyright (c) 2026 Reliant Labs

import "@/components/Forge/Ml/__tests__/jsdomShims";

/**
 * Inference over Ray Serve services, as control-plane's
 * ListMlInferenceServices / GetMlInferenceService return them for a KubeRay
 * RayService (internal/mlserving ray.go, existing fields only): runtime "Ray
 * Serve", no model or env, revisions = its Ray clusters (active, pending),
 * the state and Serve applications in the revisions' config facts, and only
 * the SLIs Ray Serve's HTTP metrics measure (requests, e2e p95, errors). The
 * answers are the REAL k3d recordings in ./recorded/ray (README.md there): a
 * CPU RayService serving, then mid-upgrade to a Ray cluster that never gets
 * ready. Every figure Ray Serve does not report must read "n/a" or "not
 * collected", never 0 or NaN; the demo world's two Ray services read the same.
 */

import { fromJson, type JsonValue } from "@bufbuild/protobuf";
import { createRouterTransport, type Transport } from "@connectrpc/connect";
import { cleanup, render, screen, within } from "@testing-library/react";
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { afterEach, describe, expect, it, vi } from "vitest";

import { GetMlInferenceServiceResponseSchema, ListMlInferenceServicesResponseSchema, MlEarlyAccessService, type GetMlInferenceServiceResponse } from "@/gen/controlplane/services/ml_early_access/v1/ml_early_access_pb";
import { OrganizationService } from "@/gen/controlplane/services/organization/v1/organization_pb";
import { createAppQueryClient } from "@/lib/query-client";
import { createTransportScope, TransportScopeProvider } from "@/lib/transportScope";
import { answerMl } from "@/fixtures/shop/handlers/ml";
import { RAY_SERVE_IDS } from "@/fixtures/shop/model/ml/rayServe";

import { isRayServe, rayApplications, rayServeState } from "../inferenceModel";

vi.mock("@/lib/analytics", () => ({ trackEvent: () => {} }));
vi.mock("@/services/controlPlane/orgs", () => ({ currentOrgId: async () => "org-ml" }));
vi.mock("@/components/Forge/Observability/charts/UPlotChart", () => ({ UPlotChart: () => <figure data-testid="chart" /> }));

import { MlGatedView } from "@/components/Forge/Ml/MlRoute";

import listJson from "./recorded/ray/list_ml_inference_services_ray_serve.json";
import upgradingJson from "./recorded/ray/get_ml_inference_service_ray_serve.json";
import runningJson from "./recorded/ray/get_ml_inference_service_ray_serve_running.json";

const ID = "ray:ml-ray-serving-e2e/serve/echo";

function transportFor(detail: "upgrading" | "running"): Transport {
  return createRouterTransport(({ service }) => {
    service(OrganizationService, { getMyOrgEntitlements: () => ({ features: [{ feature: "ml", enabled: true }] }) });
    service(MlEarlyAccessService, {
      listMlInferenceServices: () => fromJson(ListMlInferenceServicesResponseSchema, listJson as unknown as JsonValue),
      getMlInferenceService: () => fromJson(GetMlInferenceServiceResponseSchema, (detail === "upgrading" ? upgradingJson : runningJson) as unknown as JsonValue),
    });
  });
}

function mount(sub: string[] = [], search = "", detail: "upgrading" | "running" = "upgrading") {
  const scope = createTransportScope({ id: `ml-ray-${sub.join("-")}-${search}-${detail}`, transport: transportFor(detail), queryClient: createAppQueryClient(), readOnly: true });
  scope.queryClient.setDefaultOptions({ queries: { retry: false } });
  const root = createRootRoute();
  const route = createRoute({ getParentRoute: () => root, path: "$", validateSearch: (s: Record<string, unknown>) => s, component: () => <MlGatedView view="inference" sub={sub} /> });
  const router = createRouter({ routeTree: root.addChildren([route]), history: createMemoryHistory({ initialEntries: [`/x${search}`] }) });
  render(
    <TransportScopeProvider scope={scope}>
      <RouterProvider router={router} />
    </TransportScopeProvider>,
  );
}

afterEach(() => cleanup());

const noNumbersInvented = (el: HTMLElement) => expect(el.textContent).not.toMatch(/NaN|\$0\b|\$—|0×|Infinity/);

describe("Inference over a real Ray Serve recording", () => {
  it("services: a Ray Serve row with its measured requests, latency and errors, and no model, tokens or KV cache", async () => {
    mount();
    const table = await screen.findByTestId("ml-inference-services-table");
    const row = within(table).getByTestId(`ml-inference-services-table-row-${ID}`);
    expect(row).toHaveTextContent("echo");
    expect(row).toHaveTextContent("Ray Serve");
    expect(row).toHaveTextContent("serve"); // the namespace stands in for the env
    expect(row).toHaveTextContent("no model");
    expect(row).toHaveTextContent("v2");
    expect(row).toHaveTextContent("13 ms"); // e2e p95
    expect(row).toHaveTextContent("9.1%"); // 6 of 66 requests answered 500
    // TTFT and ITL do not apply to a service that generates no tokens; KV cache was not collected.
    expect(within(row).getAllByText("n/a")).toHaveLength(2);
    expect(row).toHaveTextContent("not collected");
    noNumbersInvented(row);
  });

  it("service mid-upgrade: upgrading, the active Ray cluster serving and the pending one named, no Engine tab", async () => {
    mount([ID]);
    const meta = await screen.findByTestId("ml-inference-ray-meta");
    expect(meta).toHaveTextContent("Upgrading");
    expect(meta).toHaveTextContent("serving echo-00001 · v1");
    expect(meta).toHaveTextContent("pending echo-00002 · v2");
    expect(meta).toHaveTextContent("Ray Serve on ml-ray-serving-e2e");
    const kpis = screen.getByTestId("ml-kpis");
    expect(kpis).toHaveTextContent("Requests/s now0.11 Serve endpoints"); // 0.073/s: 66 requests over 15 minutes
    expect(kpis).toHaveTextContent("e2e p95 · 15m13 ms");
    expect(kpis).toHaveTextContent("Errors · 15m9.09%");
    expect(kpis).toHaveTextContent("StateUpgrading");
    expect(kpis).toHaveTextContent("echo-00002 coming up");
    expect(kpis).not.toHaveTextContent(/TTFT|tokens|GPU|\$/);
    noNumbersInvented(kpis);
    const tabs = screen.getByTestId("ml-inference-tabs");
    expect(tabs).not.toHaveTextContent("Engine");
    expect(tabs).toHaveTextContent("Revisions2");
  });

  it("revisions: the active and pending Ray clusters, their heads, releases and traffic", async () => {
    mount([ID], "?tab=revisions");
    const table = await screen.findByTestId("ml-inference-revisions");
    const active = within(table).getByTestId(`ml-inference-revisions-row-${ID}/echo-00001`);
    const pending = within(table).getByTestId(`ml-inference-revisions-row-${ID}/echo-00002`);
    expect(active).toHaveTextContent("echo-00001");
    expect(active).toHaveTextContent("Active");
    expect(active).toHaveTextContent("v1");
    expect(active).toHaveTextContent("Ready");
    expect(pending).toHaveTextContent("Pending");
    expect(pending).toHaveTextContent("v2");
    expect(pending).toHaveTextContent("Not ready");
    noNumbersInvented(table);
    const detail = screen.getByTestId("ml-inference-revision-detail");
    expect(detail).toHaveTextContent("it serves every request");
    expect(screen.getByText(/serves until echo-00002 is ready/)).toBeInTheDocument();
  });

  it("running: the Serve application and its deployment on the active Ray cluster", async () => {
    mount([ID], "?tab=revisions", "running");
    const apps = await screen.findByTestId("ml-inference-ray-apps");
    expect(apps).toHaveTextContent("echo");
    expect(apps).toHaveTextContent("RUNNING · Echo HEALTHY");
    const meta = screen.getByTestId("ml-inference-ray-meta");
    expect(meta).toHaveTextContent("Running");
    expect(meta).not.toHaveTextContent("pending");
  });
});

describe("the demo world's Ray Serve services", () => {
  const NOW = Date.UTC(2026, 10, 26, 15, 30);
  const method = (name: string) => MlEarlyAccessService.methods.find((m) => m.localName === name)!;
  const ask = <T,>(name: string, req: object) => answerMl(method(name), { orgId: "org", ...req }, () => NOW) as unknown as T;

  it("lists a healthy and a mid-upgrade Ray Serve service beside the ledger's", () => {
    const { services } = ask<{ services: { id: string; runtime: string; ttftP95Ms: number; rps: number }[] }>("listMlInferenceServices", {});
    const ray = services.filter((s) => isRayServe({ id: s.id, runtime: s.runtime }));
    expect(ray.map((s) => s.id)).toEqual([RAY_SERVE_IDS.router, RAY_SERVE_IDS.embed]);
    for (const s of ray) {
      expect(Number.isNaN(s.ttftP95Ms)).toBe(true);
      expect(s.rps).toBeGreaterThan(0);
    }
  });

  it("reads the router running and doc-embed upgrading, as the recording does", () => {
    const router = ask<GetMlInferenceServiceResponse>("getMlInferenceService", { serviceId: RAY_SERVE_IDS.router });
    expect(rayServeState(router.revisions)).toMatchObject({ state: "running", label: "Running", tone: "success", pending: undefined });
    expect(rayApplications(router.revisions[0])).toEqual([{ name: "router", status: "RUNNING · Classifier HEALTHY, Router HEALTHY" }]);
    const embed = ask<GetMlInferenceServiceResponse>("getMlInferenceService", { serviceId: RAY_SERVE_IDS.embed });
    const st = rayServeState(embed.revisions);
    expect(st).toMatchObject({ state: "upgrading", label: "Upgrading", tone: "info", reason: "BothActivePendingClustersExist" });
    expect(st.active?.cluster).toBe("doc-embed-7xq2w");
    expect(st.pending).toMatchObject({ cluster: "doc-embed-c4n9d", head: "not ready" });
    expect(embed.revisions.map((r) => r.trafficShare)).toEqual([1, 0]);
  });

  it("reads the same state out of the recorded answer", () => {
    const rec = fromJson(GetMlInferenceServiceResponseSchema, upgradingJson as unknown as JsonValue);
    expect(rayServeState(rec.revisions)).toMatchObject({ state: "upgrading", reason: "BothActivePendingClustersExist", serveEndpoints: "1" });
  });
});
