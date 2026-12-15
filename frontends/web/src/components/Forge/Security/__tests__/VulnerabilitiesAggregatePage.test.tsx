// Copyright (c) 2026 Reliant Labs

/**
 * The aggregate Security › Vulnerabilities (VulnerabilitiesAggregatePage),
 * the org's vulnerability portfolio: one GetVulnerabilityPortfolio read for
 * the projects in scope over the fixture VulnerabilityService (so wire.ts's
 * request and mapping run as in production), the server's totals as they
 * are, a row per project, a source scan's row under its project, and the
 * states: nothing scanned, never scanned releases (no counts, never zeros),
 * no access, an older control plane, a failed read.
 */

import type { ReactNode } from "react";
import { cleanup, screen, within } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, describe, expect, it, vi } from "vitest";

import type { PortfolioRequest, VulnPortfolioProject, VulnSourceScan } from "@/services/controlPlane/vulnerabilities/types";

vi.mock("@/services/controlPlane/config", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/services/controlPlane/config")>()),
  hasControlPlane: false,
}));
vi.mock("@/components/forge-ui/link", () => ({
  default: ({ href, children, ...rest }: { href: string; children: ReactNode }) => (
    <a href={href} {...rest}>
      {children}
    </a>
  ),
}));
vi.mock("../../../Layout/shellScopeNav", () => ({ navigateWithShellScope: vi.fn() }));
vi.mock("../../../Layout/sidebar/shellProject", () => ({
  useShellLastPick: (select: (state: { set: (key: string) => void }) => unknown) => select({ set: vi.fn() }),
  useShellSeveral: () => ({ mode: null, rows: [] }),
  sectionsAppOf: () => null,
  deployedAppOf: () => null,
}));

import { FIXTURE_DATABASE, FIXTURE_NOW, FIXTURE_PROJECT, fixtureVulnerabilityApi, type VulnScenario } from "../fixtures";
import { VulnerabilitiesAggregatePage, VulnerabilitiesPortfolio, type PortfolioRead } from "../VulnerabilitiesAggregatePage";
import { emptyPortfolioRow, portfolioOfRows } from "../vulnDataset";
import type { VulnerabilityReads } from "../vulnService";
import type { SeveralApp } from "../../Console/severalProjects";
import { renderWith } from "./securityTestUtils";

const APPS: SeveralApp[] = [
  { key: "p1", name: "Shop", app: FIXTURE_PROJECT, deployed: true },
  { key: "p2", name: "Blog", app: "blog", deployed: true },
];

const PAGE = { kind: "vulnerabilities" } as const;

afterEach(cleanup);

function renderPortfolio(reads: VulnerabilityReads, apps = APPS, mode: "many" | "all" = "many") {
  return renderWith(reads, <VulnerabilitiesAggregatePage page={PAGE} apps={apps} mode={mode} />);
}

/** A fixture whose portfolio read fails with `error`, every other read as `scenario` answers it. */
function failing(error: ConnectError, scenario: VulnScenario = "findings"): VulnerabilityReads {
  return {
    ...fixtureVulnerabilityApi(scenario),
    getVulnerabilityPortfolio: () => {
      throw error;
    },
  };
}

describe("the aggregate Vulnerabilities page", () => {
  it("reads one portfolio for the projects' apps and shows each project's row and the server's totals", async () => {
    const api = fixtureVulnerabilityApi("findings");
    const expected = await fixtureVulnerabilityApi("findings").getVulnerabilityPortfolio({ orgId: null, projects: [FIXTURE_PROJECT] });
    const shopRow = expected.projects[0]!;
    renderPortfolio(api);

    const shop = await screen.findByTestId("vuln-aggregate-row-p1");
    const portfolioCalls = api.calls.filter((call) => call.method === "getVulnerabilityPortfolio");
    expect(portfolioCalls).toHaveLength(1);
    expect((portfolioCalls[0]!.req as PortfolioRequest).projects).toEqual(["blog", "shop"]);
    // Only the portfolio: never one summary per project.
    expect(api.calls.filter((call) => call.method !== "getVulnerabilityPortfolio")).toEqual([]);

    expect(shop).toHaveAttribute("href", "/forge/p/shop/security/vulnerabilities");
    expect(shop).toHaveTextContent("2 environments, 1 prod");
    expect(within(shop).getByTestId("vuln-aggregate-p1-critical")).toHaveTextContent(String(shopRow.counts.critical));
    expect(within(shop).getByTestId("vuln-aggregate-p1-high")).toHaveTextContent(String(shopRow.counts.high));
    expect(within(shop).getByTestId("vuln-aggregate-p1-medium")).toHaveTextContent(String(shopRow.counts.medium));
    expect(within(shop).getByTestId("vuln-aggregate-p1-low")).toHaveTextContent(String(shopRow.counts.low));
    expect(shopRow.counts.critical).toBeGreaterThan(0);
    expect(within(shop).getByTestId("vuln-aggregate-p1-critical")).toHaveClass("text-danger-ink");

    // blog has nothing deployed: no data, never zero findings.
    expect(within(screen.getByTestId("vuln-aggregate-row-p2")).getByText("No data yet")).toBeInTheDocument();

    const totals = screen.getByTestId("aggregate-totals");
    expect(within(totals).getByText("Projects with a deployed release")).toBeInTheDocument();
    expect(within(totals).getByText("1 of 2")).toBeInTheDocument();
    expect(within(totals).getByText("Known exploited (KEV)")).toBeInTheDocument();
    expect(within(totals).getByText("Would block a promotion")).toBeInTheDocument();
    // No row has a source scan: the strip says nothing of them.
    expect(within(totals).queryByText(/source scans/)).toBeNull();

    expect(screen.getByTestId("vuln-portfolio-database")).toHaveTextContent(`Scanned with ${FIXTURE_DATABASE.scanner} ${FIXTURE_DATABASE.scannerVersion} against a database built`);
    expect(screen.getByRole("note")).toHaveTextContent("Select one project to filter its findings by environment, severity and fix, and open each advisory.");
  });

  it("shows no counts for releases that were never scanned: unknown is not zero", async () => {
    renderPortfolio(fixtureVulnerabilityApi("no-sbom"));
    const shop = await screen.findByTestId("vuln-aggregate-row-p1");
    expect(within(shop).getByTestId("vuln-aggregate-p1-critical")).toHaveTextContent("—");
    expect(within(shop).getByText("Not scanned")).toBeInTheDocument();
    expect(within(shop).queryByText("0")).toBeNull();
  });

  it("warns when the scanner database is past its freshness bound", async () => {
    renderPortfolio(fixtureVulnerabilityApi("stale"));
    expect(await screen.findByTestId("vuln-portfolio-database-stale")).toHaveTextContent("past its freshness bound");
    expect(within(screen.getByTestId("vuln-aggregate-row-p1")).getByText("Stale database")).toBeInTheDocument();
  });

  it("says how to get a first scan when nothing in scope was ever scanned, never 'no vulnerabilities'", async () => {
    renderPortfolio(fixtureVulnerabilityApi("nothing-deployed"));
    const empty = await screen.findByTestId("vuln-portfolio-not-scanned");
    expect(empty).toHaveTextContent("No project here has been scanned yet");
    expect(empty).toHaveTextContent("unknown, not absent");
    expect(empty).toHaveTextContent("reliant forge env deploy <env>");
    expect(empty).toHaveTextContent("reliant forge release record --env <env> --version <version> --sbom-source .");
    expect(screen.queryByTestId("aggregate-totals")).toBeNull();
    expect(screen.queryByTestId("project-breakdown")).toBeNull();
    expect(screen.queryByText(/No known vulnerabilities/)).toBeNull();
  });

  it("says vuln:read is needed when the server refuses the reader", async () => {
    renderPortfolio(failing(new ConnectError("missing vuln:read", Code.PermissionDenied)));
    const denied = await screen.findByTestId("vuln-portfolio-denied");
    expect(denied).toHaveTextContent("You can't read vulnerabilities across these projects");
    expect(denied).toHaveTextContent("vuln:read");
    expect(screen.queryByTestId("aggregate-totals")).toBeNull();
    expect(screen.queryByTestId("project-breakdown")).toBeNull();
    // The way out: one project's own page.
    expect(screen.getByTestId("drill-down-hint")).toBeInTheDocument();
  });

  it("reads a control plane without the portfolio (Unimplemented) as not available, never as no data", async () => {
    // fixtureVulnerabilityApi's four per-project reads, and no portfolio: today's older control planes.
    const { getVulnerabilityPortfolio: _omitted, ...older } = fixtureVulnerabilityApi("findings");
    renderPortfolio(older);
    expect(await screen.findByTestId("vuln-portfolio-unavailable")).toHaveTextContent("Vulnerabilities across projects aren't available here yet");
    expect(screen.queryByText("No data yet")).toBeNull();
  });

  it("offers a retry when the control plane did not answer", async () => {
    // retry-after 0: the two retries of a blip run at once.
    renderPortfolio(failing(new ConnectError("upstream reset", Code.Unavailable, new Headers({ "retry-after": "0" }))));
    const error = await screen.findByTestId("vuln-portfolio-error");
    expect(error).toHaveAttribute("data-kind", "unavailable");
    expect(within(error).getByRole("button", { name: /Try again/ })).toBeInTheDocument();
  });

  it("asks for the org's projects when more are in scope than one read names, and says when the server truncated", async () => {
    const many = Array.from({ length: 51 }, (_, i) => ({ key: `k${i}`, name: `App ${i}`, app: `app-${String(i).padStart(2, "0")}` }));
    const requests: PortfolioRequest[] = [];
    const shop = (await fixtureVulnerabilityApi("findings").getVulnerabilityPortfolio({ orgId: null, projects: [FIXTURE_PROJECT] })).projects[0]!;
    renderPortfolio(
      {
        ...fixtureVulnerabilityApi("findings"),
        getVulnerabilityPortfolio: (req) => {
          requests.push(req);
          return portfolioOfRows([{ ...shop, project: "app-00" }], FIXTURE_DATABASE, true);
        },
      },
      many,
      "all"
    );
    expect(await screen.findByTestId("vuln-portfolio-truncated")).toHaveTextContent("Only the 50 projects with the most recent SBOMs are counted");
    expect(requests[0]!.projects).toEqual([]);
    expect(within(screen.getByTestId("vuln-aggregate-row-k50")).getByText("Not included in this read")).toBeInTheDocument();
  });
});

// ── Source scans ────────────────────────────────────────────────────────────
// A source row reaches the page once the vendored contract carries
// VulnerabilityPortfolioProject.source (control-plane#5059; wire.ts
// portfolioRowOf). Until then no transport can deliver one, so these render
// the page over the plain answer the hook would select.

const SOURCE: VulnSourceScan = {
  ref: "main",
  commitSha: "9f3c2a1d00e4b5c6a7f8091a2b3c4d5e6f708192",
  recordedMs: FIXTURE_NOW - 3_600_000,
  runUrl: "https://github.com/acme/mobile/actions/runs/42",
  sbomDigest: `sha256:${"ab".repeat(32)}`,
  componentCount: 812,
  counts: { critical: 2, high: 1, medium: 4, low: 0, negligible: 0, unknown: 0 },
  kev: 1,
  fixable: 3,
  scanState: "scanned",
  lastScannedMs: FIXTURE_NOW - 3_600_000,
  failingSinceMs: null,
  scanError: "",
};

function answered(rows: VulnPortfolioProject[]): PortfolioRead {
  const data = portfolioOfRows(rows, FIXTURE_DATABASE);
  return { data, error: null, isFetching: false, refetch: () => undefined, capped: false };
}

function renderPortfolioView(read: PortfolioRead, apps = APPS) {
  return renderWith(null, <VulnerabilitiesPortfolio page={PAGE} apps={apps} mode="many" portfolio={read} />);
}

describe("the aggregate Vulnerabilities page's source scans", () => {
  it("shows a project's source scan as its own row under the project, counted apart from its environments", async () => {
    const api = fixtureVulnerabilityApi("findings");
    const shop = (await api.getVulnerabilityPortfolio({ orgId: null, projects: [FIXTURE_PROJECT] })).projects[0]!;
    renderPortfolioView(answered([{ ...shop, source: SOURCE }, emptyPortfolioRow("blog")]));

    const source = screen.getByTestId("vuln-aggregate-source-p1");
    expect(source).toHaveTextContent("Source scan");
    expect(source).toHaveTextContent("main");
    expect(source).toHaveTextContent("@ 9f3c2a1");
    expect(within(source).getByTestId("vuln-aggregate-source-p1-critical")).toHaveTextContent("2");
    expect(within(source).getByTestId("vuln-aggregate-source-p1-medium")).toHaveTextContent("4");
    expect(within(source).getByTestId("vuln-aggregate-source-p1-run")).toHaveAttribute("href", SOURCE.runUrl);
    // Its own row, not a link into the project: the source tree has no page here.
    expect(source.tagName).toBe("DIV");
    // The project's environment row still shows the environments' own figures.
    expect(within(screen.getByTestId("vuln-aggregate-row-p1")).getByTestId("vuln-aggregate-p1-critical")).toHaveTextContent(String(shop.counts.critical));

    const totals = screen.getByTestId("aggregate-totals");
    expect(within(totals).getByText("Critical or high in source scans (1 project)")).toBeInTheDocument();
    expect(screen.queryByTestId("vuln-aggregate-source-p2")).toBeNull();
  });

  it("lists a project scanned only from source, with no deployed release, and never as 'not scanned'", () => {
    renderPortfolioView(answered([emptyPortfolioRow(FIXTURE_PROJECT), { ...emptyPortfolioRow("blog"), source: SOURCE }]));
    expect(screen.queryByTestId("vuln-portfolio-not-scanned")).toBeNull();
    const blog = screen.getByTestId("vuln-aggregate-row-p2");
    expect(blog).toHaveAttribute("data-access", "ok");
    expect(blog).toHaveTextContent("No deployed release");
    expect(within(screen.getByTestId("vuln-aggregate-source-p2")).getByTestId("vuln-aggregate-source-p2-critical")).toHaveTextContent("2");
  });

  it("shows a pending source scan without counts, and links only an http(s) CI run", () => {
    renderPortfolioView(answered([{ ...emptyPortfolioRow(FIXTURE_PROJECT), source: { ...SOURCE, scanState: "pending", lastScannedMs: null, runUrl: "javascript:alert(1)" } }]));
    const source = screen.getByTestId("vuln-aggregate-source-p1");
    expect(within(source).getByTestId("vuln-aggregate-source-p1-critical")).toHaveTextContent("—");
    expect(source).toHaveTextContent("Scan pending");
    expect(within(source).queryByTestId("vuln-aggregate-source-p1-run")).toBeNull();
  });
});
