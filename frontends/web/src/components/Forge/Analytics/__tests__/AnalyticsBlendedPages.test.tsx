// Copyright (c) 2026 Reliant Labs

/**
 * The blended Analytics, Events & metrics and Site insights pages
 * (dev-docs/design/group-console.md): the panels over the group in ONE read
 * (QueryScope.project_ids = the shown apps, env ids = their environments in
 * scope), with the rows the one-app page lists (events, metrics, routes,
 * audited sites) across apps, each tagged with its app; `?only=` narrows; an
 * app with nothing deployed is named, never read.
 */

import { cleanup, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import type { ObsScope, Panel, PanelResult } from "@/services/controlPlane/observability/types";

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
vi.mock("../../Observability/charts/UPlotChart", () => ({ UPlotChart: () => <div data-testid="chart" /> }));
vi.mock("../../Observability/Dashboards/PanelBody", () => ({ PanelBody: ({ panel }: { panel: Panel }) => <div data-testid={`panel-body-${panel.id}`} /> }));

const reads = vi.hoisted(() => ({ panels: [] as { panel: string; scope: ObsScope | null }[], catalogs: [] as (string | undefined)[] }));

const sql = (columns: string[], rows: { group: Record<string, string>; values: (number | null)[] }[]): PanelResult =>
  ({ kind: "sql", unit: "", series: [], columns, rows, stepSeconds: 0, truncated: false, funnelSteps: [], issues: [], sessions: [], seriesMeta: [], seriesTotal: 0, warnings: [] }) as unknown as PanelResult;

const vitals = (lcp: number, views: number) => {
  const columns: string[] = [];
  const values: number[] = [];
  for (const v of ["lcp", "inp", "cls", "fcp", "ttfb"]) {
    columns.push(v, `${v}_good`, `${v}_ni`, `${v}_poor`);
    values.push(v === "lcp" ? lcp : v === "cls" ? 0.01 : 100, 10, 0, 0);
  }
  return { columns: [...columns, "views"], values: [...values, views] };
};

function answer(panel: Panel, scope: ObsScope): PanelResult | undefined {
  if (panel.id === "product-events-catalog-by-env") {
    return sql(
      ["events", "users", "last_seen"],
      [
        { group: { env: "shop-prod", event: "product.checkout" }, values: [40, 12, 1_765_000_000] },
        { group: { env: "blog-prod", event: "product.subscribe" }, values: [9, 7, 1_765_000_000] },
        { group: { env: "elsewhere", event: "product.other" }, values: [99, 1, 1_765_000_000] },
      ].filter((row) => scope.envIds.includes(row.group.env))
    );
  }
  if (panel.id === "speed-insights-summary") {
    const v = vitals(1800, 120);
    return sql(v.columns, [{ group: { scope: "all" }, values: v.values }]);
  }
  if (panel.id === "speed-insights-routes-by-app") {
    const a = vitals(4200, 30);
    const b = vitals(1200, 90);
    return sql(a.columns, [
      { group: { app: "shop", page: "/cart" }, values: a.values },
      { group: { app: "blog", page: "/posts" }, values: b.values },
    ]);
  }
  if (panel.id === "visitors") return sql(["visitors"], [{ group: {}, values: [scope.projectId === "shop" ? 300 : scope.projectId === "blog" ? 50 : 350] }]);
  return undefined;
}

const cache = new Map<string, unknown>();
const once = <T,>(key: string, make: () => T): T => {
  if (!cache.has(key)) cache.set(key, make());
  return cache.get(key) as T;
};

vi.mock("@/hooks/observability-queries", () => ({
  useObservabilityOrg: () => ({ orgId: "org-1" }),
  usePanelQuery: (scope: ObsScope | null, _range: string, panel: Panel) => {
    reads.panels.push({ panel: panel.id, scope });
    const key = `${panel.id}|${panel.sql ?? ""}|${JSON.stringify(scope)}`;
    return once(key, () => ({ data: scope ? answer(panel, scope) : undefined, isLoading: false, isFetching: false, error: null, refetch: () => undefined }));
  },
  useMetricCatalog: (scope: ObsScope | null) => {
    reads.catalogs.push(scope?.projectId);
    const app = scope?.projectId ?? "";
    return once(`catalog|${app}`, () => ({
      data: { metrics: [{ name: `${app}_orders_total`, kind: "sum", unit: "", description: "", monotonic: true, temporality: "cumulative", services: [`${app}-api`], serviceCount: 1, lastSeenMs: null, group: "declared", declared: true }] },
      isLoading: false,
    }));
  },
}));

const DASHBOARD = {
  data: {
    spec: {
      sections: [{ id: "top" }],
      panels: [
        { id: "visitors", title: "Visitors", kind: "sql", signal: "", series: [], sql: "SELECT 1", section: "top" },
        { id: "trend", title: "Visitors over time", kind: "sql", signal: "", series: [], sql: "SELECT 2", display: { style: "line" }, section: "more" },
        { id: "signup-funnel", title: "Sign-up funnel", kind: "funnel", signal: "", series: [], section: "more" },
      ],
    },
  },
  error: null,
  refetch: () => undefined,
};
vi.mock("@/hooks/dashboard-queries", () => ({ useDashboard: () => DASHBOARD }));

vi.mock("../useSiteAudit", () => ({
  useAuditSites: (project: string) =>
    once(`sites|${project}`, () => ({ sites: [{ frontend: `${project}-web`, envs: [{ id: `${project}-prod`, name: "prod", preview: false }] }], loading: false })),
  useSiteAudit: (target: { envId: string; frontend: string } | null) =>
    once(`audit|${target?.frontend ?? ""}`, () => ({
      data: target
        ? {
            audit: { id: "a", release: "v1", trigger: "promotion", status: "done", seo: target.frontend === "shop-web" ? 72 : 95, a11y: 80, pagesFetched: 1, pagesRendered: 1, error: "", queuedAtMs: null, finishedAtMs: null },
            pages: [{ route: target.frontend === "shop-web" ? "/cart" : "/posts", status: 200, rendered: true, seo: target.frontend === "shop-web" ? 60 : 90, a11y: 80, head: {}, thumbnailUrl: "" }],
            findings: target.frontend === "shop-web" ? [{ category: "seo", code: "resource_missing", severity: "warn", route: "/cart", ref: "https://shop.example/old.js", evidence: {}, nodes: [], fix: "" }] : [],
            previous: null,
            inProgress: null,
            quota: null,
          }
        : undefined,
      isLoading: false,
      error: null,
    })),
}));

const { renderBlended } = await import("../../Security/__tests__/blendTestHarness");
const { AnalyticsBlendedPage, EventsBlendedPage, SiteInsightsBlendedPage } = await import("../AnalyticsBlendedPages");

afterEach(() => {
  cleanup();
  reads.panels.length = 0;
  reads.catalogs.length = 0;
});

describe("EventsBlendedPage", () => {
  it("lists every app's product events from ONE read over the group, each row tagged with its app, and their custom metrics", async () => {
    renderBlended(EventsBlendedPage, { kind: "events" }, "/forge/p/shop/events");
    const events = await screen.findByTestId("events-list");
    expect(within(within(events).getByTestId("event-row-shop-product.checkout")).getByTestId("app-tag-shop")).toBeInTheDocument();
    expect(within(within(events).getByTestId("event-row-blog-product.subscribe")).getByTestId("app-tag-blog")).toBeInTheDocument();
    const read = reads.panels.filter((r) => r.panel === "product-events-catalog-by-env" && r.scope);
    expect(new Set(read.map((r) => JSON.stringify([r.scope!.projectIds, r.scope!.envIds])))).toEqual(new Set([JSON.stringify([["blog", "shop"], ["blog-prod", "shop-prod"]])]));
    const metrics = screen.getByTestId("metrics-list");
    expect(within(metrics).getByTestId("metric-row-shop-shop_orders_total")).toBeInTheDocument();
    expect(within(metrics).getByTestId("metric-row-blog-blog_orders_total")).toBeInTheDocument();
    // Its pill says it is not deployed (Console/severalProjects.tsx ProjectFilter): no notes line repeats it.
    expect(screen.getByTestId("project-filter-draft")).toHaveAccessibleDescription("Not deployed");
    expect(screen.queryByTestId("blend-notes")).toBeNull();
    expect(reads.catalogs).not.toContain("draft");
    expect(screen.queryByText(/select one project/i)).toBeNull();
  });

  it("narrows to one app with ?only=", async () => {
    renderBlended(EventsBlendedPage, { kind: "events" }, "/forge/p/shop/events?only=blog");
    const events = await screen.findByTestId("events-list");
    expect(within(events).getByTestId("event-row-blog-product.subscribe")).toBeInTheDocument();
    expect(within(events).queryByTestId("app-tag-shop")).toBeNull();
    expect(reads.catalogs).not.toContain("shop");
  });
});

describe("AnalyticsBlendedPage", () => {
  it("draws the dashboard's panels once over the group, its headline figures per app, and says the funnel is not combined", async () => {
    renderBlended(AnalyticsBlendedPage, { kind: "analytics" }, "/forge/p/shop/analytics");
    expect(await screen.findByTestId("analytics-blend-panel-visitors")).toBeInTheDocument();
    expect(screen.getByTestId("analytics-blend-panel-trend")).toBeInTheDocument();
    expect(screen.queryByTestId("analytics-blend-panel-signup-funnel")).toBeNull();
    expect(screen.getByTestId("analytics-blend-not-combined")).toHaveTextContent("Sign-up funnel");
    const byApp = screen.getByTestId("analytics-blend-by-app");
    expect(within(within(byApp).getByTestId("analytics-blend-app-shop")).getByTestId("app-tag-shop")).toBeInTheDocument();
    expect(within(byApp).getByTestId("analytics-blend-app-blog")).toHaveTextContent("50");
    expect(within(byApp).queryByTestId("analytics-blend-app-draft")).toBeNull();
    expect(screen.getByTestId("analytics-tabs-events")).toHaveAttribute("href", "/forge/p/shop/analytics/events");
    expect(screen.queryByText(/select one project/i)).toBeNull();
  });

  it("narrows to one app with ?only=", async () => {
    renderBlended(AnalyticsBlendedPage, { kind: "analytics" }, "/forge/p/shop/analytics?only=shop");
    expect(await screen.findByTestId("analytics-blend-panel-visitors")).toBeInTheDocument();
    // One app: a row per app would repeat the headline, so there is none.
    expect(screen.queryByTestId("analytics-blend-by-app")).toBeNull();
  });
});

describe("SiteInsightsBlendedPage", () => {
  it("scores the group's speed in one read and lists every app's routes, worst first, each tagged", async () => {
    renderBlended(SiteInsightsBlendedPage, { kind: "site-insights" }, "/forge/p/shop/site-insights");
    expect(await screen.findByTestId("speed-insights-score")).toBeInTheDocument();
    const routes = screen.getAllByTestId("speed-insights-route");
    expect(routes.map((r) => r.getAttribute("data-app"))).toEqual(["shop", "blog"]);
    expect(within(routes[0]!).getByTestId("app-tag-shop")).toBeInTheDocument();
    expect(within(routes[1]!).getByTestId("app-tag-blog")).toBeInTheDocument();
    const summary = reads.panels.find((r) => r.panel === "speed-insights-summary" && r.scope);
    expect(summary?.scope?.projectIds).toEqual(["blog", "shop"]);
    // Its pill says it is not deployed (Console/severalProjects.tsx ProjectFilter): no notes line repeats it.
    expect(screen.getByTestId("project-filter-draft")).toHaveAccessibleDescription("Not deployed");
    expect(screen.queryByTestId("blend-notes")).toBeNull();
    expect(screen.queryByText(/select one project/i)).toBeNull();
  });

  it("lists each app's site audit and every audited page across apps, worst first, each tagged; ?only= narrows", async () => {
    renderBlended(SiteInsightsBlendedPage, { kind: "site-insights", view: "seo" }, "/forge/p/shop/site-insights/seo");
    const sites = await screen.findByTestId("site-audit-sites");
    expect(within(within(sites).getByTestId("site-audit-site-shop")).getByTestId("app-tag-shop")).toBeInTheDocument();
    expect(within(sites).getByTestId("site-audit-site-blog")).toHaveTextContent("95");
    const pages = within(screen.getByTestId("site-audit-pages")).getAllByRole("row").slice(1);
    expect(pages.map((row) => row.getAttribute("data-testid"))).toEqual(["site-audit-page-shop-/cart", "site-audit-page-blog-/posts"]);
    // A score taken while a file of the site did not load says so, on the site and on its page.
    expect(within(sites).getByTestId("site-audit-site-shop")).toHaveTextContent("1 script or stylesheet didn't load");
    expect(within(sites).getByTestId("site-audit-site-blog")).not.toHaveTextContent("didn't load");
    expect(pages.map((row) => within(row).queryAllByTestId("site-audit-missing-files").length)).toEqual([1, 0]);

    cleanup();
    renderBlended(SiteInsightsBlendedPage, { kind: "site-insights", view: "seo" }, "/forge/p/shop/site-insights/seo?only=blog");
    const narrowed = await screen.findByTestId("site-audit-sites");
    expect(within(narrowed).queryByTestId("site-audit-site-shop")).toBeNull();
    expect(within(narrowed).getByTestId("site-audit-site-blog")).toBeInTheDocument();
  });
});
