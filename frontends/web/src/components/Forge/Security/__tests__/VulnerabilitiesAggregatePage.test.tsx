// Copyright (c) 2026 Reliant Labs

/**
 * The aggregate Vulnerabilities page (VulnerabilitiesAggregatePage): one
 * GetVulnerabilityPortfolio read for the projects in scope, the server's
 * totals as they are, a row per project ranked by critical then high, the
 * pinned All projects row, and the states: no data (folded), narrowed, truncated, no access,
 * an older server.
 */

import { cleanup, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";

vi.mock("../../../Layout/shellScopeNav", () => ({ navigateWithShellScope: vi.fn() }));
vi.mock("../../../Layout/sidebar/shellProject", () => ({
  useShellLastPick: (select: (state: { set: (key: string) => void }) => unknown) => select({ set: vi.fn() }),
  useShellSeveral: () => ({ mode: null, rows: [] }),
  sectionsAppOf: () => null,
  deployedAppOf: () => null,
}));

import type { EnvVulnSummary, Finding, PortfolioRequest, VulnPortfolio } from "@/services/controlPlane/vulnerabilities/types";

import { fixtureVulnerabilityApi } from "../fixtures";
import { emptyPortfolioRow, portfolioOfRows, portfolioRowOf } from "../vulnDataset";
import { VulnerabilitiesAggregatePage } from "../VulnerabilitiesAggregatePage";
import { renderWith } from "./securityTestUtils";

const APPS = [
  { key: "p1", name: "Blog", app: "blog", deployed: true },
  { key: "p2", name: "Shop", app: "shop", deployed: true },
  { key: "p3", name: "Docs", app: "docs", deployed: false },
];

const PAGE = { kind: "vulnerabilities" } as const;

afterEach(cleanup);

function renderPage(api: ReturnType<typeof fixtureVulnerabilityApi>, mode: "many" | "all" = "many") {
  return renderWith(api, <VulnerabilitiesAggregatePage page={PAGE} apps={APPS} mode={mode} />);
}

/** The fixture's api, answering the portfolio with `answer` for the projects it is asked about. */
function apiAnswering(answer: (req: PortfolioRequest) => VulnPortfolio) {
  const api = fixtureVulnerabilityApi("findings");
  api.getVulnerabilityPortfolio = async (req) => answer(req);
  return api;
}

describe("Vulnerabilities across several projects", () => {
  it("reads every project in one request and shows the server's totals and rows, most critical first", async () => {
    const api = fixtureVulnerabilityApi("findings");
    renderPage(api);
    const shop = await screen.findByTestId("vulnerabilities-aggregate-row-p2");

    // One read, the projects sorted, nothing summed here.
    const reads = api.calls.filter((call) => call.method === "getVulnerabilityPortfolio");
    expect(reads).toHaveLength(1);
    expect((reads[0]!.req as PortfolioRequest).projects).toEqual(["blog", "docs", "shop"]);

    // Shop has findings and leads; the projects with nothing promoted fold into one row, in their order.
    const rows = within(screen.getByTestId("project-breakdown")).getAllByTestId(/^vulnerabilities-aggregate-row-/);
    expect(rows.map((row) => row.getAttribute("data-testid"))).toEqual(["vulnerabilities-aggregate-row-p2"]);
    expect(screen.getByTestId("aggregate-idle-toggle")).toHaveTextContent("2 projects with nothing scanned");
    expect(screen.getByTestId("aggregate-idle-toggle")).toHaveTextContent("Blog, Docs");
    await userEvent.setup().click(screen.getByTestId("aggregate-idle-toggle"));
    expect(screen.getByTestId("vulnerabilities-aggregate-row-p1")).toHaveAttribute("data-access", "no-data");
    expect(screen.getByTestId("vulnerabilities-aggregate-row-p1")).toHaveTextContent("No data yet");

    // The row opens the project's own Vulnerabilities page.
    expect(shop).toHaveAttribute("href", "/forge/p/shop/security/vulnerabilities");
    expect(screen.getByTestId("vulnerabilities-coverage-shop")).toHaveTextContent(/^scanned \d+ of \d+ artifacts/);

    // The pinned row is the totals the server sent, in the table's columns: shop's row is the only one with data, so they agree.
    const portfolio = await api.getVulnerabilityPortfolio({ orgId: null, projects: ["blog", "docs", "shop"] });
    const total = screen.getByTestId("aggregate-total");
    const cells = within(total).getAllByRole("cell");
    expect(cells[0]).toHaveTextContent(String(portfolio.totals.counts.critical));
    expect(cells[5]).toHaveTextContent(String(portfolio.totals.kev));
    expect(portfolio.totals.counts.critical).toBeGreaterThan(0);
    expect(within(total).getByText("1 of 3 projects scanned")).toBeInTheDocument();

    expect(screen.queryByTestId("drill-down-hint")).toBeNull();
    expect(screen.getByTestId("aggregate-more")).toHaveTextContent("One project's page lists its findings per environment and opens each advisory.");
    expect(screen.getByTestId("aggregate-scope")).toHaveTextContent("3 projects, each finding counted once per project across the environments you can read.");
  });

  it("ranks by critical findings, then high", async () => {
    const row = (project: string, critical: number, high: number) => ({ ...emptyPortfolioRow(project), hasData: true, counts: { ...emptyPortfolioRow(project).counts, critical, high } });
    renderPage(apiAnswering(() => portfolioOfRows([row("blog", 1, 9), row("docs", 2, 0), row("shop", 1, 10)], null)));
    await screen.findByTestId("vulnerabilities-aggregate-row-p1");
    const rows = within(screen.getByTestId("project-breakdown")).getAllByTestId(/^vulnerabilities-aggregate-row-/);
    expect(within(rows[0]!).getAllByRole("cell")[0]).toHaveTextContent("2");
    expect(rows.map((r) => r.getAttribute("data-testid"))).toEqual(["vulnerabilities-aggregate-row-p3", "vulnerabilities-aggregate-row-p2", "vulnerabilities-aggregate-row-p1"]);
  });

  it("says when the reader's access narrows a project, and when the org's read was cut at 50 projects", async () => {
    const narrowed = { ...emptyPortfolioRow("shop"), hasData: true, narrowed: true, coverage: { artifacts: 4, withSbom: 4, scanned: 3 }, scanState: "pending" as const };
    renderPage(apiAnswering(() => portfolioOfRows([narrowed], null, true)), "all");
    expect(await screen.findByTestId("vuln-portfolio-narrowed")).toHaveTextContent("Your access covers only some environments of 1 project");
    expect(screen.getByTestId("vuln-portfolio-truncated")).toHaveTextContent("Only the 50 projects with the most recent SBOM are counted");
    expect(screen.getByTestId("vulnerabilities-coverage-shop")).toHaveTextContent("scanned 3 of 4 artifacts");
    expect(screen.getByTestId("vulnerabilities-coverage-shop")).toHaveTextContent("a scan is pending · your environments only");
    // A project the answer left out is said so, never shown as clean.
    expect(screen.getByTestId("vulnerabilities-aggregate-row-p1")).toHaveAttribute("data-access", "not-included");
  });

  it("asks for the org's projects with an SBOM when every project is shown and there are more than one read takes", async () => {
    const api = fixtureVulnerabilityApi("findings");
    const many = Array.from({ length: 51 }, (_, i) => ({ key: `k${i}`, name: `P${i}`, app: `p${i}`, deployed: true }));
    renderWith(api, <VulnerabilitiesAggregatePage page={PAGE} apps={many} mode="all" />);
    await waitFor(() => expect(api.calls.some((call) => call.method === "getVulnerabilityPortfolio")).toBe(true));
    expect((api.calls.find((call) => call.method === "getVulnerabilityPortfolio")!.req as PortfolioRequest).projects).toEqual([]);
  });

  it("is refused for a reader who may read none of the projects", async () => {
    renderPage(fixtureVulnerabilityApi("denied"));
    expect(await screen.findByTestId("vuln-portfolio-denied")).toHaveTextContent("You can't read these projects' vulnerabilities");
    expect(screen.queryByTestId("project-breakdown")).toBeNull();
    expect(screen.queryByTestId("aggregate-total")).toBeNull();
  });

  it("says an older control plane has no figures across projects, never that they are clean", async () => {
    renderPage(fixtureVulnerabilityApi("not-configured"));
    const state = await screen.findByTestId("vuln-portfolio-unavailable");
    expect(state).toHaveTextContent("Vulnerability figures across projects aren't available here yet");
    expect(state).toHaveTextContent("Nothing here means these projects are clean.");
  });
});

describe("the fixtures' portfolio row (the server's counting rule)", () => {
  const finding = (id: string, severity: Finding["advisory"]["severity"], exempt: boolean): Finding => ({
    advisory: { id, aliases: [], severity, cvss: null, kev: false, epss: null, summary: "", references: [] },
    package: { name: "x", version: "1", type: "npm", purl: `pkg:npm/x@1#${id}`, location: "" },
    fixedVersions: [],
    fixState: "fixed",
    artifactNames: ["api"],
    environmentIds: [],
    firstSeenMs: null,
    exemption: exempt ? { environmentId: "e", advisoryId: id, reason: "", expiresMs: null } : null,
    blocking: false,
  });
  const summary = (releaseId: string): EnvVulnSummary => ({
    environmentId: releaseId,
    environmentName: "",
    releaseId,
    releaseVersion: releaseId,
    counts: emptyPortfolioRow("").counts,
    kev: 0,
    fixable: 0,
    blocking: 0,
    exempt: 0,
    coverage: { artifacts: 2, withSbom: 2, scanned: 2 },
    lastScannedMs: 1,
    scanState: "scanned",
    failingSinceMs: null,
  });

  it("counts a finding once across environments, exempt only where every one exempts it, in prod only unexempted there", () => {
    const row = portfolioRowOf("shop", [
      { name: "prod", findings: [finding("A", "critical", true), finding("B", "high", false)], summary: summary("r1") },
      { name: "staging", findings: [finding("A", "critical", false), finding("B", "high", false)], summary: summary("r1") },
    ]);
    expect(row.counts.critical).toBe(1);
    expect(row.counts.high).toBe(1);
    expect(row.inProdCounts).toMatchObject({ critical: 0, high: 1 });
    expect(row.exempt).toBe(0);
    // One release running in both environments is covered once.
    expect(row.coverage).toEqual({ artifacts: 2, withSbom: 2, scanned: 2 });
    expect(row.environmentsCounted).toBe(2);
    expect(row.prodEnvironmentsCounted).toBe(1);
  });
});
