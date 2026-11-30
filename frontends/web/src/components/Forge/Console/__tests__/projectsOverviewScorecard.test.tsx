// Copyright (c) 2026 Reliant Labs

/**
 * The Overview of several projects as a scorecard (ProjectsOverview.tsx,
 * owner mockup "A · Scorecard"): the pinned "All projects" row's honest
 * totals (errors from ONE read across the projects, p95 never combined,
 * tests weighted by runs and coverage by statements as the servers total
 * them, findings and cost summed per project), the idle fold, sorting, and
 * the rows as links into one project alone.
 */

import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { ObsScope } from "@/services/controlPlane/observability/types";

const state = vi.hoisted(() => ({
  scopes: [] as (ObsScope | null)[],
  portfolio: [] as unknown[],
  testsCapped: false,
  navigateWithShellScope: vi.fn(),
  setLastPick: vi.fn(),
}));

vi.mock("../../../Layout/shellScopeNav", () => ({ navigateWithShellScope: state.navigateWithShellScope }));
vi.mock("../../../Layout/sidebar/shellProject", () => ({
  useShellLastPick: (select: (s: { set: (key: string) => void }) => unknown) => select({ set: state.setLastPick }),
  useShellSeveral: () => ({ mode: null, rows: [] }),
  sectionsAppOf: () => null,
  deployedAppOf: () => null,
}));
vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  useSearch: () => ({}),
  useNavigate: () => vi.fn(),
  useParams: () => ({ project: "shop" }),
}));

const NOW = Date.now();
const iso = (ago: number) => new Date(NOW - ago).toISOString();
const HOUR = 3_600_000;

vi.mock("@/hooks/apps-queries", () => ({
  useApps: () => ({
    apps: [
      {
        name: "shop",
        envs: [
          { id: "shop-staging", name: "staging", verdict: "converged", release: "v1.1.0", links: [] },
          { id: "shop-prod", name: "prod", verdict: "converged", release: "v1.2.0", deployedAt: iso(2 * HOUR), links: [], workloadCounts: { total: 4, converged: 4, static: 0 } },
        ],
      },
      { name: "blog", envs: [{ id: "blog-dev", name: "dev", verdict: "degraded", release: "v0.3.0", deployedAt: iso(30 * 60_000), links: [], workloadCounts: { total: 3, converged: 2, static: 0 } }] },
      { name: "site", envs: [{ id: "site-prod", name: "prod", verdict: "converged", release: "v9", deployedAt: iso(3 * 24 * HOUR), links: [{ host: "site.dev" }], workloadCounts: { total: 1, converged: 1, static: 1 } }] },
    ],
    loading: false,
  }),
}));

/** Each project's figures in the window: shop has every error, blog none, site no traffic at all. */
const FIGURES: Record<string, Record<string, number>> = {
  shop: { requests: 1000, errors: 40, p95: 5620, p50: 210 },
  blog: { requests: 500, errors: 0, p95: 300, p50: 40 },
  site: { requests: 0, errors: 0, p95: 0, p50: 0 },
};
const PRIOR: Record<string, number> = { shop: 10, blog: 0, site: 0 };
const series = (values: Record<string, number>) => ({ series: Object.entries(values).map(([label, value]) => ({ label, value, values: [] })) });

vi.mock("@/hooks/observability-queries", () => ({
  useObservabilityOrg: () => ({ orgId: "org-1" }),
  // The one read across the projects: its errors are the server's, deliberately not the rows' sum (40), so a sum in the browser would show.
  usePanelQuery: (scope: ObsScope | null) => {
    state.scopes.push(scope);
    return { data: scope ? series({ requests: 1500, errors: 41, p95: 4000 }) : undefined };
  },
  usePanelQueries: (reads: { scope: ObsScope | null; panel: { id: string; kind: string }; options?: { offsetKey?: string } }[]) =>
    reads.map(({ scope, panel, options }) => {
      const app = scope?.projectId ?? "";
      if (panel.kind === "line") return { data: { series: [{ label: "errors", values: [0, 1, 2], value: null }] } };
      if (options?.offsetKey === "prior") return { data: series({ errors: PRIOR[app] ?? 0 }) };
      return { data: series(FIGURES[app] ?? {}) };
    }),
  useIssues: () => ({ data: { pages: [{ issues: [] }] } }),
}));

vi.mock("@/hooks/organization-usage-queries", () => ({
  useProjectCosts: (_org: string, apps: (string | null)[]) =>
    apps.map((app) => ({ data: app === "shop" ? { monthToDate: { usdNanos: 40_000_000n } } : app === "blog" ? { monthToDate: { usdNanos: 10_000_000n } } : undefined })),
}));

const coverage = (lang: string, covered: number, statements: number) => ({ lang, granularity: "statement", combined: { covered, statements, percent: (covered / statements) * 100 }, projects: 1 });

vi.mock("@/hooks/test-queries", () => ({
  useTestPortfolio: (projects: unknown) => {
    state.portfolio.push(projects);
    const row = (project: string, passRate: number | null, runs: number, cov: ReturnType<typeof coverage>[]) => ({
      project, hasRuns: runs > 0, branch: "main", latest: null, coverage: cov, passRate, passRateRuns: runs, suspected: 0, flaky: 0, quarantined: 0, lastRun: null,
    });
    return {
      data: {
        projects: [
          row("shop", 48 / 52, 52, [coverage("go", 7_840, 10_000), coverage("ts", 1_000, 4_000)]),
          row("blog", null, 0, []),
          row("lib", 0.99, 100, [coverage("ts", 740, 1_000)]),
        ],
        totals: {
          projects: 5,
          projectsWithRuns: 2,
          projectsWithReport: 2,
          // The server's runs-weighted rate: (48 + 99) / 152 = 96.7%, never the 95.6% an average of the rows' rates says.
          passRate: 147 / 152,
          passRateRuns: 152,
          suspected: 0,
          flaky: 0,
          quarantined: 0,
          latestTotals: { passed: 0, failed: 0, skipped: 0, retryPassed: 0 },
          coverage: [coverage("go", 7_840, 10_000), coverage("ts", 1_740, 5_000)],
        },
        truncated: false,
      },
      capped: state.testsCapped,
    };
  },
}));

const counts = (critical: number, high: number, medium: number) => ({ critical, high, medium, low: 0, negligible: 0, unknown: 0 });
vi.mock("@/hooks/vulnerability-queries", () => ({
  useVulnerabilityPortfolio: () => ({
    data: {
      projects: [
        { project: "shop", hasData: true, counts: counts(0, 3, 5), inProdCounts: counts(0, 3, 5) },
        { project: "lib", hasData: true, counts: counts(0, 0, 1), inProdCounts: counts(0, 0, 0) },
      ],
      totals: { projects: 5, projectsWithData: 2, counts: counts(0, 3, 6), inProdCounts: counts(0, 3, 5) },
      truncated: false,
    },
    capped: false,
  }),
}));

vi.mock("@/hooks/release-queries", () => ({
  useReleasesAcross: () => ({
    data: { pages: [{ releases: [{ id: "r1", project: "lib", version: "v1.41.0", gitTag: "v1.41.0", createdAt: iso(24 * HOUR), subject: "feat: tokens", author: "jon", branch: "main" }] }] },
    tooMany: false,
  }),
}));

const { ProjectsOverviewPage } = await import("../ProjectsOverview");
const { wireScope } = await import("@/services/controlPlane/observability/api");

const APPS = [
  { key: "p1", name: "Shop", app: "shop", deployed: true },
  { key: "p2", name: "Blog", app: "blog", deployed: true },
  { key: "p3", name: "Site", app: "site", deployed: true },
  { key: "p4", name: "Lib", app: "lib", deployed: false },
  { key: "p5", name: "Docs", app: "docs", deployed: false },
  { key: "p6", name: "taskapp", app: "taskapp", deployed: false, path: "/home/alex/code/taskapp" },
  { key: "p7", name: "taskapp", app: "taskapp", deployed: false, path: "/home/alex/work/taskapp" },
];

const renderPage = (mode: "many" | "all" = "many") => render(<ProjectsOverviewPage page={{ kind: "overview" }} apps={APPS} mode={mode} />);

/** The read across projects: the scope no row makes (each row names one projectId). */
const totalsScope = () => state.scopes.find((scope) => scope && !scope.projectId);

/** The project rows in the order shown. */
const rowOrder = () => screen.getAllByTestId(/^projects-overview-row-/).map((row) => row.getAttribute("data-testid")!.replace("projects-overview-row-", ""));

beforeEach(() => {
  state.scopes.length = 0;
  state.portfolio.length = 0;
  state.testsCapped = false;
  state.navigateWithShellScope.mockClear();
  state.setLastPick.mockClear();
});
afterEach(cleanup);

describe("the read across several projects", () => {
  it("reads errors once, scoped by project_ids to the environments the rows read", () => {
    renderPage();
    // The deployed projects' apps, and the environment each row reads: prod, else the first.
    expect(totalsScope()).toEqual({ orgId: "org-1", projectIds: ["blog", "shop", "site"], envIds: ["blog-dev", "shop-prod", "site-prod"], filters: [] });
    expect(state.portfolio).toContainEqual(["shop", "blog", "site", "lib", "docs", "taskapp"]);
  });

  it("names no project for every project: the org, narrowed by the rows' environments", () => {
    renderPage("all");
    const scope = totalsScope();
    expect(scope).toEqual({ orgId: "org-1", envIds: ["blog-dev", "shop-prod", "site-prod"], filters: [] });
    expect(scope).not.toHaveProperty("projectIds");
  });
});

describe("the All projects row", () => {
  it("shows the backend's totals, and never combines p95 or averages a percentage", () => {
    renderPage();
    const total = screen.getByTestId("scorecard-total");
    expect(within(total).getByText("All projects")).toBeInTheDocument();
    expect(within(total).getByText("4 active · 3 idle")).toBeInTheDocument();
    // Health over the deployed projects.
    expect(within(total).getByText("2 of 3 healthy")).toBeInTheDocument();
    expect(within(total).getByText("1 degraded")).toBeInTheDocument();
    // Errors: the one read's 41, not the rows' 40 summed here.
    expect(within(total).getByText("41")).toBeInTheDocument();
    // A percentile is not added across projects.
    expect(within(total).getByText("not summed")).toBeInTheDocument();
    expect(within(total).queryByText("4s")).toBeNull();
    // Tests: the server's runs-weighted rate.
    expect(within(total).getByText("96.7%")).toBeInTheDocument();
    expect(within(total).getByText("152 runs")).toBeInTheDocument();
    // Coverage: (7,840 + 1,740) / (10,000 + 5,000) = 63.9%, weighted by statements across languages.
    expect(within(screen.getByTestId("scorecard-coverage-total")).getAllByText("63.9%")[0]).toBeInTheDocument();
    expect(within(total).getByText("15k stmts")).toBeInTheDocument();
    // Findings summed by the server.
    expect(within(total).getByText("3 high")).toBeInTheDocument();
    expect(within(total).getByText("6 moderate")).toBeInTheDocument();
    // The newest release live, and whose.
    expect(within(total).getByText("30m ago")).toBeInTheDocument();
    expect(within(total).getByText("Blog")).toBeInTheDocument();
    // Cost: each project's month to date, summed.
    expect(within(total).getByText("$0.05")).toBeInTheDocument();
  });

  it("says when one project has every error", () => {
    FIGURES.shop!.errors = 41;
    try {
      renderPage();
      expect(within(screen.getByTestId("scorecard-total")).getByText("all in Shop")).toBeInTheDocument();
    } finally {
      FIGURES.shop!.errors = 40;
    }
  });

  it("leaves out the tests totals when the portfolio read left projects out", () => {
    state.testsCapped = true;
    renderPage();
    const total = screen.getByTestId("scorecard-total");
    expect(within(total).queryByText("96.7%")).toBeNull();
    expect(within(total).queryByText("152 runs")).toBeNull();
  });
});

describe("a project's row", () => {
  it("shows its figures, with p50 under p95 and the change on the window before", () => {
    renderPage();
    const shop = screen.getByTestId("projects-overview-row-p1");
    expect(within(shop).getByText("4 workloads")).toBeInTheDocument();
    expect(within(shop).getByText("4/4 running")).toBeInTheDocument();
    expect(within(shop).getByText("40")).toBeInTheDocument();
    expect(within(shop).getByText("↑ 4.0×")).toBeInTheDocument();
    expect(within(shop).getByText("5.62s")).toBeInTheDocument();
    expect(within(shop).getByText("p50 210ms")).toBeInTheDocument();
    expect(within(shop).getByText("92.3%")).toBeInTheDocument();
    expect(within(shop).getByText("48/52 runs")).toBeInTheDocument();
    // One coverage figure for Go and TypeScript: 8,840 / 14,000.
    // (The first: the per-language breakdown in its tooltip repeats it.)
    expect(within(shop).getAllByText("63.1%")[0]).toBeInTheDocument();
    expect(within(shop).getByText("Go · TS")).toBeInTheDocument();
    expect(within(shop).getByText("v1.2.0")).toBeInTheDocument();
    expect(within(shop).getByText("$0.04")).toBeInTheDocument();
  });

  it("says no traffic, never 0µs, for a project nobody requested", () => {
    renderPage();
    const site = screen.getByTestId("projects-overview-row-p3");
    expect(within(site).getByText("static site")).toBeInTheDocument();
    expect(within(site).getByText("no traffic")).toBeInTheDocument();
    expect(within(site).getByText("no requests")).toBeInTheDocument();
    expect(site).not.toHaveTextContent(/0\s?[µμ]s/);
  });

  it("is active when tested or released though not deployed", () => {
    renderPage();
    const lib = screen.getByTestId("projects-overview-row-p4");
    expect(within(lib).getByText("Not deployed")).toBeInTheDocument();
    expect(within(lib).getByText("99.0%")).toBeInTheDocument();
  });

  it("is a link into that project alone", async () => {
    const user = userEvent.setup();
    renderPage();
    const shop = screen.getByTestId("projects-overview-row-p1");
    expect(shop).toHaveAttribute("href", "/forge/p/shop");
    await user.click(shop);
    expect(state.setLastPick).toHaveBeenCalledWith("p1");
    expect(state.navigateWithShellScope).toHaveBeenCalledWith(undefined, { to: "/forge/p/shop" });
  });
});

describe("the idle fold", () => {
  it("folds the projects with nothing deployed, tested or released into one row, telling twins apart by path", async () => {
    const user = userEvent.setup();
    renderPage();
    expect(screen.queryByTestId("projects-overview-row-p5")).toBeNull();
    const toggle = screen.getByTestId("scorecard-idle-toggle");
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    expect(toggle).toHaveTextContent("3 projects with nothing deployed or tested");
    expect(toggle).toHaveTextContent("Docs, taskapp (~/code/taskapp), taskapp (~/work/taskapp)");
    await user.click(toggle);
    expect(toggle).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByTestId("projects-overview-row-p5")).toHaveAttribute("href", "/forge/p/docs");
    expect(screen.getByTestId("projects-overview-row-p7")).toHaveTextContent("taskapp (~/work/taskapp)");
  });
});

describe("sorting", () => {
  it("opens most errors first, and sorts by any column, nulls last either way", async () => {
    const user = userEvent.setup();
    renderPage();
    // Errors, most first: shop 40, then blog and site at 0 (by name), then lib with none.
    expect(rowOrder()).toEqual(["p1", "p2", "p3", "p4"]);
    await user.click(screen.getByTestId("scorecard-sort-p95"));
    // p95, slowest first; site has no traffic and lib is not deployed: last.
    expect(rowOrder()).toEqual(["p1", "p2", "p4", "p3"]);
    expect(screen.getByTestId("scorecard-sort-p95").closest("[role=columnheader]")).toHaveAttribute("aria-sort", "descending");
    await user.click(screen.getByTestId("scorecard-sort-p95"));
    expect(rowOrder().slice(0, 2)).toEqual(["p2", "p1"]);
    await user.click(screen.getByTestId("scorecard-sort-project"));
    expect(rowOrder()).toEqual(["p2", "p4", "p1", "p3"]);
  });
});

describe("QueryScope on the wire", () => {
  const WINDOW = { startMs: 0, endMs: 1 };

  it("carries project_ids for several projects", () => {
    const wire = wireScope({ orgId: "org-1", projectIds: ["blog", "shop"], envIds: ["shop-prod"], filters: [] }, WINDOW);
    expect(wire).toMatchObject({ orgId: "org-1", projectIds: ["blog", "shop"], envIds: ["shop-prod"] });
    expect(wire.projectId).toBeUndefined();
  });

  it("never sends project_ids beside a project_id (the server refuses both), nor an empty list", () => {
    expect(wireScope({ orgId: "o", projectId: "shop", projectIds: ["blog"], envIds: [], filters: [] }, WINDOW)).not.toHaveProperty("projectIds");
    expect(wireScope({ orgId: "o", projectIds: [], envIds: [], filters: [] }, WINDOW)).not.toHaveProperty("projectIds");
  });
});
