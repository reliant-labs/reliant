// Copyright (c) 2026 Reliant Labs

/**
 * The aggregate Analytics, Events & metrics and Site insights pages
 * (AnalyticsAggregatePages): each combined figure is ONE panel read over the
 * projects in scope (project_ids and the union of their prod environments),
 * with the single-project page's own panel; each project's row is a read of
 * its own; the pinned "All projects" row is the combined read, a percentile
 * never combined; funnels are left to each project's page, which the
 * subtitle says.
 */

import type { ReactNode } from "react";
import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { ObsScope, Panel, PanelResult } from "@/services/controlPlane/observability/types";

interface Read {
  scope: ObsScope | null;
  range: string;
  panel: Panel;
  options: { enabled?: boolean; dashboardId?: string };
}

const state = vi.hoisted(() => ({ reads: [] as Read[], dashboardRefs: [] as unknown[], summaries: [] as { name: string; envs: { id: string; name: string }[] }[] }));

vi.mock("uplot", async () => (await import("../../Observability/__tests__/obsMocks")).obsMocks.uplot());
vi.mock("@/components/forge-ui/link", () => ({
  default: ({ href, children, ...rest }: { href: string; children: ReactNode }) => (
    <a href={href} {...rest}>
      {children}
    </a>
  ),
}));
vi.mock("../../../Layout/shellScopeNav", () => ({ navigateWithShellScope: vi.fn() }));
vi.mock("../../../Layout/sidebar/shellProject", () => ({
  useShellLastPick: (select: (s: { set: (key: string) => void }) => unknown) => select({ set: vi.fn() }),
  useShellSeveral: () => ({ mode: null, rows: [] }),
  sectionsAppOf: () => null,
  deployedAppOf: () => null,
}));
// Shop and blog are live in prod (and blog in staging); docs is not deployed.
vi.mock("@/hooks/apps-queries", () => ({
  useApps: () => ({
    apps: state.summaries,
    loading: false,
  }),
}));
vi.mock("@/hooks/dashboard-queries", () => ({
  useDashboard: (_orgId: string | null, ref: unknown) => {
    state.dashboardRefs.push(ref);
    return { data: ref ? { spec: OVERVIEW_SPEC } : undefined, error: null, refetch: vi.fn() };
  },
}));
vi.mock("@/hooks/observability-queries", () => ({
  useObservabilityOrg: () => ({ orgId: "org-1" }),
  usePanelQuery: (scope: ObsScope | null, range: string, panel: Panel, _services: string[], _groupBy: string[] = [], options: Read["options"] = {}) => {
    state.reads.push({ scope, range, panel, options });
    return { data: scope && options.enabled !== false ? answer(scope, panel) : undefined, isLoading: false, error: null, refetch: vi.fn() };
  },
}));
// The panels' own drawing is the dashboards' (PanelBody's tests); here it says which panel it is and what it holds.
vi.mock("../../Observability/Dashboards/PanelBody", () => ({
  PanelBody: ({ panel, query }: { panel: Panel; query: { data?: PanelResult } }) => <div data-testid={`panel-body-${panel.id}`}>{query.data ? JSON.stringify(query.data.rows) : "none"}</div>,
}));

const sql = (id: string, title: string, section: string, style?: string): Panel => ({
  id,
  title,
  section,
  kind: "sql",
  signal: "",
  series: [],
  sql: `SELECT 1 AS "${title}"`,
  display: style ? { style } : undefined,
  width: 6,
});

const OVERVIEW_SPEC = {
  id: "product-overview",
  title: "Product overview",
  filters: [],
  defaultRange: "30d",
  sections: [
    { id: "glance", title: "At a glance" },
    { id: "conversion", title: "Conversion" },
  ],
  panels: [
    { ...sql("visitors", "Visitors", "glance", "kpi"), display: { style: "kpi", exact: true } },
    sql("signups", "Sign-ups", "glance", "kpi"),
    { ...sql("active-new-returning", "Active users, new and returning", "glance", "bars"), width: 18 },
    { id: "attention", title: "Needs attention", section: "glance", kind: "attention", signal: "", series: [], width: 6 },
    { ...sql("funnel", "Visit → sign-up → activation", "conversion", "funnel"), width: 12 },
    { ...sql("top-channels", "Where visitors come from", "conversion", "barlist"), width: 12 },
  ] as Panel[],
};

const BASE: Omit<PanelResult, "columns" | "rows"> = {
  kind: "sql",
  unit: "",
  series: [],
  stepSeconds: 0,
  truncated: false,
  funnelSteps: [],
  issues: [],
  sessions: [],
  seriesMeta: [],
  seriesTotal: 0,
  warnings: [],
  compiledSql: [],
} as unknown as Omit<PanelResult, "columns" | "rows">;

/** What the server would answer: the union's figures are larger than any one project's. */
function answer(scope: ObsScope, panel: Panel): PanelResult {
  const who = scope.projectId ?? "union";
  const n = { union: 1, shop: 0.6, blog: 0.4 }[who] ?? 0;
  if (panel.id === "product-events-catalog") {
    const rows =
      who === "blog"
        ? [{ group: { event: "product.post_read" }, values: [40, 12, 1_700_000_000] }]
        : who === "shop"
          ? [
              { group: { event: "product.purchase" }, values: [120, 30, 1_700_000_000] },
              { group: { event: "page_view" }, values: [999, 99, 1_700_000_000] },
            ]
          : [
              { group: { event: "product.purchase" }, values: [120, 30, 1_700_000_000] },
              { group: { event: "product.post_read" }, values: [40, 40, 1_700_000_000] },
            ];
    return { ...BASE, columns: ["events", "users", "last_seen"], rows } as PanelResult;
  }
  if (panel.id === "speed-insights-summary") {
    const vitals = { lcp: 1800, inp: 90, cls: 0.02, fcp: 1000, ttfb: 300 };
    const columns: string[] = [];
    const values: number[] = [];
    for (const [vital, value] of Object.entries(vitals)) {
      columns.push(vital, `${vital}_good`, `${vital}_ni`, `${vital}_poor`);
      values.push(value * (who === "blog" ? 2 : 1), 90, 5, 5);
    }
    columns.push("views");
    values.push(Math.round(5000 * n));
    return { ...BASE, columns, rows: [{ group: { scope: "all" }, values }] } as PanelResult;
  }
  return { ...BASE, columns: [panel.title], rows: [{ group: {}, values: [Math.round(12_340 * n)] }] } as PanelResult;
}

const { AnalyticsAggregatePage, EventsAggregatePage, SiteInsightsAggregatePage } = await import("../AnalyticsAggregatePages");

const APPS = [
  { key: "p1", name: "Shop", app: "shop", deployed: true },
  { key: "p2", name: "Blog", app: "blog", deployed: true },
  { key: "p3", name: "Docs", app: "docs", deployed: false },
];

const readsOf = (id: string) => state.reads.filter((read) => read.panel.id === id && read.scope);

beforeEach(() => {
  state.reads = [];
  state.dashboardRefs = [];
  state.summaries = [
    { name: "shop", envs: [{ id: "shop-prod", name: "prod" }] },
    { name: "blog", envs: [{ id: "blog-staging", name: "staging" }, { id: "blog-prod", name: "prod" }] },
  ];
});
afterEach(cleanup);

describe("Analytics across several projects", () => {
  it("reads the first environment when a deployed project has no prod", () => {
    state.summaries[1]!.envs = [{ id: "blog-staging", name: "staging" }];
    render(<AnalyticsAggregatePage page={{ kind: "analytics" }} apps={APPS} mode="many" />);
    expect(readsOf("visitors").find((read) => read.scope!.projectId === "blog")!.scope!.envIds).toEqual(["blog-staging"]);
    expect(readsOf("visitors").find((read) => !read.scope!.projectId)!.scope!.envIds).toEqual(["blog-staging", "shop-prod"]);
  });

  it.each(["missing", "empty"])("does not classify a %s summary as readable and recovers when it arrives", async (kind) => {
    const blog = state.summaries.pop()!;
    if (kind === "empty") state.summaries.push({ ...blog, envs: [] });
    const page = <AnalyticsAggregatePage page={{ kind: "analytics" }} apps={APPS} mode="many" />;
    const view = render(page);
    // Folded with the projects that have nothing to read, until its environment is known.
    expect(screen.queryByTestId("analytics-aggregate-row-p2")).toBeNull();
    await userEvent.click(screen.getByTestId("aggregate-idle-toggle"));
    expect(within(screen.getByTestId("analytics-aggregate-row-p2")).getByText("No data yet")).toBeInTheDocument();
    expect(readsOf("visitors").some((read) => read.scope!.projectId === "blog")).toBe(false);
    state.summaries = [...state.summaries.filter((summary) => summary.name !== "blog"), blog];
    view.rerender(<AnalyticsAggregatePage page={{ kind: "analytics" }} apps={APPS} mode="many" />);
    expect(screen.getByTestId("analytics-aggregate-figure-blog-visitors")).toBeInTheDocument();
    expect(readsOf("visitors").some((read) => read.scope!.projectId === "blog")).toBe(true);
  });

  it("reads each combined panel once over the projects in scope, with the built-in dashboard's own panels", () => {
    render(<AnalyticsAggregatePage page={{ kind: "analytics" }} apps={APPS} mode="many" />);
    // The standard built-in's spec, read for the first deployed project.
    expect(state.dashboardRefs.at(-1)).toEqual({ kind: "builtin", projectId: "blog", key: "product-overview" });

    const combined = readsOf("visitors").filter((read) => !read.scope!.projectId);
    expect(combined.length).toBeGreaterThan(0);
    expect(combined[0]!.scope).toEqual({ orgId: "org-1", projectIds: ["blog", "shop"], envIds: ["blog-prod", "shop-prod"], filters: [] });
    expect(combined[0]!.range).toBe("30d");
    expect(combined[0]!.options.dashboardId).toBe("product-overview");
    // The combined read is the pinned All projects row, in the figure's own column.
    expect(within(screen.getByTestId("aggregate-total")).getByTestId("analytics-aggregate-total-visitors")).toHaveTextContent("12,340");
    // A chart is combined too.
    expect(within(screen.getByTestId("analytics-aggregate-panels")).getByTestId("panel-body-top-channels")).toBeInTheDocument();
  });

  it("gives each project its own read of the headline figures", () => {
    render(<AnalyticsAggregatePage page={{ kind: "analytics" }} apps={APPS} mode="many" />);
    const shop = readsOf("visitors").find((read) => read.scope!.projectId === "shop")!;
    expect(shop.scope).toEqual({ orgId: "org-1", projectId: "shop", envIds: ["shop-prod"], filters: [] });
    // Formatted as the panel draws it: exact counts in full.
    expect(screen.getByTestId("analytics-aggregate-figure-shop-visitors")).toHaveTextContent("7,404");
    expect(screen.getByTestId("analytics-aggregate-figure-blog-signups")).toHaveTextContent("4.9k");
    const breakdown = screen.getByTestId("analytics-aggregate-headline");
    expect(within(breakdown).getByRole("columnheader", { name: "Visitors" })).toBeInTheDocument();
    // The undeployed project reads nothing: it is folded.
    expect(screen.queryByTestId("analytics-aggregate-row-p3")).toBeNull();
    expect(screen.getByTestId("aggregate-idle-toggle")).toHaveTextContent("1 project not deployed");
    expect(readsOf("visitors").some((read) => read.scope!.projectId === "docs")).toBe(false);
  });

  it("leaves funnels and what needs a project's attention to each project, and says so", () => {
    render(<AnalyticsAggregatePage page={{ kind: "analytics" }} apps={APPS} mode="all" />);
    expect(screen.queryByTestId("panel-body-funnel")).toBeNull();
    expect(screen.queryByTestId("panel-body-attention")).toBeNull();
    expect(readsOf("funnel")).toEqual([]);
    expect(screen.getByTestId("analytics-aggregate-not-combined")).toHaveTextContent("Not combined across projects: Needs attention, Visit → sign-up → activation.");
    expect(screen.queryByTestId("drill-down-hint")).toBeNull();
    expect(screen.getByTestId("aggregate-more")).toHaveTextContent("One project's page also shows its funnels.");
    // Every project: no project_ids, the environments alone narrow it.
    expect(readsOf("visitors").find((read) => !read.scope!.projectId)!.scope).toEqual({ orgId: "org-1", envIds: ["blog-prod", "shop-prod"], filters: [] });
  });

  it("keeps the tabs, each a console link the shell's several rides along with", () => {
    render(<AnalyticsAggregatePage page={{ kind: "analytics", tab: "users" }} apps={APPS} mode="many" />);
    expect(screen.getByTestId("analytics-aggregate-tab-users")).toHaveAttribute("aria-current", "page");
    expect(screen.getByTestId("analytics-aggregate-tab-acquisition")).toHaveAttribute("href", "/forge/p/shop/analytics/acquisition");
    expect(state.dashboardRefs.at(-1)).toEqual({ kind: "builtin", projectId: "blog", key: "users" });
  });
});

describe("Events across several projects", () => {
  it("lists the product events of every project in one read, and each project's own", () => {
    render(<AnalyticsAggregatePage page={{ kind: "analytics", tab: "events" }} apps={APPS} mode="many" />);
    const list = screen.getByTestId("events-aggregate-list");
    expect(within(list).getByTestId("events-aggregate-event-product.purchase")).toHaveTextContent("120");
    expect(within(list).getByTestId("events-aggregate-event-product.post_read")).toHaveTextContent("40");
    // The pinned row: the combined read's events (a sum of its disjoint per-event counts) and kinds.
    const total = screen.getByTestId("aggregate-total");
    expect(within(total).getByTestId("events-aggregate-total-events")).toHaveTextContent("160");
    expect(within(total).getAllByRole("cell")[1]).toHaveTextContent("2");
    // Per project, the same panel: only `product.` events count.
    expect(screen.getByTestId("events-aggregate-count-shop")).toHaveTextContent("120");
    expect(screen.getByTestId("events-aggregate-count-blog")).toHaveTextContent("40");
    expect(screen.getByTestId("aggregate-more")).toHaveTextContent("One project's page also shows its custom metrics.");
  });

  it("is the Events & metrics page too", () => {
    render(<EventsAggregatePage page={{ kind: "events" }} apps={APPS} mode="many" />);
    expect(screen.getByRole("heading", { level: 1, name: "Events & metrics" })).toBeInTheDocument();
    expect(screen.getByTestId("events-aggregate-row-p1")).toHaveAttribute("href", "/forge/p/shop/events");
  });
});

describe("Site insights across several projects", () => {
  it("scores the union's web vitals in one read over every project's namespace, then each project's", () => {
    render(<SiteInsightsAggregatePage page={{ kind: "site-insights" }} apps={APPS} mode="many" />);
    const combined = readsOf("speed-insights-summary").find((read) => !read.scope!.projectId)!;
    expect(combined.panel.sql).toContain("ResourceAttributes['service.namespace'] IN ('blog', 'shop')");
    expect(combined.panel.sql).toContain("has({env_ids:Array(String)}, ResourceAttributes['reliant.env.id'])");
    // The pinned row: page loads from that one read; a web vital is each site's P75, never combined.
    const total = screen.getByTestId("aggregate-total");
    expect(within(total).getByTestId("speed-aggregate-total-views")).toHaveTextContent("5k");
    expect(within(total).queryByText("1.80 s")).toBeNull();
    expect(within(total).getAllByText("not combined")).toHaveLength(4);
    // Each project reads the Speed view's own summary: its namespace alone.
    const blog = readsOf("speed-insights-summary").find((read) => read.scope!.projectId === "blog")!;
    expect(blog.panel.sql).toContain("ResourceAttributes['service.namespace'] = 'blog'");
    expect(screen.getByTestId("speed-aggregate-score-blog")).not.toHaveTextContent("—");
    expect(screen.getByTestId("speed-aggregate-row-p1")).toHaveAttribute("href", "/forge/p/shop/site-insights");
  });

  it("opens the Speed view from the legacy page, and says the audits are one site's", () => {
    render(<SiteInsightsAggregatePage page={{ kind: "speed-insights" }} apps={APPS} mode="many" />);
    expect(screen.getByTestId("speed-aggregate-row-p2")).toHaveAttribute("href", "/forge/p/blog/site-insights");
    cleanup();
    render(<SiteInsightsAggregatePage page={{ kind: "site-insights", view: "seo" }} apps={APPS} mode="many" />);
    expect(screen.getByTestId("site-insights-aggregate-audits")).toHaveTextContent("SEO and accessibility are audits of one site");
  });
});
