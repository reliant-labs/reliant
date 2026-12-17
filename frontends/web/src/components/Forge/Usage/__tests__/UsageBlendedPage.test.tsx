// Copyright (c) 2026 Reliant Labs

/**
 * The blended Usage page (dev-docs/design/group-console.md): month to date
 * and the forecast summed over the shown apps (basis kept, an unmeasured
 * figure never $0), one chart, a by-app split and the drivers merged, each
 * tagged; `?only=` narrows; an app with nothing deployed is named, never read.
 */

import { cleanup, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

vi.mock("@/hooks/apps-queries", async () => {
  const { blendSummaries } = await import("../../Security/__tests__/blendTestHarness");
  return { useApps: () => ({ apps: blendSummaries, loading: false }) };
});
vi.mock("@/fixtures/scope", () => ({ AppScopeProvider: ({ children }: { children: React.ReactNode }) => <>{children}</> }));
vi.mock("../../../Layout/sidebar/shellProject", () => ({
  useShellLastPick: (select: (state: { set: (key: string) => void }) => unknown) => select({ set: () => {} }),
  useShellSeveral: () => ({ mode: null, rows: [] }),
  sectionsAppOf: () => null,
  deployedAppOf: () => null,
}));
vi.mock("../../Observability/charts/UPlotChart", () => ({ UPlotChart: ({ series }: { series: { label: string }[] }) => <div data-testid="usage-chart">{series.map((s) => s.label).join(",")}</div> }));
vi.mock("@/hooks/observability-queries", () => ({ useObservabilityOrg: () => ({ orgId: "org-1" }) }));

const reads = vi.hoisted(() => ({ cost: [] as string[] }));

const DAY = 86_400n;
const amount = (usdNanos: bigint | undefined, basis = "estimated") => (usdNanos === undefined ? undefined : { usdNanos, basis, lowerBound: false, unpricedDimensions: [] });
const list = (usdNanos: bigint) => ({ usdNanos, basis: "list", lowerBound: false, unpricedDimensions: [] });

function cost(app: string, dollars: bigint, forecast: bigint | undefined) {
  return {
    monthToDate: amount(dollars * 1_000_000_000n),
    forecast: { amount: amount(forecast === undefined ? undefined : forecast * 1_000_000_000n), unavailableReason: forecast === undefined ? "Not enough measured hours yet" : "" },
    lastPeriod: amount(dollars * 2n * 1_000_000_000n, "invoiced"),
    daily: [20_000n, 20_001n].map((day) => ({ day: { seconds: day * DAY, nanos: 0 }, category: "compute", environmentId: `${app}-prod`, list: list((dollars * 1_000_000_000n) / 2n), quantities: [], partial: false })),
    drivers: [{ deploymentId: `${app}-api`, deploymentName: `${app}-api`, environmentId: `${app}-prod`, environmentName: "prod", tier: "backend", category: "compute", list: list(dollars * 1_000_000_000n), share: 1, quantities: [], deleted: false }],
  };
}

const COSTS: Record<string, ReturnType<typeof cost>> = { shop: cost("shop", 10n, 30n), blog: cost("blog", 4n, undefined) };
const answers = new Map<string, unknown>();

vi.mock("@/hooks/organization-usage-queries", () => ({
  useProjectCost: (_orgId: string | null, app: string) => {
    reads.cost.push(app);
    if (!answers.has(app)) answers.set(app, { data: COSTS[app], isLoading: false, error: null });
    return answers.get(app);
  },
}));

const { renderBlended } = await import("../../Security/__tests__/blendTestHarness");
const { UsageBlendedPage } = await import("../UsageBlendedPage");

afterEach(() => {
  cleanup();
  reads.cost.length = 0;
});

describe("UsageBlendedPage", () => {
  it("sums the shown apps' month, keeps the basis, and says an app's missing forecast as a lower bound, never $0", async () => {
    renderBlended(UsageBlendedPage, { kind: "usage" }, "/forge/p/shop/usage");
    const headline = await screen.findByTestId("usage-headline");
    expect(headline).toHaveTextContent("$14.00");
    expect(headline).toHaveTextContent("Estimated · final on the invoice");
    // Blog has no forecast yet: the sum is at least shop's, never blog's as $0.
    expect(headline).toHaveTextContent("≥ $30.00");
    expect(headline).toHaveTextContent("$28.00");
    expect(screen.getByTestId("usage-chart")).toHaveTextContent("Hosted compute");
  });

  it("splits the month by app and merges the drivers, each tagged with its app", async () => {
    renderBlended(UsageBlendedPage, { kind: "usage" }, "/forge/p/shop/usage");
    const byApp = await screen.findByTestId("usage-by-app");
    expect(within(within(byApp).getByTestId("usage-by-app-shop")).getByTestId("app-tag-shop")).toBeInTheDocument();
    expect(within(byApp).getByTestId("usage-by-app-blog")).toHaveTextContent("$4.00");
    const drivers = screen.getByTestId("usage-drivers");
    const rows = within(drivers).getAllByRole("row").slice(1);
    expect(rows.map((row) => row.getAttribute("data-testid"))).toEqual(["usage-driver-shop-prod-shop-api", "usage-driver-blog-prod-blog-api"]);
    expect(within(rows[1]!).getByTestId("app-tag-blog")).toBeInTheDocument();
    // Its pill says it is not deployed (Console/severalProjects.tsx ProjectFilter): no notes line repeats it.
    expect(screen.getByTestId("project-filter-draft")).toHaveAccessibleDescription("Not deployed");
    expect(screen.queryByTestId("blend-notes")).toBeNull();
    expect(reads.cost).not.toContain("draft");
    expect(screen.queryByText(/select one project/i)).toBeNull();
  });

  it("narrows to one app with ?only=", async () => {
    renderBlended(UsageBlendedPage, { kind: "usage" }, "/forge/p/shop/usage?only=blog");
    const headline = await screen.findByTestId("usage-headline");
    expect(headline).toHaveTextContent("$4.00");
    // One app is all of the total: no "By app" split.
    expect(screen.queryByTestId("usage-by-app")).toBeNull();
    expect(reads.cost).not.toContain("shop");
  });
});
