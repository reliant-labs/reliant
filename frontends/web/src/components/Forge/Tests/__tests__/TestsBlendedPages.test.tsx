// Copyright (c) 2026 Reliant Labs

/**
 * The Tests pages across several apps, blended (blend/TestsBlendedPages.tsx):
 * every app in scope in one page, each item tagged with its app, the app
 * filter (`?only=`) narrowing every read, an app with no runs one muted line,
 * and the honest states (no access, an older control plane, a read that
 * leaves apps out). Never "select one project".
 */

import type { ReactNode } from "react";
import { cleanup, screen, waitFor, within } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { afterEach, describe, expect, it, vi } from "vitest";

const { SUMMARIES } = vi.hoisted(() => {
  const env = (name: string) => ({ id: `env-${name}`, name, preview: false, verdict: "converged", release: "v1", links: [], loading: false, unread: false });
  return {
    SUMMARIES: [
      { name: "shop", envs: [env("prod")], previews: 0 },
      { name: "blog", envs: [env("prod")], previews: 0 },
      { name: "wiki", envs: [env("prod")], previews: 0 },
    ],
  };
});

vi.mock("@/hooks/apps-queries", () => ({ useApps: () => ({ apps: SUMMARIES, loading: false }) }));
vi.mock("@/fixtures/scope", () => ({ AppScopeProvider: ({ children }: { children: ReactNode }) => <>{children}</> }));
vi.mock("@/hooks/project-queries", async (importOriginal) => ({ ...(await importOriginal<typeof import("@/hooks/project-queries")>()), useProject: () => undefined }));
vi.mock("../../Observability/AskReliant/AskReliant", () => ({
  useAskReliant: () => ({ ask: vi.fn(), busy: false, starting: null, dialog: null, mode: "chat" }),
}));
vi.mock("../../Observability/charts/UPlotChart", () => ({ UPlotChart: ({ label }: { label: string }) => <figure data-testid="chart">{label}</figure> }));
vi.mock("@/components/forge-ui/link", () => ({
  default: ({ href, children, ...rest }: { href: string; children: ReactNode }) => (
    <a href={href} {...rest}>
      {children}
    </a>
  ),
  LinkDropsSearch: ({ children }: { children: ReactNode }) => <>{children}</>,
}));
vi.mock("../../../Layout/shellScopeNav", () => ({ navigateWithShellScope: vi.fn() }));
vi.mock("../../../Layout/sidebar/shellProject", () => ({
  useShellLastPick: (select: (state: { set: (key: string) => void }) => unknown) => select({ set: vi.fn() }),
  useShellSeveral: () => ({ mode: null, rows: [] }),
  sectionsAppOf: () => null,
  deployedAppOf: () => null,
}));

import type { GetCoverageRequest, GetTestPortfolioRequest, ListFlakyTestsRequest, ListTestRunsRequest } from "@/gen/controlplane/services/tests/v1/tests_pb";
import {
  WireFlakeState,
  WireIngestState,
  WireNodeKind,
  WireRunOutcome,
  WireRunSource,
  type WireCoverageResponse,
  type WireFlake,
  type WireListFlakyResponse,
  type WireListRunsResponse,
  type WirePortfolioProject,
  type WireRunSummary,
} from "@/services/controlPlane/tests/wire";

import type { ConsolePage } from "../../Console/paths";
import { TestsBlendedCoveragePage, TestsBlendedFlakyPage, TestsBlendedOverviewPage, TestsBlendedRunsPage } from "../blend/TestsBlendedPages";
import { fixtureTests, type FixtureTests } from "../fixtures";
import { portfolioWire } from "../portfolioFixtures";
import { renderRoutedPage } from "./testsTestUtils";

/** shop and blog have runs; wiki and docs have none, and docs is not deployed: tests do not depend on a deploy, so it is on every Tests page. */
const APPS = [
  { key: "p1", name: "Shop", app: "shop", deployed: true },
  { key: "p2", name: "Blog", app: "blog", deployed: true },
  { key: "p3", name: "Wiki", app: "wiki", deployed: true },
  { key: "p4", name: "Docs", app: "docs", deployed: false },
];

const NOW = Date.now();
const HOUR = 3_600_000;

function run(project: string, runId: string, agoHours: number, outcome: number = WireRunOutcome.PASSED): WireRunSummary {
  return {
    runId,
    project,
    gitCommit: `${project}9f3c2a1d00`,
    treeHash: "t",
    dirty: false,
    branch: "main",
    baseSha: "",
    lane: "unit",
    source: WireRunSource.CI,
    environmentId: "",
    startedAt: timestampFromMs(NOW - agoHours * HOUR - 60_000),
    finishedAt: timestampFromMs(NOW - agoHours * HOUR),
    exitCode: outcome === WireRunOutcome.FAILED ? 1 : 0,
    outcome,
    ingestState: WireIngestState.INGESTED,
    ingestError: "",
    totals: { passed: 10n, failed: outcome === WireRunOutcome.FAILED ? 2n : 0n, skipped: 0n, retryPassed: 0n },
    forgeVersion: "v1.12.0",
    uploadedBy: "ci",
  };
}

function row(project: string, go: [covered: bigint, statements: bigint], passRate: number, passRateRuns: number, agoHours: number): WirePortfolioProject {
  return {
    project,
    hasRuns: true,
    branch: "main",
    latest: {
      gitCommit: `${project}c0ffee99`,
      treeHash: "t",
      lanes: ["unit"],
      runCount: 1,
      totals: { passed: 40n, failed: 0n, skipped: 0n, retryPassed: 0n },
      reportDigest: "",
      updatedAt: timestampFromMs(NOW - HOUR),
    },
    coverage: [{ lang: "go", granularity: "statement", combined: { covered: go[0], statements: go[1], percent: (Number(go[0]) / Number(go[1])) * 100 }, projects: 1 }],
    passRate,
    passRateRuns,
    suspectedCount: 1,
    flakyCount: 2,
    quarantinedCount: 0,
    lastRun: run(project, `last-${project}`, agoHours),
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

/** shop covers 900 of 1,000 Go statements, blog 10 of 100: 910 / 1,100 = 82.7% as the server sums it. Pass rate (20 × 1 + 4 × 0.5) / 24. */
const ROWS: Record<string, WirePortfolioProject> = { shop: row("shop", [900n, 1000n], 1, 20, 5), blog: row("blog", [10n, 100n], 0.5, 4, 2), wiki: NO_RUNS("wiki"), docs: NO_RUNS("docs") };
const portfolioOf = (req: GetTestPortfolioRequest) => portfolioWire(req.projects.flatMap((project) => (ROWS[project] ? [ROWS[project]!] : [])));

/** The server's merged runs: newest first across the apps named. */
const RUNS = [run("blog", "r-blog-1", 1, WireRunOutcome.FAILED), run("shop", "r-shop-1", 3), run("blog", "r-blog-2", 6), run("shop", "r-shop-2", 9)];
const runsOf = (req: ListTestRunsRequest): WireListRunsResponse => {
  const rows = RUNS.filter((r) => req.projects.includes(r.project) && (!req.branch || r.branch === req.branch));
  return { runs: rows, nextPageToken: "", totalCount: BigInt(rows.length) };
};

function flake(project: string, name: string, score: number, state: number = WireFlakeState.FLAKY): WireFlake {
  return {
    test: { id: `go:${project}/internal:${name}`, lang: "go", package: `github.com/acme/${project}/internal`, name, file: "", line: 0 },
    state,
    score,
    scoreRuns: 40n,
    confirmedEvents30d: 2,
    signals: [],
    lastEventAt: timestampFromMs(NOW - 2 * HOUR),
    issueUrl: "",
    project,
  };
}

/** By flake rate across the apps, as the server orders them. */
const FLAKES = [flake("shop", "TestCheckout", 0.4), flake("blog", "TestPublish", 0.3, WireFlakeState.QUARANTINED), flake("shop", "TestCart", 0.1, WireFlakeState.SUSPECTED)];
const flakesOf = (req: ListFlakyTestsRequest): WireListFlakyResponse => ({
  tests: FLAKES.filter((f) => req.projects.includes(f.project!) && (req.state === undefined || f.state === req.state)),
  nextPageToken: "",
});

function node(path: string, kind: number, covered: bigint, statements: bigint) {
  return { path, kind, lang: "go", combined: { covered, statements, percent: (Number(covered) / Number(statements)) * 100 }, lanes: {}, changed: false };
}

const TREES: Record<string, WireCoverageResponse["children"]> = {
  shop: [node("internal/cart", WireNodeKind.PACKAGE, 450n, 500n), node("internal/pay", WireNodeKind.PACKAGE, 150n, 500n)],
  blog: [node("internal/feed", WireNodeKind.PACKAGE, 10n, 100n)],
};
const coverageOf = (req: GetCoverageRequest): WireCoverageResponse => ({ gitCommit: `${req.project}c0ffee99`, treeHash: "t", lanes: ["unit"], path: "", children: TREES[req.project] ?? [] });

type Handlers = Partial<Record<"getTestPortfolio" | "listTestRuns" | "listFlakyTests" | "getCoverage", (req: never) => unknown>>;

function blendFixture(overrides: Handlers = {}) {
  const fixture = fixtureTests();
  const portfolio = vi.fn(portfolioOf);
  const runs = vi.fn(runsOf);
  const flakes = vi.fn(flakesOf);
  const coverage = vi.fn(coverageOf);
  Object.assign(fixture.handlers, { getTestPortfolio: portfolio, listTestRuns: runs, listFlakyTests: flakes, getCoverage: coverage }, overrides);
  return { fixture, portfolio, runs, flakes, coverage };
}

const PATHS: Record<string, string> = { tests: "tests", "tests-coverage": "tests/coverage", "tests-runs": "tests/runs", "tests-flaky": "tests/flaky" };

function renderBlended(fixture: FixtureTests, Page: typeof TestsBlendedOverviewPage, page: ConsolePage, query = "") {
  const sub = PATHS[page.kind]!;
  return renderRoutedPage(fixture, {
    path: `/forge/p/$project/${sub}`,
    url: `/forge/p/shop/${sub}${query}`,
    validateSearch: (search) => search,
    component: () => <Page page={page} apps={APPS} mode="many" />,
  });
}

const denied = () => {
  throw new ConnectError("bound to an environment", Code.PermissionDenied);
};
const unimplemented = () => {
  throw new ConnectError("unknown method", Code.Unimplemented);
};

function expectNoSelectOne() {
  expect(document.body.textContent).not.toMatch(/select one/i);
}

afterEach(cleanup);

describe("Tests › Overview across apps", () => {
  it("shows the group's headline from one portfolio read, a tagged card per app with runs, and one line naming the app without", async () => {
    const { fixture, portfolio } = blendFixture();
    renderBlended(fixture, TestsBlendedOverviewPage, { kind: "tests" });
    const headline = await screen.findByTestId("tests-blended-headline");
    expect(portfolio).toHaveBeenCalledTimes(1);
    // Every app in scope, the undeployed docs too.
    expect(portfolio.mock.calls[0]![0].projects).toEqual(["blog", "docs", "shop", "wiki"]);
    // The server's runs-weighted rate, with its n: never the average of 100% and 50%.
    expect(within(screen.getByTestId("tests-blended-headline-pass-rate")).getByText("91.6%")).toBeInTheDocument();
    expect(within(headline).getByText("over the last 24 runs across the apps")).toBeInTheDocument();
    expect(within(screen.getByTestId("tests-blended-headline-coverage")).getByText("82.7%")).toBeInTheDocument();
    expect(within(headline).getByText(/Go · statements · 910 \/ 1,100/)).toBeInTheDocument();
    // The newest run of any app, tagged with it.
    expect(within(screen.getByTestId("tests-blended-headline-last-run")).getByTestId("app-tag-blog")).toBeInTheDocument();

    const cards = screen.getByTestId("tests-blended-cards");
    expect(within(screen.getByTestId("tests-blended-card-shop")).getByTestId("app-tag-shop")).toBeInTheDocument();
    expect(within(screen.getByTestId("tests-blended-card-blog")).getByTestId("app-tag-blog")).toBeInTheDocument();
    expect(within(cards).queryByTestId("tests-blended-card-wiki")).toBeNull();
    expect(screen.getByTestId("tests-blended-no-runs")).toHaveTextContent("No test runs yet: Wiki, Docs — run reliant forge test run && reliant forge test report --upload in each.");
    expect(screen.queryByTestId("tests-no-runs")).toBeNull();
    expect(screen.queryByTestId("blend-notes")).toBeNull();
    expectNoSelectOne();
  });

  it("merges the latest runs and the flaky tests across the apps, one read each, every item tagged", async () => {
    const { fixture, runs, flakes } = blendFixture();
    renderBlended(fixture, TestsBlendedOverviewPage, { kind: "tests" });
    const latest = await screen.findByTestId("tests-blended-latest-runs");
    await waitFor(() => expect(within(latest).getAllByTestId(/^tests-run-row-/)).toHaveLength(4));
    expect(runs).toHaveBeenCalledTimes(1);
    expect(runs.mock.calls[0]![0].projects).toEqual(["blog", "docs", "shop", "wiki"]);
    const order = within(latest)
      .getAllByTestId(/^tests-run-row-/)
      .map((r) => [r.getAttribute("data-testid"), r.getAttribute("data-project")]);
    expect(order).toEqual([
      ["tests-run-row-r-blog-1", "blog"],
      ["tests-run-row-r-shop-1", "shop"],
      ["tests-run-row-r-blog-2", "blog"],
      ["tests-run-row-r-shop-2", "shop"],
    ]);
    expect(within(screen.getByTestId("tests-run-row-r-blog-1")).getByTestId("app-tag-blog")).toBeInTheDocument();
    expect(within(screen.getByTestId("tests-run-row-r-shop-1")).getByTestId("app-tag-shop")).toBeInTheDocument();

    const flaky = await screen.findByTestId("tests-blended-flaky-list");
    expect(flakes.mock.calls[0]![0].projects).toEqual(["blog", "docs", "shop", "wiki"]);
    expect(within(within(flaky).getByTestId("tests-flake-row-TestCheckout")).getByTestId("app-tag-shop")).toBeInTheDocument();
    expect(within(within(flaky).getByTestId("tests-flake-row-TestPublish")).getByTestId("app-tag-blog")).toBeInTheDocument();
  });

  it("narrows every read to the app the filter keeps", async () => {
    const { fixture, portfolio, runs } = blendFixture();
    renderBlended(fixture, TestsBlendedOverviewPage, { kind: "tests" }, "?only=blog");
    await screen.findByTestId("tests-blended-headline");
    expect(portfolio.mock.calls.every(([req]) => req.projects.join() === "blog")).toBe(true);
    await waitFor(() => expect(runs).toHaveBeenCalled());
    expect(runs.mock.calls.every(([req]) => req.projects.join() === "blog")).toBe(true);
    // One app: the headline is its figures, so no card per app and no app tags repeat it.
    expect(screen.queryByTestId("tests-blended-cards")).toBeNull();
    expect(screen.queryByTestId(/^app-tag-/)).toBeNull();
    expect(screen.queryByTestId("tests-blended-no-runs")).toBeNull();
  });

  it("says the reader's access is limited when the server refuses a caller bound to some environments", async () => {
    const { fixture } = blendFixture({ getTestPortfolio: denied });
    renderBlended(fixture, TestsBlendedOverviewPage, { kind: "tests" });
    const state = await screen.findByTestId("portfolio-denied");
    expect(state).toHaveTextContent("Your access is limited to some environments");
    // The way out: each app's own page.
    expect(within(state).getByTestId("app-tag-shop")).toHaveAttribute("href", "/forge/p/shop/tests");
    expect(screen.queryByTestId("tests-blended-headline")).toBeNull();
    expect(screen.queryByTestId("tests-blended-no-runs")).toBeNull();
    expectNoSelectOne();
  });

  it("reads an older control plane's Unimplemented as not available, never as no runs", async () => {
    const { fixture } = blendFixture({ getTestPortfolio: unimplemented });
    renderBlended(fixture, TestsBlendedOverviewPage, { kind: "tests" });
    expect(await screen.findByTestId("portfolio-unavailable")).toHaveTextContent("Test figures across apps aren't available here yet");
    expect(screen.queryByTestId("tests-blended-no-runs")).toBeNull();
    expectNoSelectOne();
  });
});

describe("Tests › Coverage across apps", () => {
  it("shows coverage per language as the server summed it, then the lowest-covered packages across the apps", async () => {
    const { fixture, coverage } = blendFixture();
    renderBlended(fixture, TestsBlendedCoveragePage, { kind: "tests-coverage" });
    const total = await screen.findByTestId("tests-coverage-blended-totals-go-statement");
    expect(total).toHaveTextContent("Go · statements");
    expect(total).toHaveTextContent("82.7%");
    expect(total).toHaveTextContent("910 / 1,100 covered");
    expect(screen.getByTestId("tests-blended-no-runs")).toHaveTextContent("No coverage report yet: Wiki, Docs");
    await waitFor(() => expect(screen.getAllByTestId("tests-coverage-blended-row")).toHaveLength(3));
    // Each app's root listing at its newest report: no read takes several.
    expect(coverage.mock.calls.map(([req]) => [req.project, req.target.value]).sort()).toEqual([
      ["blog", "blogc0ffee99"],
      ["shop", "shopc0ffee99"],
    ]);
    const rows = screen.getAllByTestId("tests-coverage-blended-row");
    expect(rows.map((r) => `${r.getAttribute("data-project")}:${r.getAttribute("data-path")}`)).toEqual(["blog:internal/feed", "shop:internal/pay", "shop:internal/cart"]);
    expect(within(rows[0]!).getByTestId("app-tag-blog")).toBeInTheDocument();
    expect(within(rows[1]!).getByTestId("app-tag-shop")).toBeInTheDocument();
    expect(rows[0]!.closest("a") ?? rows[0]!.querySelector("a")).toHaveAttribute("href", expect.stringContaining("/forge/p/blog/tests/coverage"));
    expectNoSelectOne();
  });

  it("narrows to the app the filter keeps", async () => {
    const { fixture, coverage } = blendFixture();
    renderBlended(fixture, TestsBlendedCoveragePage, { kind: "tests-coverage" }, "?only=shop");
    await waitFor(() => expect(screen.getAllByTestId("tests-coverage-blended-row")).toHaveLength(2));
    expect(coverage.mock.calls.every(([req]) => req.project === "shop")).toBe(true);
    expect(screen.queryByTestId("app-tag-blog")).toBeNull();
  });
});

describe("Tests › Runs across apps", () => {
  it("lists every app's runs in one list, newest first, each tagged, from one read", async () => {
    const { fixture, runs } = blendFixture();
    renderBlended(fixture, TestsBlendedRunsPage, { kind: "tests-runs" });
    await waitFor(() => expect(screen.getAllByTestId(/^tests-run-row-/)).toHaveLength(4));
    expect(runs).toHaveBeenCalledTimes(1);
    expect(runs.mock.calls[0]![0].projects).toEqual(["blog", "docs", "shop", "wiki"]);
    expect(runs.mock.calls[0]![0].project).toBe("");
    expect(screen.getAllByTestId(/^tests-run-row-/).map((r) => r.getAttribute("data-project"))).toEqual(["blog", "shop", "blog", "shop"]);
    expect(within(screen.getByTestId("tests-run-row-r-shop-2")).getByTestId("app-tag-shop")).toBeInTheDocument();
    expect(screen.getByTestId("tests-runs-blended-count")).toHaveTextContent("4 runs, newest first");
    // The filters a list across apps takes: no release, no environment (each one app's).
    expect(screen.getByTestId("tests-runs-filter-branch")).toBeInTheDocument();
    expect(screen.queryByTestId("tests-runs-filter-release")).toBeNull();
    expect(screen.queryByTestId("tests-runs-filter-env")).toBeNull();
    expectNoSelectOne();
  });

  it("sends the filters ListTestRuns takes with projects, and narrows to the filtered app", async () => {
    const { fixture, runs } = blendFixture();
    renderBlended(fixture, TestsBlendedRunsPage, { kind: "tests-runs" }, "?only=shop&branch=main&release=v1.2.0");
    await waitFor(() => expect(screen.getAllByTestId(/^tests-run-row-/)).toHaveLength(2));
    const req = runs.mock.calls.at(-1)![0];
    expect(req.projects).toEqual(["shop"]);
    expect(req.branch).toBe("main");
    expect(req.releaseVersion).toBeUndefined();
    expect(screen.queryByTestId("app-tag-blog")).toBeNull();
  });

  it("names the apps without a run in one line", async () => {
    const { fixture } = blendFixture({ listTestRuns: () => ({ runs: [], nextPageToken: "", totalCount: 0n }) });
    renderBlended(fixture, TestsBlendedRunsPage, { kind: "tests-runs" });
    expect(await screen.findByTestId("tests-blended-no-runs")).toHaveTextContent("No test runs yet: Shop, Blog, Wiki, Docs");
    expect(screen.queryByTestId("tests-no-runs")).toBeNull();
  });

  it("reads an older control plane's refusal of the empty project as not available", async () => {
    const { fixture } = blendFixture({
      listTestRuns: () => {
        throw new ConnectError("project is required", Code.InvalidArgument);
      },
    });
    renderBlended(fixture, TestsBlendedRunsPage, { kind: "tests-runs" });
    expect(await screen.findByTestId("tests-blended-list-unavailable")).toHaveTextContent("Lists of runs across apps aren't available here yet");
    expectNoSelectOne();
  });
});

describe("Tests › Flaky tests across apps", () => {
  it("lists every app's flaky tests in one list by flake rate, each tagged, with the state tabs", async () => {
    const { fixture, flakes } = blendFixture();
    renderBlended(fixture, TestsBlendedFlakyPage, { kind: "tests-flaky" });
    const list = await screen.findByTestId("tests-flaky-blended-list");
    expect(within(list).getAllByTestId(/^tests-flake-row-/).map((r) => r.getAttribute("data-testid"))).toEqual([
      "tests-flake-row-TestCheckout",
      "tests-flake-row-TestPublish",
      "tests-flake-row-TestCart",
    ]);
    expect(within(screen.getByTestId("tests-flake-row-TestPublish")).getByTestId("app-tag-blog")).toBeInTheDocument();
    expect(within(screen.getByTestId("tests-flake-row-TestCart")).getByTestId("app-tag-shop")).toBeInTheDocument();
    expect(within(screen.getByTestId("tests-flake-row-TestCart")).getByRole("link", { name: /TestCart/ })).toHaveAttribute("href", expect.stringContaining("/forge/p/shop/tests/flaky/"));
    expect(flakes.mock.calls.every(([req]) => req.projects.join() === "blog,docs,shop,wiki")).toBe(true);
    expect(screen.getByTestId("tests-flaky-filters")).toBeInTheDocument();
    // The counts are the server's totals across the apps.
    await waitFor(() => expect(screen.getByTestId("tests-flaky-count-flaky")).toHaveTextContent("4 flaky"));
    expectNoSelectOne();
  });

  it("keeps the state tab and the app filter in the read", async () => {
    const { fixture, flakes } = blendFixture();
    renderBlended(fixture, TestsBlendedFlakyPage, { kind: "tests-flaky" }, "?state=quarantined&only=blog");
    const list = await screen.findByTestId("tests-flaky-blended-list");
    expect(within(list).getAllByTestId(/^tests-flake-row-/)).toHaveLength(1);
    // One app shown: its rows carry no app tag (the header names the app).
    expect(within(list).queryByTestId(/^app-tag-/)).toBeNull();
    expect(flakes.mock.calls.some(([req]) => req.state === WireFlakeState.QUARANTINED && req.projects.join() === "blog")).toBe(true);
    expect(flakes.mock.calls.every(([req]) => req.projects.join() === "blog")).toBe(true);
  });

  it("refuses a reader bound to some environments, pointing at each app's own page", async () => {
    const { fixture } = blendFixture({ listFlakyTests: denied });
    renderBlended(fixture, TestsBlendedFlakyPage, { kind: "tests-flaky" });
    const state = await screen.findByTestId("tests-blended-list-denied");
    expect(within(state).getByTestId("app-tag-blog")).toHaveAttribute("href", "/forge/p/blog/tests/flaky");
    expectNoSelectOne();
  });
});
