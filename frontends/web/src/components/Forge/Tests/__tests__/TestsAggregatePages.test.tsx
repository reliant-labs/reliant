// Copyright (c) 2026 Reliant Labs

/**
 * The aggregate Tests › Overview and Tests › Coverage (TestsAggregatePages):
 * one GetTestPortfolio read for the projects in scope, the server's totals
 * as they are, a row per project (coverage ranked lowest first), the
 * drill-down hint, and the states: no data, no access, an older server.
 */

import { cleanup, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Code, ConnectError } from "@connectrpc/connect";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { afterEach, describe, expect, it, vi } from "vitest";

vi.mock("@/hooks/apps-queries", () => ({ useApps: () => ({ apps: [], loading: false }) }));
vi.mock("@/hooks/organization-usage-queries", () => ({ useProjectCost: () => ({}) }));
vi.mock("@/hooks/observability-queries", () => ({
  useObservabilityOrg: () => ({ orgId: "org" }),
  usePanelQuery: () => ({}),
}));
vi.mock("../../../Layout/shellScopeNav", () => ({ navigateWithShellScope: vi.fn() }));
vi.mock("../../../Layout/sidebar/shellProject", () => ({
  useShellLastPick: (select: (state: { set: (key: string) => void }) => unknown) => select({ set: vi.fn() }),
  useShellSeveral: () => ({ mode: null, rows: [] }),
  sectionsAppOf: () => null,
  deployedAppOf: () => null,
}));

import { useTestPortfolio } from "@/hooks/test-queries";
import type { GetTestPortfolioRequest } from "@/gen/controlplane/services/tests/v1/tests_pb";
import { WireIngestState, WireRunOutcome, WireRunSource, type WirePortfolioProject, type WireRunSummary } from "@/services/controlPlane/tests/wire";

import { ProjectsOverviewPage } from "../../Console/ProjectsOverview";
import { fixtureTests, type FixtureTests } from "../fixtures";
import { portfolioWire } from "../portfolioFixtures";
import { CoverageAggregatePage, TestsAggregatePage } from "../TestsAggregatePages";
import { renderWithTests } from "./testsTestUtils";

const APPS = [
  { key: "p1", name: "Shop", app: "shop", deployed: true },
  { key: "p2", name: "Blog", app: "blog", deployed: true },
  { key: "p3", name: "Docs", app: "docs", deployed: false },
];

const NOW = Date.UTC(2026, 10, 18, 15, 30);

function run(project: string, outcome: number): WireRunSummary {
  return {
    runId: `run-${project}`,
    project,
    gitCommit: "9f3c2a1d00",
    treeHash: "t",
    dirty: false,
    branch: "main",
    baseSha: "",
    lane: "unit",
    source: WireRunSource.CI,
    environmentId: "",
    startedAt: timestampFromMs(NOW - 3 * 3_600_000),
    finishedAt: timestampFromMs(NOW - 2 * 3_600_000),
    exitCode: 0,
    outcome,
    ingestState: WireIngestState.INGESTED,
    ingestError: "",
    totals: { passed: 10n, failed: outcome === WireRunOutcome.FAILED ? 2n : 0n, skipped: 0n, retryPassed: 0n },
    forgeVersion: "v1.12.0",
    uploadedBy: "ci",
  };
}

function row(project: string, go: [covered: bigint, statements: bigint] | null, failed: bigint, passRate: number, passRateRuns: number): WirePortfolioProject {
  return {
    project,
    hasRuns: true,
    branch: "main",
    latest: {
      gitCommit: `${project}c0ffee99`,
      treeHash: "t",
      lanes: ["unit"],
      runCount: 1,
      totals: { passed: 40n, failed, skipped: 0n, retryPassed: 0n },
      reportDigest: "",
      updatedAt: timestampFromMs(NOW - 3_600_000),
    },
    coverage: go ? [{ lang: "go", granularity: "statement", combined: { covered: go[0], statements: go[1], percent: (Number(go[0]) / Number(go[1])) * 100 }, projects: 1 }] : [],
    passRate,
    passRateRuns,
    suspectedCount: 1,
    flakyCount: 2,
    quarantinedCount: 0,
    lastRun: run(project, failed > 0n ? WireRunOutcome.FAILED : WireRunOutcome.PASSED),
  };
}

const NO_RUNS = (project: string): WirePortfolioProject => ({
  project,
  hasRuns: false,
  branch: "",
  coverage: [],
  passRate: 0,
  passRateRuns: 0,
  suspectedCount: 0,
  flakyCount: 0,
  quarantinedCount: 0,
});

/** shop covers 900 of 1,000 Go statements, blog 10 of 100: weighted 910 / 1,100 = 82.7%, where an average of percents would say 50%. */
const PORTFOLIO = portfolioWire([row("shop", [900n, 1000n], 0n, 1, 20), row("blog", [10n, 100n], 3n, 0.5, 4), NO_RUNS("docs")]);

type PortfolioHandler = (req: GetTestPortfolioRequest) => ReturnType<typeof portfolioWire>;

function portfolioFixture(getTestPortfolio: PortfolioHandler): FixtureTests {
  const fixture = fixtureTests();
  fixture.handlers.getTestPortfolio = getTestPortfolio;
  return fixture;
}

const answering = () => vi.fn<PortfolioHandler>(() => PORTFOLIO);

afterEach(cleanup);

for (const mode of ["many", "all"] as const) {
  const apps = Array.from({ length: 51 }, (_, i) => ({ key: `k${i}`, name: `App ${i}`, app: `app-${String(i).padStart(2, "0")}` }));
  const read = () => vi.fn<PortfolioHandler>(() => ({
    ...portfolioWire(apps.slice(0, 50).map((app, i) => i === 0 ? NO_RUNS(app.app) : row(app.app, [1n, 2n], 0n, 1, 1))),
    truncated: mode === "all",
  }));

  for (const kind of ["tests", "tests-coverage"] as const) {
    it(`distinguishes omitted projects from no runs in ${kind} when ${mode === "many" ? "capped" : "truncated"}`, async () => {
      const Page = kind === "tests" ? TestsAggregatePage : CoverageAggregatePage;
      renderWithTests(portfolioFixture(read()), <Page page={{ kind }} apps={apps} mode={mode} />);
      await screen.findByTestId(mode === "many" ? "portfolio-capped" : "portfolio-truncated");
      const prefix = kind === "tests" ? "tests" : "coverage";
      // One the read left out stays a row, said so; one with no runs folds into the one disclosure row.
      const omitted = screen.getByTestId(`${prefix}-aggregate-row-k50`);
      expect(within(omitted).getByText("Not included in this read")).toBeInTheDocument();
      expect(within(omitted).queryByText("No data yet")).toBeNull();
      expect(screen.queryByTestId(`${prefix}-aggregate-row-k0`)).toBeNull();
      await userEvent.click(screen.getByTestId("aggregate-idle-toggle"));
      expect(within(screen.getByTestId(`${prefix}-aggregate-row-k0`)).getByText("No data yet")).toBeInTheDocument();
    });
  }

  it(`omits partial Overview test figures when ${mode === "many" ? "capped" : "truncated"}`, async () => {
    function Answered() {
      const portfolio = useTestPortfolio(mode === "all" ? "all" : apps.map((app) => app.app));
      return portfolio.data ? <span data-testid="overview-portfolio-answered" /> : null;
    }
    renderWithTests(portfolioFixture(read()), <><ProjectsOverviewPage page={{ kind: "overview" }} apps={apps} mode={mode} /><Answered /></>);
    await screen.findByTestId("overview-portfolio-answered");
    expect(screen.queryByText("Test pass rate")).toBeNull();
    expect(screen.queryByText(/^Coverage ·/)).toBeNull();
    expect(screen.queryByTestId("aggregate-totals")).toBeNull();
  });
}

describe("the aggregate Tests › Overview", () => {
  it("reads one portfolio for the projects' apps and shows the server's totals", async () => {
    const read = answering();
    renderWithTests(portfolioFixture(read), <TestsAggregatePage page={{ kind: "tests" }} apps={APPS} mode="many" />);
    const total = await screen.findByTestId("aggregate-total");
    expect(read).toHaveBeenCalledTimes(1);
    expect(read.mock.calls[0]![0].projects).toEqual(["blog", "docs", "shop"]);
    // (20 × 1 + 4 × 0.5) / 24, weighted by runs: never the average of 100% and 50%.
    expect(within(total).getByTestId("tests-aggregate-total-pass-rate")).toHaveTextContent("91.6%");
    expect(within(total).getByTestId("tests-aggregate-total-pass-rate")).toHaveTextContent("24 runs");
    expect(within(total).getByText("3 failing")).toBeInTheDocument();
    expect(within(total).getByText("2 of 3 projects with test runs")).toBeInTheDocument();
    expect(screen.queryByRole("note")).toBeNull();
    expect(screen.getByTestId("aggregate-more")).toHaveTextContent("One project's page picks a branch and shows its coverage trend over recent commits.");
  });

  it("shows each project's row, and a project with no runs as no data", async () => {
    renderWithTests(portfolioFixture(answering()), <TestsAggregatePage page={{ kind: "tests" }} apps={APPS} mode="many" />);
    const shop = await screen.findByTestId("tests-aggregate-row-p1");
    expect(shop).toHaveAttribute("href", "/forge/p/shop/tests");
    expect(within(shop).getByText("main")).toBeInTheDocument();
    expect(within(shop).getByText("100%")).toBeInTheDocument();
    expect(within(shop).getByText("Passing")).toBeInTheDocument();
    expect(within(shop).getByText("90.0%")).toBeInTheDocument();
    const blog = screen.getByTestId("tests-aggregate-row-p2");
    expect(within(blog).getByText("3 failing")).toBeInTheDocument();
    // Docs has no runs: folded, then a row saying so.
    expect(screen.getByTestId("aggregate-idle-toggle")).toHaveTextContent("1 project with no test runs");
    await userEvent.click(screen.getByTestId("aggregate-idle-toggle"));
    const docs = screen.getByTestId("tests-aggregate-row-p3");
    expect(within(docs).getByText("No data yet")).toBeInTheDocument();
  });

  it("asks for every project with runs when more are in scope than one read names, and says when the server truncated", async () => {
    const read = vi.fn<PortfolioHandler>(() => ({ ...PORTFOLIO, truncated: true }));
    const many = Array.from({ length: 51 }, (_, i) => ({ key: `k${i}`, name: `App ${i}`, app: `app-${i}` }));
    renderWithTests(portfolioFixture(read), <TestsAggregatePage page={{ kind: "tests" }} apps={many} mode="all" />);
    expect(await screen.findByTestId("portfolio-truncated")).toHaveTextContent("Only the 50 projects with the most recent test runs are counted; other projects are not included in this read.");
    expect(read.mock.calls[0]![0].projects).toEqual([]);
  });

  it("says the reader's access is limited when the server refuses a caller bound to some environments", async () => {
    const denied = vi.fn<PortfolioHandler>(() => {
      throw new ConnectError("bound to an environment", Code.PermissionDenied);
    });
    renderWithTests(portfolioFixture(denied), <TestsAggregatePage page={{ kind: "tests" }} apps={APPS} mode="many" />);
    expect(await screen.findByTestId("portfolio-denied")).toHaveTextContent("Your access is limited to some environments");
    expect(denied).toHaveBeenCalledTimes(1);
    expect(denied.mock.calls[0]![0].projects).toEqual(["blog", "docs", "shop"]);
    expect(screen.queryByText("No data yet")).toBeNull();
    expect(screen.queryByTestId("aggregate-total")).toBeNull();
    expect(screen.queryByTestId("project-breakdown")).toBeNull();
    // The way out: one project's own page, named in the subtitle.
    expect(screen.getByTestId("aggregate-more")).toBeInTheDocument();
  });

  it("reads an older control plane's Unimplemented as not available, never as no runs", async () => {
    renderWithTests(
      portfolioFixture(() => {
        throw new ConnectError("unknown method", Code.Unimplemented);
      }),
      <TestsAggregatePage page={{ kind: "tests" }} apps={APPS} mode="many" />
    );
    expect(await screen.findByTestId("portfolio-unavailable")).toHaveTextContent("Test figures across projects aren't available here yet");
    expect(screen.queryByText("No data yet")).toBeNull();
  });
});

describe("the aggregate Tests › Coverage", () => {
  it("shows coverage per language as the server summed it, and ranks projects lowest first", async () => {
    renderWithTests(portfolioFixture(answering()), <CoverageAggregatePage page={{ kind: "tests-coverage" }} apps={APPS} mode="many" />);
    const total = await screen.findByTestId("aggregate-total");
    // The server's sum, in the Go column: covered over counted, 910 / 1,100.
    expect(screen.getByRole("columnheader", { name: "Go · statements" })).toBeInTheDocument();
    expect(within(total).getByTestId("coverage-total-go-statement")).toHaveTextContent("82.7%");
    expect(within(total).getByTestId("coverage-total-go-statement")).toHaveTextContent("910 / 1,100");
    expect(within(total).getByText("2 of 3 projects with a report")).toBeInTheDocument();
    const rows = within(screen.getByTestId("project-breakdown")).getAllByTestId(/^coverage-aggregate-row-/);
    expect(rows.map((r) => r.getAttribute("data-testid"))).toEqual(["coverage-aggregate-row-p2", "coverage-aggregate-row-p1"]);
    expect(within(rows[0]!).getByText("10.0%")).toBeInTheDocument();
    expect(within(rows[0]!).getByText("10 / 100")).toBeInTheDocument();
    expect(rows[0]).toHaveAttribute("href", "/forge/p/blog/tests/coverage");
    expect(screen.getByTestId("aggregate-idle-toggle")).toHaveTextContent("1 project with no test runs");
    expect(screen.getByTestId("aggregate-more")).toHaveTextContent("One project's page browses its package and file tree.");
  });

  it("says the reader's access is limited on PermissionDenied", async () => {
    const denied = vi.fn<PortfolioHandler>(() => {
      throw new ConnectError("denied", Code.PermissionDenied);
    });
    renderWithTests(portfolioFixture(denied), <CoverageAggregatePage page={{ kind: "tests-coverage" }} apps={APPS} mode="all" />);
    expect(await screen.findByTestId("portfolio-denied")).toBeInTheDocument();
    expect(denied).toHaveBeenCalledTimes(1);
    expect(denied.mock.calls[0]![0].projects).toEqual(["blog", "docs", "shop"]);
    expect(screen.queryByTestId("aggregate-total")).toBeNull();
    expect(screen.queryByTestId("project-breakdown")).toBeNull();
    expect(screen.queryByText("No data yet")).toBeNull();
  });
});
