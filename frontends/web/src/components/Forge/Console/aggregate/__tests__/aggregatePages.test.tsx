// Copyright (c) 2026 Reliant Labs

/**
 * The console's aggregate pages (owner, 2026-11-27): which pages have one
 * (severalModeOf), the frame they share (scope, what one project's page
 * adds, a flush table with a pinned total row, a row per project, the idle
 * folded), and how a row drills down into one project alone — the same page
 * of its app, the shell's several dropped from the URL.
 */

import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const nav = vi.hoisted(() => ({ navigateWithShellScope: vi.fn(), setLastPick: vi.fn() }));

vi.mock("../../../../Layout/shellScopeNav", () => ({ navigateWithShellScope: nav.navigateWithShellScope }));
vi.mock("../../../../Layout/sidebar/shellProject", () => ({
  useShellLastPick: (select: (state: { set: (key: string) => void }) => unknown) => select({ set: nav.setLastPick }),
  useShellSeveral: () => ({ mode: null, rows: [] }),
  sectionsAppOf: () => null,
  deployedAppOf: () => null,
}));

// The Overview's reads, answered per app: shop is live in prod, blog is not deployed.
vi.mock("@/hooks/apps-queries", () => ({
  useApps: () => ({
    apps: [{ name: "shop", envs: [{ id: "shop-prod", name: "prod", verdict: "converged", release: "v1.2.0", deployedAt: undefined }] }],
    loading: false,
  }),
}));
vi.mock("@/hooks/organization-usage-queries", () => ({
  useProjectCosts: (orgId: string | null, apps: (string | null)[]) => apps.map((app) => ({ data: orgId && app ? { monthToDate: { usdNanos: 12_340_000_000n } } : undefined })),
}));
const figures = { series: [{ label: "requests", value: 100, values: [] }, { label: "errors", value: 3, values: [] }, { label: "p95", value: 0.25, values: [] }] };
vi.mock("@/hooks/observability-queries", () => ({
  useObservabilityOrg: () => ({ orgId: "org-1" }),
  usePanelQuery: (scope: unknown) => ({ data: scope ? figures : undefined }),
  usePanelQueries: (reads: { scope: unknown }[]) => reads.map((read) => ({ data: read.scope ? figures : undefined })),
  useIssues: () => ({ data: undefined }),
}));
// The portfolio reads the Overview takes its tests and findings from (projectsOverviewScorecard.test.tsx covers them).
vi.mock("@/hooks/test-queries", () => ({
  useTestPortfolio: () => ({ data: undefined, error: null, isPending: true, isFetching: true, refetch: () => undefined, capped: false }),
}));
vi.mock("@/hooks/vulnerability-queries", () => ({ useVulnerabilityPortfolio: () => ({ data: undefined, capped: false }) }));
vi.mock("@/hooks/release-queries", () => ({ useReleasesAcross: () => ({ data: undefined, tooMany: false }) }));
vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  useSearch: () => ({}),
  useNavigate: () => vi.fn(),
  useParams: () => ({ project: "shop" }),
}));

const { severalModeOf } = await import("../../severalProjects");
const { aggregateKinds, aggregatePageOf, hasAggregatePage } = await import("../registry");
const { AggregatePage, ProjectBreakdown, scopeLabel } = await import("../AggregatePage");
const { ProjectsOverviewPage } = await import("../../ProjectsOverview");

const APPS = [
  { key: "p1", name: "Shop", app: "shop", deployed: true },
  { key: "p2", name: "Blog", app: "blog-site", deployed: false },
];

beforeEach(() => {
  nav.navigateWithShellScope.mockClear();
  nav.setLastPick.mockClear();
});
afterEach(cleanup);

describe("severalModeOf", () => {
  it("answers aggregate for a page with a registered aggregate page, and leaves the rest as they were", () => {
    expect(severalModeOf({ kind: "overview" })).toBe("aggregate");
    expect(severalModeOf({ kind: "services" })).toBe("self");
    expect(severalModeOf({ kind: "storage" })).toBe("self");
    expect(severalModeOf({ kind: "obs-overview" })).toBe("self");
    expect(severalModeOf({ kind: "tests" })).toBe("aggregate");
    expect(severalModeOf({ kind: "tests-coverage" })).toBe("aggregate");
    expect(severalModeOf({ kind: "tests-runs" })).toBe("aggregate");
    expect(severalModeOf({ kind: "tests-flaky" })).toBe("aggregate");
    expect(severalModeOf({ kind: "releases" })).toBe("aggregate");
    expect(severalModeOf({ kind: "experiments" })).toBe("aggregate");
    expect(severalModeOf({ kind: "environments" })).toBe("aggregate");
    expect(severalModeOf({ kind: "vulnerabilities" })).toBe("aggregate");
    expect(severalModeOf({ kind: "usage" })).toBe("aggregate");
    expect(severalModeOf({ kind: "analytics", tab: "users" })).toBe("aggregate");
    expect(severalModeOf({ kind: "events" })).toBe("aggregate");
    expect(severalModeOf({ kind: "site-insights" })).toBe("aggregate");
    expect(severalModeOf({ kind: "secrets" })).toBe("sections");
    expect(severalModeOf({ kind: "release", version: "v1" })).toBe("one");
  });

  it("agrees with the registry", () => {
    expect(aggregateKinds()).toEqual([
      "overview",
      "tests",
      "tests-coverage",
      "tests-runs",
      "tests-flaky",
      "releases",
      "experiments",
      "environments",
      "vulnerabilities",
      "usage",
      "analytics",
      "events",
      "site-insights",
      "speed-insights",
    ]);
    for (const kind of aggregateKinds()) {
      const page = { kind } as Parameters<typeof hasAggregatePage>[0];
      expect(hasAggregatePage(page)).toBe(true);
      expect(aggregatePageOf(page)).not.toBeNull();
      expect(severalModeOf(page)).toBe("aggregate");
    }
    expect(aggregatePageOf({ kind: "secrets" })).toBeNull();
  });
});

describe("the aggregate frame", () => {
  function Cells({ project }: { project: { app: string } }) {
    return <span>{`${project.app} cell`}</span>;
  }

  it("says the scope, what it covers and what one project's page adds, in the subtitle: no strip, no hint banner", () => {
    render(
      <AggregatePage title="Tests" mode="many" count={2} coverage="on main" more="One project's page picks a branch.">
        <p>breakdown</p>
      </AggregatePage>,
    );
    expect(screen.getByRole("heading", { level: 1, name: "Tests" })).toBeInTheDocument();
    expect(screen.getByTestId("aggregate-scope")).toHaveTextContent("2 projects, on main. One project's page picks a branch.");
    expect(screen.queryByTestId("aggregate-totals")).toBeNull();
    expect(screen.queryByTestId("drill-down-hint")).toBeNull();
    expect(screen.queryByRole("note")).toBeNull();
    expect(screen.getByText("breakdown")).toBeInTheDocument();
    expect(scopeLabel("all", 12)).toBe("Every project");
    expect(scopeLabel("many", 1)).toBe("1 project");
  });

  it("pins the backend's totals as an All projects row, first under the header", () => {
    render(
      <ProjectBreakdown
        projects={APPS}
        page={{ kind: "tests" }}
        columns={[{ header: "Pass rate", align: "end" }]}
        Cells={Cells}
        total={<span>92.4%</span>}
        totalSub="2 projects with runs"
      />,
    );
    const rows = screen.getAllByRole("row");
    expect(rows[1]).toBe(screen.getByTestId("aggregate-total"));
    expect(within(rows[1]!).getByText("All projects")).toBeInTheDocument();
    expect(within(rows[1]!).getByText("92.4%")).toBeInTheDocument();
    expect(within(rows[1]!).getByText("2 projects with runs")).toBeInTheDocument();
    // The total row opens nothing: it is not one project.
    expect(rows[1]!.tagName).toBe("DIV");
  });

  it("sorts by a sortable column, a project with no value last either way", async () => {
    const user = userEvent.setup();
    const apps = [...APPS, { key: "p3", name: "Docs", app: "docs", deployed: true }];
    const value: Record<string, number | null> = { shop: 2, "blog-site": null, docs: 5 };
    render(<ProjectBreakdown projects={apps} page={{ kind: "tests" }} columns={[{ header: "Flaky", align: "end", sortValue: (project) => value[project.app] ?? null }]} Cells={Cells} />);
    const order = () => screen.getAllByTestId(/^aggregate-row-/).map((row) => row.getAttribute("data-testid"));
    expect(order()).toEqual(["aggregate-row-p1", "aggregate-row-p2", "aggregate-row-p3"]);
    await user.click(screen.getByRole("button", { name: "Flaky" }));
    expect(order()).toEqual(["aggregate-row-p3", "aggregate-row-p1", "aggregate-row-p2"]);
    expect(screen.getByRole("columnheader", { name: "Flaky" })).toHaveAttribute("aria-sort", "descending");
    await user.click(screen.getByRole("button", { name: "Flaky" }));
    expect(order()).toEqual(["aggregate-row-p1", "aggregate-row-p3", "aggregate-row-p2"]);
  });

  it("links each row to that project's own page, and drills down into that project alone", async () => {
    const user = userEvent.setup();
    render(<ProjectBreakdown projects={APPS} page={{ kind: "tests-coverage" }} columns={[{ header: "Coverage" }]} Cells={Cells} />);
    const shop = screen.getByTestId("aggregate-row-p1");
    // The href is the one-project page: it carries no several (`?projects=`).
    expect(shop).toHaveAttribute("href", "/forge/p/shop/tests/coverage");
    expect(screen.getByTestId("aggregate-row-p2")).toHaveAttribute("href", "/forge/p/blog-site/tests/coverage");
    expect(within(shop).getByText("shop cell")).toBeInTheDocument();
    await user.click(shop);
    expect(nav.setLastPick).toHaveBeenCalledWith("p1");
    // A scope of undefined drops the shell's several: the page there is one project's.
    expect(nav.navigateWithShellScope).toHaveBeenCalledWith(undefined, { to: "/forge/p/shop/tests/coverage" });
  });

  it("says when a project has no access, opens nothing it cannot show, and folds the projects with no data into one row", async () => {
    const user = userEvent.setup();
    render(
      <ProjectBreakdown
        projects={APPS}
        page={{ kind: "tests" }}
        columns={[{ header: "Pass rate", align: "end" }]}
        Cells={Cells}
        accessOf={(project) => (project.key === "p1" ? "no-access" : "no-data")}
      />,
    );
    const shop = screen.getByTestId("aggregate-row-p1");
    expect(shop.tagName).toBe("DIV");
    expect(within(shop).getByText("No access")).toBeInTheDocument();
    expect(within(shop).queryByText("shop cell")).toBeNull();
    // Blog has no data: it is folded, named in the one disclosure row.
    expect(screen.queryByTestId("aggregate-row-p2")).toBeNull();
    const fold = screen.getByTestId("aggregate-idle-toggle");
    expect(fold).toHaveTextContent("1 project with no data yet");
    expect(fold).toHaveTextContent("Blog");
    expect(fold).toHaveAttribute("aria-expanded", "false");
    await user.click(fold);
    const blog = screen.getByTestId("aggregate-row-p2");
    expect(blog).toHaveAttribute("href", "/forge/p/blog-site/tests");
    expect(within(blog).getByText("No data yet")).toBeInTheDocument();
  });

  it("tells two projects of one name apart by their path", () => {
    const twins = [
      { key: "a", name: "infra", app: "infra", deployed: true, path: "/home/alex/code/infra" },
      { key: "b", name: "infra", app: "infra-work", deployed: true, path: "/home/alex/work/infra" },
    ];
    render(<ProjectBreakdown projects={twins} page={{ kind: "tests" }} columns={[{ header: "Pass rate" }]} Cells={Cells} />);
    expect(within(screen.getByTestId("aggregate-row-a")).getByText("infra (~/code/infra)")).toBeInTheDocument();
    expect(within(screen.getByTestId("aggregate-row-b")).getByText("infra (~/work/infra)")).toBeInTheDocument();
  });
});

describe("the Overview's aggregate page", () => {
  it("is a scorecard: no totals strip and no hint, a row per active project opening its Overview, the idle folded", () => {
    render(<ProjectsOverviewPage page={{ kind: "overview" }} apps={APPS} mode="many" />);
    expect(screen.getByTestId("projects-overview")).toBeInTheDocument();
    expect(screen.getByTestId("aggregate-scope")).toHaveTextContent("1 active of 2 projects. Prod over the last 24 hours, tests and coverage on each default branch, cost month to date.");
    expect(screen.queryByTestId("aggregate-totals")).toBeNull();
    expect(screen.queryByTestId("drill-down-hint")).toBeNull();

    const shop = screen.getByTestId("projects-overview-row-p1");
    expect(shop).toHaveAttribute("href", "/forge/p/shop");
    expect(within(shop).getByText("Healthy")).toBeInTheDocument();
    expect(within(shop).getByText("v1.2.0")).toBeInTheDocument();
    expect(within(shop).getByText("$12.34")).toBeInTheDocument();
    expect(within(shop).getByText("3")).toBeInTheDocument();

    // Blog has nothing deployed, tested or released: it is in the idle fold, not a row of its own.
    expect(screen.queryByTestId("projects-overview-row-p2")).toBeNull();
    expect(screen.getByTestId("scorecard-idle-toggle")).toHaveTextContent("1 project with nothing deployed or tested");
  });
});
