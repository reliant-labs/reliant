// Copyright (c) 2026 Reliant Labs

/**
 * The Inference and Queues pages mounted on the shop fixture pack through the
 * real gate (MlGatedView) and client: the list, a service's tabs, a request
 * trace, and the queues page with its pending reasons. The router's search
 * and navigate are stubbed (the URL is the page's state).
 */

import "@/components/Forge/Ml/__tests__/jsdomShims";
import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { createAppQueryClient } from "@/lib/query-client";
import { createTransportScope, TransportScopeProvider } from "@/lib/transportScope";
import { createFixtureTransport } from "@/fixtures/transport";
import { shopAppPack } from "@/fixtures/shop/app";
import { SHOP_READ_ONLY_MESSAGE } from "@/fixtures/shop/index";
import { DEMO_ORG, demoNow, resetDemoNowForTests } from "@/fixtures/shop/shopStory";
import { REVISIONS, SERVICES, TRACES } from "@/fixtures/shop/model/ml/world";

const search = vi.hoisted(() => ({ current: {} as Record<string, unknown> }));
vi.mock("@tanstack/react-router", async (orig) => ({ ...(await orig<typeof import("@tanstack/react-router")>()), useSearch: () => search.current, useNavigate: () => () => {} }));
vi.mock("@/lib/analytics", () => ({ trackEvent: () => {} }));
vi.mock("@/services/controlPlane/orgs", () => ({ currentOrgId: async () => DEMO_ORG }));
vi.mock("@/components/Forge/Observability/charts/UPlotChart", () => ({ UPlotChart: ({ label }: { label: string }) => <figure data-testid="chart" aria-label={label} /> }));
vi.mock("@/components/Forge/Observability/waterfall/TraceWaterfall", () => ({ TraceWaterfall: ({ spans }: { spans: { name: string }[] }) => <ol data-testid="waterfall">{spans.map((s, i) => <li key={i}>{s.name}</li>)}</ol> }));

import { MlGatedView } from "@/components/Forge/Ml/MlRoute";

const NOW = Date.UTC(2026, 10, 26, 15, 30);

function show(view: "inference" | "queues", sub: string[] = [], q: Record<string, unknown> = {}) {
  search.current = q;
  const transport = createFixtureTransport({ pack: shopAppPack({ now: NOW }), now: demoNow, readOnly: true, readOnlyMessage: SHOP_READ_ONLY_MESSAGE });
  const scope = createTransportScope({ id: `ml-${view}-${sub.join("-")}`, transport, queryClient: createAppQueryClient(), readOnly: true });
  scope.queryClient.setDefaultOptions({ queries: { retry: false } });
  render(
    <TransportScopeProvider scope={scope}>
      <MlGatedView view={view} sub={sub} />
    </TransportScopeProvider>,
  );
}

beforeEach(() => {
  resetDemoNowForTests();
  vi.spyOn(Date, "now").mockReturnValue(NOW);
});
afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  resetDemoNowForTests();
});

describe("the Inference pages", () => {
  it("lists the services with links to each", async () => {
    show("inference");
    const table = await screen.findByTestId("ml-inference-services-table");
    expect(within(table).getByTestId(`ml-inference-services-table-row-${SERVICES.prod.id}`)).toHaveTextContent("A/B");
    expect(within(table).getByTestId(`ml-inference-services-table-row-${SERVICES.reranker.id}`)).toHaveTextContent("n/a");
    expect(screen.getByTestId("ml-kpis")).toHaveTextContent("GPUs serving");
  });

  it("opens a service on its overview with findings and the latency charts", async () => {
    show("inference", [SERVICES.prod.id]);
    expect(await screen.findByTestId("ml-inference-tabs")).toBeInTheDocument();
    expect(screen.getByTestId("ml-kpis")).toHaveTextContent("TTFT p95 · 24h");
    expect(screen.getByTestId("ml-kpis")).toHaveTextContent("+4.1%");
    expect(screen.getByTestId("ml-inference-findings")).toHaveTextContent("f-kv-cache-saturation-prod");
    expect(await screen.findByRole("figure", { name: "Time to first token" })).toBeInTheDocument();
  });

  it("shows the Changes comparison on the revisions tab", async () => {
    show("inference", [SERVICES.prod.id], { tab: "revisions" });
    const changes = await screen.findByTestId("ml-inference-changes");
    expect(changes).toHaveTextContent("support-assistant-fp8");
    expect(within(changes).getByTestId("ml-inference-arm-metrics")).toHaveTextContent("Guardrail trigger rate");
    expect(screen.getByTestId(`ml-inference-revisions-row-${REVISIONS.prodCurrent}`)).toHaveAttribute("aria-selected", "true");
  });

  it("shows each service's release-health verdict with its inference checks", async () => {
    show("inference", [SERVICES.prod.id]);
    const health = await screen.findByTestId("ml-inference-release-health");
    expect(health).toHaveTextContent("Pass");
    expect(health).toHaveTextContent("judged 25m ago");
    expect(health).toHaveTextContent(`prod promotion of`);
    const checks = within(health).getByTestId("ml-inference-checks");
    expect(within(checks).getByTestId("ml-inference-checks-row-inference_ttft")).toHaveTextContent(/TTFT p95gating.*Pass395 ms411 ms≤ 593 ms/);
    expect(within(checks).getByTestId("ml-inference-checks-row-inference_kv_cache")).toHaveTextContent(/Warn84%93%≤ 90%/);
    expect(health).toHaveTextContent("warn-only");
  });

  it("shows a check that was not evaluated as not evaluated, never as a pass", async () => {
    show("inference", [SERVICES.staging.id]);
    const health = await screen.findByTestId("ml-inference-release-health");
    expect(health).toHaveTextContent("Not proven");
    const rows = within(within(health).getByTestId("ml-inference-checks")).getAllByTestId(/^ml-inference-checks-row-/);
    expect(rows).toHaveLength(6);
    for (const row of rows) {
      expect(row).toHaveTextContent("Not evaluated");
      expect(row).not.toHaveTextContent("Pass");
    }
    expect(within(health).getByTestId("ml-inference-checks-row-inference_kv_cache")).toHaveTextContent("not collected");
  });

  it("puts a revision's checks on its detail, and none on a revision judged without them", async () => {
    show("inference", [SERVICES.prod.id], { tab: "revisions" });
    const detail = await screen.findByTestId("ml-inference-revision-detail");
    expect(within(detail).getByTestId("ml-inference-revision-checks")).toHaveTextContent("KV-cache usage");
    cleanup();
    show("inference", [SERVICES.prod.id], { tab: "revisions", sel: REVISIONS.prodPrev });
    const prev = await screen.findByTestId("ml-inference-revision-detail");
    expect(prev).toHaveTextContent("obs check passed 2 days ago");
    expect(within(prev).queryByTestId("ml-inference-revision-checks")).toBeNull();
  });

  it("explains each verdict in the list on hover: the checks' tally and when it was judged", async () => {
    show("inference");
    const table = await screen.findByTestId("ml-inference-services-table");
    // The hint's text is always in the DOM (a hidden copy that describes the trigger).
    expect(within(table).getByTestId(`ml-inference-services-table-row-${SERVICES.prod.id}`)).toHaveTextContent("Inference checks: 1 warn · 5 pass");
    expect(within(table).getByTestId(`ml-inference-services-table-row-${SERVICES.staging.id}`)).toHaveTextContent("6 not evaluated (1 gating)");
  });

  it("lists a service's request traces in Observability's explorer and opens one", async () => {
    show("inference", [SERVICES.prod.id], { tab: "traces" });
    expect(await screen.findByTestId("obs-trace-table")).toBeInTheDocument();
    cleanup();
    show("inference", [SERVICES.prod.id], { tab: "traces", sel: TRACES.slowRequest });
    expect(await screen.findByTestId("trace-detail")).toBeInTheDocument();
    fireEvent.click(await screen.findByRole("tab", { name: "Waterfall" }));
    expect(await screen.findByTestId("waterfall")).toHaveTextContent("epp.schedule");
  });

  it("draws a request trace on its own page", async () => {
    show("inference", ["traces", TRACES.slowRequest]);
    fireEvent.click(await screen.findByRole("tab", { name: "Waterfall" }));
    expect(await screen.findByTestId("waterfall")).toHaveTextContent("llm_request");
  });
});

describe("the Queues page", () => {
  it("shows the pending workloads, and the reason filter keeps one reason", async () => {
    show("queues", [], { filter: "untolerated-taint" });
    const pending = await screen.findByTestId("ml-queues-pending");
    expect(within(pending).getAllByRole("row")).toHaveLength(2);
    expect(pending).toHaveTextContent("jupyter-jon-a100-0");
    expect(screen.getByTestId("ml-kpis")).toHaveTextContent("50 / 7");
    expect(screen.getByTestId("ml-queues-preemptions")).toHaveTextContent("pretrain attempt 1");
  });

  it("explains why the DPO ablation waits", async () => {
    show("queues", [], { sel: "run_01JDDPOABLATE01/dpo/1" });
    expect(await screen.findByTestId("ml-queues-why")).toHaveTextContent("insufficient unused quota for nvidia.com/gpu in flavor h100, 32 more needed");
  });
});
