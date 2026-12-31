// Copyright (c) 2026 Reliant Labs

/**
 * The blended Security pages (dev-docs/design/group-console.md): every shown
 * app's findings (and SBOMs) in ONE list, most severe first, each row tagged
 * with its app; the group summary from the portfolio; `?only=` narrows; an
 * app with nothing deployed is named, never read; no "select one project".
 */

import { cleanup, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import type { EnvVulnSummary, Finding, ReleaseVulnerabilities, VulnSummary } from "@/services/controlPlane/vulnerabilities/types";

import type { VulnPortfolio, VulnPortfolioProject } from "@/services/controlPlane/vulnerabilities/types";

vi.mock("@/hooks/apps-queries", async () => {
  const { blendSummaries } = await import("./blendTestHarness");
  return { useApps: () => ({ apps: blendSummaries, loading: false }) };
});
vi.mock("@/fixtures/scope", () => ({ AppScopeProvider: ({ children }: { children: React.ReactNode }) => <>{children}</> }));
vi.mock("../../../Layout/sidebar/shellProject", () => ({
  useShellLastPick: (select: (state: { set: (key: string) => void }) => unknown) => select({ set: () => {} }),
  useShellSeveral: () => ({ mode: null, rows: [] }),
  sectionsAppOf: () => null,
  deployedAppOf: () => null,
}));

const reads = vi.hoisted(() => ({ summary: [] as string[], list: [] as string[], portfolio: [] as string[][], sboms: [] as string[] }));

const counts = (critical: number, high: number, low = 0) => ({ critical, high, medium: 0, low, negligible: 0, unknown: 0 });

function env(app: string, release: string, c: EnvVulnSummary["counts"]): EnvVulnSummary {
  return {
    environmentId: `${app}-prod`,
    environmentName: "prod",
    releaseId: `${app}-r1`,
    releaseVersion: release,
    counts: c,
    kev: 0,
    fixable: 1,
    blocking: 0,
    exempt: 0,
    coverage: { artifacts: 2, withSbom: 2, scanned: 2 },
    lastScannedMs: Date.UTC(2026, 11, 14),
    scanState: "scanned",
    failingSinceMs: null,
  };
}

function finding(app: string, id: string, severity: Finding["advisory"]["severity"]): Finding {
  return {
    advisory: { id, aliases: [], severity, cvss: null, kev: false, epss: null, summary: `${id} in ${app}`, references: [] },
    package: { name: `${app}-lib`, version: "1.0.0", type: "npm", purl: `pkg:npm/${app}-lib@1.0.0`, location: "" },
    fixedVersions: [],
    fixState: "not-fixed",
    artifactNames: [`${app}-web`],
    environmentIds: [`${app}-prod`],
    firstSeenMs: null,
    exemption: null,
    blocking: false,
  };
}

const SUMMARY: Record<string, VulnSummary> = {
  shop: { environments: [env("shop", "v1.2.0", counts(1, 0, 1))], database: null },
  blog: { environments: [env("blog", "v0.9.0", counts(0, 1))], database: null },
};
const FINDINGS: Record<string, Finding[]> = {
  shop: [finding("shop", "CVE-2026-0001", "critical"), finding("shop", "CVE-2026-0003", "low")],
  blog: [finding("blog", "CVE-2026-0002", "high")],
};
const row = (project: string, c: VulnPortfolioProject["counts"]): VulnPortfolioProject => ({
  project,
  hasData: true,
  narrowed: false,
  counts: c,
  inProdCounts: c,
  kev: 0,
  fixable: 1,
  blocking: 0,
  exempt: 0,
  coverage: { artifacts: 2, withSbom: 2, scanned: 2 },
  scanState: "scanned",
  lastScannedMs: null,
  failingSinceMs: null,
  environmentsCounted: 1,
  prodEnvironmentsCounted: 1,
});
const PORTFOLIO: VulnPortfolio = {
  projects: [row("shop", counts(1, 0, 1)), row("blog", counts(0, 1))],
  totals: {
    projects: 2,
    projectsWithData: 2,
    projectsNarrowed: 0,
    counts: counts(1, 1, 1),
    inProdCounts: counts(1, 1, 1),
    kev: 0,
    fixable: 2,
    blocking: 0,
    exempt: 0,
    coverage: { artifacts: 4, withSbom: 4, scanned: 4 },
    scanState: "scanned",
    environmentsCounted: 2,
    prodEnvironmentsCounted: 2,
  },
  truncated: false,
  database: null,
};
const RELEASE = (app: string): ReleaseVulnerabilities =>
  ({
    artifacts: [{ artifactName: `${app}-web`, sbomDigest: "sha256:abc", source: app === "blog" ? "published-site" : "image", format: "cyclonedx", generator: "syft", componentCount: 12, scanState: "scanned", lastScannedMs: null, scanError: "" }],
    coverage: { artifacts: 1, withSbom: 1, scanned: 1 },
  }) as unknown as ReleaseVulnerabilities;

// Every answer is one object per app, as the query cache keeps it: a probe publishes it once.
const answers = new Map<string, unknown>();
const once = <T,>(key: string, make: () => T): T => {
  if (!answers.has(key)) answers.set(key, make());
  return answers.get(key) as T;
};
const refetch = () => Promise.resolve();

vi.mock("@/hooks/vulnerability-queries", () => ({
  useVulnerabilitySummary: (project: string) => {
    reads.summary.push(project);
    return once(`summary:${project}`, () => ({ data: SUMMARY[project], isLoading: false, isFetching: false, error: null, refetch }));
  },
  useVulnerabilities: (project: string, filters: unknown) => {
    if (filters) reads.list.push(project);
    return once(`list:${project}:${!!filters}`, () =>
      filters
        ? { data: { pages: [{ findings: FINDINGS[project] ?? [] }] }, isPending: false, isPlaceholderData: false, error: null, hasNextPage: false, isFetchingNextPage: false, fetchNextPage: refetch, refetch }
        : { data: undefined, isPending: true, isPlaceholderData: false, error: null, hasNextPage: false, isFetchingNextPage: false, fetchNextPage: refetch, refetch }
    );
  },
  useVulnerabilityPortfolio: (projects: readonly string[]) => {
    reads.portfolio.push([...projects]);
    return once(`portfolio:${[...projects].sort().join(",")}`, () => ({ data: { ...PORTFOLIO, projects: PORTFOLIO.projects.filter((r) => projects.includes(r.project)) }, error: null, isLoading: false }));
  },
  useReleaseSboms: (project: string, releases: readonly { version: string }[]) => {
    reads.sboms.push(project);
    return releases.map((rel) => once(`sboms:${project}:${rel.version}`, () => ({ data: RELEASE(project), isLoading: false, error: null, dataUpdatedAt: 1, refetch })));
  },
}));

const { renderBlended } = await import("./blendTestHarness");
const { VulnerabilitiesBlendedPage } = await import("../VulnerabilitiesBlendedPage");
const { SbomsBlendedPage } = await import("../SbomsBlendedPage");

afterEach(() => {
  cleanup();
  reads.summary.length = 0;
  reads.list.length = 0;
  reads.portfolio.length = 0;
  reads.sboms.length = 0;
});

describe("VulnerabilitiesBlendedPage", () => {
  it("lists every app's findings in one list, most severe first, each tagged with its app and opening its advisory there", async () => {
    renderBlended(VulnerabilitiesBlendedPage, { kind: "vulnerabilities" }, "/forge/p/shop/security/vulnerabilities");
    const list = await screen.findByTestId("vuln-list");
    const rows = within(list).getAllByRole("row").filter((r) => r.getAttribute("data-testid")?.startsWith("vuln-row-"));
    expect(rows.map((r) => r.getAttribute("data-testid"))).toEqual(["vuln-row-shop-CVE-2026-0001", "vuln-row-blog-CVE-2026-0002", "vuln-row-shop-CVE-2026-0003"]);
    expect(within(rows[0]!).getByTestId("app-tag-shop")).toBeInTheDocument();
    expect(within(rows[1]!).getByTestId("app-tag-blog")).toBeInTheDocument();
    expect(within(list).getAllByRole("link").map((link) => link.getAttribute("href"))).toEqual(
      expect.arrayContaining(["/forge/p/blog/security/vulnerabilities/CVE-2026-0002", "/forge/p/shop/security/vulnerabilities/CVE-2026-0001"])
    );
    // The filters stay.
    expect(screen.getByTestId("vuln-filters")).toBeInTheDocument();
  });

  it("summarises the group from ONE portfolio read, with each app's scan state in words", async () => {
    renderBlended(VulnerabilitiesBlendedPage, { kind: "vulnerabilities" }, "/forge/p/shop/security/vulnerabilities");
    const summary = await screen.findByTestId("vuln-group-summary");
    expect(within(screen.getByTestId("vuln-group-totals")).getByText("Critical").nextSibling).toHaveTextContent("1");
    expect(within(summary).getByTestId("vuln-group-scan-shop")).toHaveTextContent("scanned 2 of 2 artifacts");
    expect(within(summary).getByTestId("vuln-group-env-blog-prod")).toHaveTextContent("prod v0.9.0 · 1 high");
    // One read of the shown apps: never the app with nothing deployed.
    expect(new Set(reads.portfolio.map((p) => [...p].sort().join(",")))).toEqual(new Set(["blog,shop"]));
  });

  it("says beside no known vulnerabilities that a site's scripts were not checked, in the app it is true of", async () => {
    const kept = { summary: { ...SUMMARY }, findings: { ...FINDINGS } };
    Object.assign(SUMMARY, { shop: { environments: [env("shop", "v1.2.0", counts(0, 0))], database: null }, blog: { environments: [env("blog", "v0.9.0", counts(0, 0))], database: null } });
    Object.assign(FINDINGS, { shop: [], blog: [] });
    answers.clear();
    try {
      renderBlended(VulnerabilitiesBlendedPage, { kind: "vulnerabilities" }, "/forge/p/shop/security/vulnerabilities");
      expect(await screen.findByTestId("vuln-none-known")).toHaveTextContent("jquery.min.js");
      expect(screen.getByTestId("vuln-group-env-blog-prod")).toHaveTextContent("no known vulnerabilities · scripts copied into the site not checked");
      expect(screen.getByTestId("vuln-group-env-shop-prod")).toHaveTextContent("no known vulnerabilities");
      expect(screen.getByTestId("vuln-group-env-shop-prod")).not.toHaveTextContent("not checked");
    } finally {
      Object.assign(SUMMARY, kept.summary);
      Object.assign(FINDINGS, kept.findings);
      answers.clear();
    }
  });

  it("narrows to one app with ?only=, and names the app with nothing deployed without reading it", async () => {
    renderBlended(VulnerabilitiesBlendedPage, { kind: "vulnerabilities" }, "/forge/p/shop/security/vulnerabilities?only=blog");
    const list = await screen.findByTestId("vuln-list");
    expect(within(list).getByTestId("vuln-row-blog-CVE-2026-0002")).toBeInTheDocument();
    expect(within(list).queryByTestId("app-tag-shop")).toBeNull();
    expect(reads.summary).not.toContain("shop");

    cleanup();
    renderBlended(VulnerabilitiesBlendedPage, { kind: "vulnerabilities" }, "/forge/p/shop/security/vulnerabilities");
    // Its pill says it is not deployed (Console/severalProjects.tsx ProjectFilter): no notes line repeats it.
    expect(await screen.findByTestId("project-filter-draft")).toHaveAccessibleDescription("Not deployed");
    expect(screen.queryByTestId("blend-notes")).toBeNull();
    expect(reads.summary).not.toContain("draft");
    expect(screen.queryByText(/select one project/i)).toBeNull();
  });
});

describe("SbomsBlendedPage", () => {
  it("lists every app's artifacts in one table, each tagged with its app and release", async () => {
    renderBlended(SbomsBlendedPage, { kind: "sboms" }, "/forge/p/shop/security/sboms");
    const shop = await screen.findByTestId("sbom-shop-shop-web");
    const blog = screen.getByTestId("sbom-blog-blog-web");
    expect(within(shop).getByTestId("app-tag-shop")).toBeInTheDocument();
    expect(within(blog).getByTestId("app-tag-blog")).toBeInTheDocument();
    expect(within(blog).getByTestId("sbom-site-scripts-blog-web")).toHaveTextContent("jquery.min.js");
    expect(within(shop).queryByTestId("sbom-site-scripts-shop-web")).toBeNull();
    expect(within(blog).getByRole("link", { name: "v0.9.0" })).toHaveAttribute("href", "/forge/p/blog/releases/v0.9.0");
    // Its pill says it is not deployed (Console/severalProjects.tsx ProjectFilter): no notes line repeats it.
    expect(screen.getByTestId("project-filter-draft")).toHaveAccessibleDescription("Not deployed");
    expect(screen.queryByTestId("blend-notes")).toBeNull();
    expect(reads.sboms).not.toContain("draft");
    expect(screen.queryByText(/select one project/i)).toBeNull();
  });

  it("narrows to one app with ?only=", async () => {
    renderBlended(SbomsBlendedPage, { kind: "sboms" }, "/forge/p/shop/security/sboms?only=shop");
    expect(await screen.findByTestId("sbom-shop-shop-web")).toBeInTheDocument();
    expect(screen.queryByTestId("sbom-blog-blog-web")).toBeNull();
  });
});
