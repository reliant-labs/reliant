// Copyright (c) 2026 Reliant Labs

import "@/components/Forge/Ml/__tests__/jsdomShims";

/**
 * The Queues page mounted through the real gate over the shop fixture pack:
 * a quota nobody reports reads "not collected" with what would report it
 * (never 0, never a full meter), usage stays real, an inactive queue's
 * workload carries its reason, and pod start draws its stages and the
 * slowest pods.
 */

import { cleanup, render, screen, within } from "@testing-library/react";
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { createAppQueryClient } from "@/lib/query-client";
import { createTransportScope, TransportScopeProvider } from "@/lib/transportScope";
import { createFixtureTransport } from "@/fixtures/transport";
import { shopAppPack } from "@/fixtures/shop/app";
import { SHOP_READ_ONLY_MESSAGE } from "@/fixtures/shop/index";
import { DEMO_ORG, demoNow, resetDemoNowForTests } from "@/fixtures/shop/shopStory";

vi.mock("@/lib/analytics", () => ({ trackEvent: () => {} }));
vi.mock("@/services/controlPlane/orgs", () => ({ currentOrgId: async () => DEMO_ORG }));
vi.mock("@/components/Forge/Observability/charts/UPlotChart", () => ({ UPlotChart: () => <figure data-testid="chart" /> }));
vi.mock("@/components/Forge/Ml/Training/MlTrainingView", () => ({ MlTrainingView: () => null }));
vi.mock("@/components/Forge/Ml/Evals/MlEvalsView", () => ({ MlEvalsView: () => null }));
vi.mock("@/components/Forge/Ml/Models/MlModelsView", () => ({ MlModelsView: () => null }));
vi.mock("@/components/Forge/Ml/Inference/MlInferenceView", () => ({ MlInferenceView: () => null }));
vi.mock("@/components/Forge/Ml/Overview/MlOverviewView", () => ({ MlOverviewView: () => null }));

import { MlGatedView } from "@/components/Forge/Ml/MlRoute";

function mount(search = "") {
  const transport = createFixtureTransport({ pack: shopAppPack({ now: demoNow() }), now: demoNow, readOnly: true, readOnlyMessage: SHOP_READ_ONLY_MESSAGE });
  const scope = createTransportScope({ id: "ml-queues", transport, queryClient: createAppQueryClient(), readOnly: true });
  scope.queryClient.setDefaultOptions({ queries: { retry: false } });
  const root = createRootRoute();
  const route = createRoute({ getParentRoute: () => root, path: "$", validateSearch: (s: Record<string, unknown>) => s, component: () => <MlGatedView view="queues" sub={[]} /> });
  const router = createRouter({ routeTree: root.addChildren([route]), history: createMemoryHistory({ initialEntries: [`/x${search}`] }) });
  render(
    <TransportScopeProvider scope={scope}>
      <RouterProvider router={router} />
    </TransportScopeProvider>,
  );
}

beforeEach(() => resetDemoNowForTests());
afterEach(() => {
  cleanup();
  resetDemoNowForTests();
});

describe("ML Queues page", () => {
  it("a quota nobody reports reads not collected with its source; usage stays real", async () => {
    mount();
    const table = await screen.findByTestId("ml-queues-queues");
    const serving = within(table).getByText("serving").closest("tr")!;
    expect(within(serving).getByTestId("ml-queues-quota-not-collected")).toHaveTextContent("not collected");
    // Used is the replicas' 11 L4s, with no meter against a quota nobody knows.
    expect(serving).toHaveTextContent("11");
    const gap = screen.getByTestId("ml-queues-quota-gap");
    expect(gap).toHaveTextContent("batch-offline, serving");
    expect(gap).toHaveTextContent("spec.resourceGroups");
    // team-research's quota is collected: a number, not "not collected".
    const research = within(table).getByText("team-research").closest("tr")!;
    expect(within(research).queryByTestId("ml-queues-quota-not-collected")).toBeNull();
    expect(research).toHaveTextContent("48");
  });

  it("an inactive queue's workload carries its reason, and the reason filter names it", async () => {
    mount();
    const pending = await screen.findByTestId("ml-queues-pending");
    const row = within(pending).getByText("Inactive queue").closest("tr")!;
    expect(row).toHaveTextContent("embed-backfill-catalog-1203");
    expect(within(row).getByTitle(/resource requests are not in the cluster inventory/)).toHaveTextContent("—");
    expect(screen.getByRole("group", { name: "Filter by reason" })).toHaveTextContent("Inactive queue 1");
  });

  it("pod start: stages with p50, p95 and share, and the slowest pods", async () => {
    mount();
    const ps = await screen.findByTestId("ml-queues-pod-start");
    expect(ps).toHaveTextContent("image pull");
    expect(ps).toHaveTextContent("Top cause");
    expect(screen.getByText("Slowest pod starts")).toBeInTheDocument();
  });
});
