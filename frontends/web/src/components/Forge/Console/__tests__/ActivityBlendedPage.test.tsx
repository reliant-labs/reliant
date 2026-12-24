// Copyright (c) 2026 Reliant Labs

/**
 * The blended Activity page (dev-docs/design/group-console.md): each shown
 * app's feed (ActivityScope names one project, so one read per app) merged
 * into ONE newest-first feed, every event tagged with its app, an org-wide
 * event once; `?only=` narrows; an undeployed app is named, never read. And
 * mergeFeeds' watermark: an older event of a quiet app waits until the busy
 * app's feed has been read back past it.
 */

import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { ActivityEvent } from "@/services/controlPlane/observability/activityApi";

import { ProjectMarkScope } from "../../../Layout/ProjectMark";

const state = vi.hoisted(() => ({
  search: {} as Record<string, unknown>,
  scopes: [] as unknown[],
  filters: [] as unknown[],
  facetFilters: [] as unknown[],
  navigate: [] as { search: (prev: Record<string, unknown>) => Record<string, unknown> }[],
  /** What ListActivityFacets answers: nothing yet (the loaded rows fill the pickers), counts, or an older control plane's Unimplemented. */
  facets: { data: undefined, error: null } as { data: unknown; error: unknown },
}));

vi.mock("@tanstack/react-router", async (orig) => ({
  ...(await orig<typeof import("@tanstack/react-router")>()),
  useNavigate: () => (opts: { search: (prev: Record<string, unknown>) => Record<string, unknown> }) => void state.navigate.push(opts),
  useSearch: () => state.search,
}));
vi.mock("../../../Layout/sidebar/shellProject", () => ({
  useShellSeveral: () => ({ mode: null, rows: [] }),
  sectionsAppOf: () => null,
  deployedAppOf: () => null,
}));
vi.mock("../severalProjectSections", () => ({ useProjectConsoleValue: () => ({ value: null, listed: false }) }));
vi.mock("@/fixtures/scope", () => ({ AppScopeProvider: ({ children }: { children: React.ReactNode }) => <>{children}</> }));

const prod = (app: string) => ({ id: `${app}-prod`, name: "prod", preview: false, verdict: "converged", release: "v1", links: [], loading: false, unread: false });
const SUMMARIES = [
  { name: "shop", envs: [prod("shop")], previews: 0 },
  { name: "blog", envs: [prod("blog")], previews: 0 },
];
vi.mock("@/hooks/apps-queries", () => ({ useApps: () => ({ apps: SUMMARIES, loading: false }) }));

const event = (id: string, project: string, atMs: number, verb = "promote"): ActivityEvent => ({
  id,
  atMs,
  actor: { id: "u1", name: "Ada", kind: "user" },
  verb,
  target: { kind: "release", id: id, label: `v-${id}` },
  env: { id: `${project}-prod`, name: "prod" },
  project,
  via: "cli",
  detail: {},
});
const NOW = Date.now();
const ORG_WIDE = event("org-1", "", NOW - 30_000, "create_token");
const FEEDS: Record<string, { pages: { events: ActivityEvent[] }[] }> = {
  shop: { pages: [{ events: [event("s1", "shop", NOW - 10_000), ORG_WIDE, event("s2", "shop", NOW - 90_000)] }] },
  blog: { pages: [{ events: [event("b1", "blog", NOW - 20_000), ORG_WIDE] }] },
};
const NEXT = vi.fn();
// One object, as a query's data is: a new one each render would re-publish every probe forever.
const NO_EVENTS = { pages: [{ events: [] as ActivityEvent[] }] };

vi.mock("@/hooks/observability-queries", () => ({
  useObservabilityOrg: () => ({ orgId: "org-1", isLoading: false }),
  isActivitySearchUnsupported: (error: unknown) => error === UNIMPLEMENTED,
  useActivityFacets: (scope: unknown, filters: unknown) => {
    if (scope) state.facetFilters.push(filters);
    return state.facets;
  },
  useActivity: (scope: { projectId: string } | null, filters: { verb?: string } = {}) => {
    state.scopes.push(scope);
    state.filters.push(filters);
    // A filter the fixture feeds do not hold matches nothing.
    const feed = scope ? FEEDS[scope.projectId] : undefined;
    return { data: feed && filters.verb === "rotate" ? NO_EVENTS : feed, isLoading: false, error: null, hasNextPage: false, isFetchingNextPage: false, fetchNextPage: NEXT };
  },
}));

const UNIMPLEMENTED = new Error("unimplemented");

const { ActivityBlendedPage, FOLD_WINDOW_MS, foldEvents, mergeFeeds } = await import("../ActivityBlendedPage");

const APPS = [
  { key: "p1", name: "Shop", app: "shop", deployed: true },
  { key: "p2", name: "Blog", app: "blog", deployed: true },
  { key: "p3", name: "Docs", app: "docs", deployed: false },
];

beforeEach(() => {
  state.search = {};
  state.scopes = [];
  state.filters = [];
  state.facetFilters = [];
  state.navigate = [];
  state.facets = { data: undefined, error: null };
});
afterEach(cleanup);

const idsOf = () =>
  within(screen.getByTestId("activity-blend-feed"))
    .getAllByRole("listitem")
    .map((item) => item.getAttribute("data-testid"));

describe("ActivityBlendedPage", () => {
  it("merges every app's feed into one, newest first, each event tagged and an org-wide event once", async () => {
    render(<ActivityBlendedPage page={{ kind: "activity" }} apps={APPS} mode="many" />);
    await screen.findByTestId("activity-blend-feed");
    expect(idsOf()).toEqual(["activity-s1", "activity-b1", "activity-org-1", "activity-s2"]);
    expect(within(screen.getByTestId("activity-s1")).getByTestId("app-tag-shop")).toHaveAttribute("href", "/forge/p/shop/activity");
    expect(within(screen.getByTestId("activity-b1")).getByTestId("app-tag-blog")).toBeInTheDocument();
    expect(within(screen.getByTestId("activity-org-1")).getByTestId("activity-blend-org")).toHaveTextContent("Organization");
    // One read per shown app, each in its own prod; the undeployed app is never read.
    const read = state.scopes.filter(Boolean) as { projectId: string; envIds: string[] }[];
    expect(new Set(read.map((scope) => scope.projectId))).toEqual(new Set(["shop", "blog"]));
    expect(read.find((scope) => scope.projectId === "shop")!.envIds).toEqual(["shop-prod"]);
  });

  it("names the undeployed app on its pill and never asks to select one project", async () => {
    render(<ActivityBlendedPage page={{ kind: "activity" }} apps={APPS} mode="many" />);
    // A muted pill that says so (Console/severalProjects.tsx ProjectFilter), not a notes line repeating it.
    expect(await screen.findByTestId("project-filter-docs")).toHaveAccessibleDescription("Not deployed");
    expect(screen.queryByTestId("blend-notes")).toBeNull();
    expect(screen.queryByText(/select one project/i)).toBeNull();
  });

  it("narrows to the app `?only=` names", async () => {
    state.search = { only: "blog" };
    render(<ActivityBlendedPage page={{ kind: "activity" }} apps={APPS} mode="many" />);
    await screen.findByTestId("activity-blend-feed");
    expect(idsOf()).toEqual(["activity-b1", "activity-org-1"]);
    // One app shown: its events carry no app tag; the organization's still say whose they are.
    expect(screen.queryByTestId(/^app-tag-/)).toBeNull();
    expect(screen.getByTestId("activity-blend-org")).toBeInTheDocument();
    expect(state.scopes.filter(Boolean).every((scope) => (scope as { projectId: string }).projectId === "blog")).toBe(true);
  });
});

describe("ActivityBlendedPage's filters", () => {
  it("sends the URL's filters with every app's read", async () => {
    state.search = { projects: "shop,blog", verb: "promote", via: "cli", period: "7d", range: "1h" };
    render(<ActivityBlendedPage page={{ kind: "activity" }} apps={APPS} mode="many" />);
    await screen.findByTestId("activity-blend-feed");
    const sent = state.filters.filter((_, i) => state.scopes[i]) as Record<string, unknown>[];
    expect(sent.length).toBeGreaterThan(0);
    // The console's `range` (telemetry's window) is not the audit log's time filter.
    for (const filters of sent) expect(filters).toEqual({ verb: "promote", verbs: ["promote"], via: "cli", window: { lastMs: 7 * 86_400_000 } });
    expect(screen.getByTestId("activity-filters-verb")).toHaveTextContent("Action: Promoted");
    expect(screen.getByTestId("activity-filters-clear")).toHaveTextContent("· 3");
  });

  it("sends the search and several actions with every app's read, and counts each picker without its own filter", async () => {
    state.facets = { data: { actors: [], verbs: [], targetKinds: [], vias: [], truncated: false }, error: null };
    state.search = { q: "refund", verb: ["promote", "rollback"] };
    render(<ActivityBlendedPage page={{ kind: "activity" }} apps={APPS} mode="many" />);
    await screen.findByTestId("activity-blend-feed");
    const sent = state.filters.filter((_, i) => state.scopes[i]) as Record<string, unknown>[];
    for (const filters of sent) expect(filters).toEqual({ query: "refund", verbs: ["promote", "rollback"] });
    // The Action picker's counts are over the search without the actions; the others' keep them.
    expect(state.facetFilters).toContainEqual({ query: "refund" });
    expect(state.facetFilters).toContainEqual({ query: "refund", verbs: ["promote", "rollback"] });
    expect(screen.getByTestId("activity-filters-verb")).toHaveTextContent("Action: Promoted+1");
    expect(screen.getByTestId("activity-filters-q")).toHaveValue("refund");
  });

  it("merges every app's facets by value, uncounted (each app's counts the org-wide events again)", async () => {
    state.facets = {
      data: { actors: [{ id: "u9", name: "Grace", kind: "user", count: 4 }], verbs: [{ value: "rotate", count: 3 }], targetKinds: [], vias: [{ value: "api", count: 2 }], truncated: false },
      error: null,
    };
    render(<ActivityBlendedPage page={{ kind: "activity" }} apps={APPS} mode="many" />);
    await screen.findByTestId("activity-blend-feed");
    fireEvent.click(screen.getByTestId("activity-filters-verb"));
    const menu = await screen.findByRole("menu", { name: "Action" });
    expect(within(menu).getAllByRole("menuitemcheckbox").map((item) => item.textContent)).toEqual(["Rotated"]);
  });

  it("on a control plane from before search: no search box, one action at a time, and says what it did not apply", async () => {
    state.facets = { data: undefined, error: UNIMPLEMENTED };
    state.search = { q: "refund", verb: ["promote", "rollback"], via: "cli" };
    render(<ActivityBlendedPage page={{ kind: "activity" }} apps={APPS} mode="many" />);
    await screen.findByTestId("activity-blend-dropped");
    expect(screen.getByTestId("activity-blend-dropped")).toHaveTextContent("can't filter by search or several actions");
    expect(screen.queryByTestId("activity-filters-q")).toBeNull();
    // The last reads send only what that control plane applies, so nothing unsearched is shown as matching.
    const sent = state.filters.filter((_, i) => state.scopes[i]) as Record<string, unknown>[];
    expect(sent.at(-1)).toEqual({ via: "cli" });
    // The pickers are the loaded rows'.
    fireEvent.click(screen.getByTestId("activity-filters-verb"));
    const menu = await screen.findByRole("menu", { name: "Action" });
    expect(within(menu).getAllByRole("menuitemradio").map((item) => item.textContent)).toEqual(["Any action", "Create token", "Promoted"]);
  });

  it("says nothing matches, not that nothing happened, when filtered to nothing", async () => {
    state.search = { verb: "rotate" };
    render(<ActivityBlendedPage page={{ kind: "activity" }} apps={APPS} mode="many" />);
    expect(await screen.findByTestId("activity-blend-empty")).toHaveTextContent("No events match these filters in these apps.");
  });

  it("filters by a row's actor, action or object on a click, keeping the console's keys", async () => {
    state.search = { projects: "shop,blog", env: "prod" };
    render(<ActivityBlendedPage page={{ kind: "activity" }} apps={APPS} mode="many" />);
    const row = within(await screen.findByTestId("activity-s1"));
    row.getByTestId("activity-filter-target").click();
    row.getByTestId("activity-filter-actor").click();
    expect(state.navigate.map((nav) => nav.search({ projects: "shop,blog", env: "prod" }))).toEqual([
      { projects: "shop,blog", env: "prod", kind: "release", target: "s1" },
      { projects: "shop,blog", env: "prod", actor: "u1" },
    ]);
  });
});

describe("ActivityBlendedPage's rows", () => {
  it("has no in-page heading: the h1 is the heading and the sentence is in the header", async () => {
    render(<ActivityBlendedPage page={{ kind: "activity" }} apps={APPS} mode="many" />);
    await screen.findByTestId("activity-blend-feed");
    expect(screen.getAllByRole("heading").map((heading) => heading.textContent)).toEqual(["Activity"]);
    expect(within(screen.getByTestId("blend-header")).getByTestId("activity-blend-about")).toHaveTextContent("Who did what, and through what");
  });

  it("puts every row's app in one column before the sentence, the org's too", async () => {
    render(<ActivityBlendedPage page={{ kind: "activity" }} apps={APPS} mode="many" />);
    await screen.findByTestId("activity-blend-feed");
    for (const id of ["s1", "b1", "org-1", "s2"]) {
      const row = screen.getByTestId(`activity-${id}`);
      const mark = within(row).getByTestId("activity-mark");
      // The column comes right after the icon, before the sentence.
      expect(row.children[1]).toBe(mark);
    }
    expect(within(screen.getByTestId("activity-org-1")).getByTestId("activity-mark")).toContainElement(screen.getByTestId("activity-blend-org"));
  });

  it("has no app column with one app shown", async () => {
    state.search = { only: "blog" };
    render(<ActivityBlendedPage page={{ kind: "activity" }} apps={APPS} mode="many" />);
    await screen.findByTestId("activity-blend-feed");
    expect(screen.queryByTestId("activity-mark")).toBeNull();
  });
});

describe("foldEvents", () => {
  const [shop, blog, docs] = APPS;
  const same = (id: string, project: string, atMs: number) => ({ ...event(id, project, atMs), target: { kind: "release", id, label: "v1.8.3" } });
  const of = (entries: { event: ActivityEvent; app: (typeof APPS)[number] | null }[]) => foldEvents(entries).map(({ first, also }) => [first.event.id, ...also.map((other) => other.event.id)]);

  it("folds the same event in several apps within two minutes into one row, at the newest's place", () => {
    expect(
      of([
        { event: same("s1", "shop", 200_000), app: shop! },
        { event: event("x", "shop", 190_000, "rotate"), app: shop! },
        { event: same("b1", "blog", 150_000), app: blog! },
        { event: same("d1", "docs", 90_000), app: docs! },
      ]),
    ).toEqual([["s1", "b1", "d1"], ["x"]]);
  });

  it("never folds two events of one app, an event past the window, another actor's, or the organization's", () => {
    const org = event("o1", "", 199_000, "create_token");
    expect(
      of([
        { event: same("s1", "shop", 200_000), app: shop! },
        { event: org, app: null },
        { event: { ...org, id: "o2" }, app: null },
        { event: same("s2", "shop", 199_000), app: shop! },
        { event: { ...same("b1", "blog", 198_000), actor: { id: "u2", name: "Grace", kind: "user" } }, app: blog! },
        { event: same("d1", "docs", 199_000 - FOLD_WINDOW_MS - 1), app: docs! },
      ]),
    ).toEqual([["s1"], ["o1"], ["o2"], ["s2"], ["b1"], ["d1"]]);
  });
});

describe("a folded row", () => {
  const T = NOW - 30_000;
  const same = (id: string, project: string, atMs: number, database: string): ActivityEvent => ({
    ...event(id, project, atMs, "query_database"),
    target: { kind: "database", id: database, label: "prod DB" },
    detail: { database, reason: "checking refunds", row_count: "41" },
  });
  const FOLDED: Record<string, { pages: { events: ActivityEvent[] }[] }> = {
    shop: { pages: [{ events: [same("s1", "shop", T, "shop")] }] },
    blog: { pages: [{ events: [same("b1", "blog", T - 60_000, "blog")] }] },
  };
  let saved: typeof FEEDS;
  beforeEach(() => {
    saved = { ...FEEDS };
    Object.assign(FEEDS, FOLDED);
  });
  afterEach(() => Object.assign(FEEDS, saved));

  it.each([false, true])("wraps all 12 apps' marks within the column, with a separate count (colliding initials: %s)", async (colliding) => {
    const apps = Array.from({ length: 12 }, (_, i) => ({
      key: `max-${i}`,
      app: `max-${i}`,
      name: colliding ? `App ${i}` : `${String.fromCharCode(65 + i)} service`,
      deployed: true,
    }));
    const summaries = [...SUMMARIES];
    try {
      SUMMARIES.splice(0, SUMMARIES.length, ...apps.map((app) => ({ name: app.app, envs: [prod(app.app)], previews: 0 })));
      for (const [i, app] of apps.entries()) {
        FEEDS[app.app] = { pages: [{ events: [same(app.app, app.app, T - i * 1000, app.app)] }] };
      }
      render(
        <ProjectMarkScope projects={apps}>
          <ActivityBlendedPage page={{ kind: "activity" }} apps={apps} mode="many" />
        </ProjectMarkScope>,
      );
      const row = within(await screen.findByTestId("activity-max-0"));
      const column = row.getByTestId("activity-mark");
      const folded = row.getByTestId("activity-blend-apps");
      expect(column).toContainElement(folded);
      expect(column).toHaveClass("min-h-5", "w-36");
      expect(column).not.toHaveClass("h-5");
      expect(folded).toHaveAccessibleName(apps.map((app) => app.name).join(", "));
      expect(folded).toHaveAttribute("title", apps.map((app) => app.name).join(", "));
      expect(within(folded).getAllByTestId("project-mark")).toHaveLength(12);
      expect(within(folded).getAllByTestId("project-mark").every((mark) => mark.textContent?.length === (colliding ? 2 : 1))).toBe(true);
      // jsdom has no geometry: enforce the layout constraints that keep the
      // marks inside the fixed column and the count out of their flex line.
      expect(folded).toHaveClass("w-full", "min-w-0", "flex-col");
      expect(folded.firstElementChild).toHaveClass("max-w-full", "flex-wrap");
      expect(within(folded).getByText("12 apps")).toHaveClass("shrink-0");
    } finally {
      cleanup();
      SUMMARIES.splice(0, SUMMARIES.length, ...summaries);
      for (const app of apps) delete FEEDS[app.app];
    }
  });

  it("is one row with both apps' marks, the facts they share, and click-to-filter that keeps them both", async () => {
    render(<ActivityBlendedPage page={{ kind: "activity" }} apps={APPS} mode="many" />);
    await screen.findByTestId("activity-blend-feed");
    expect(idsOf()).toEqual(["activity-s1"]);
    const row = within(screen.getByTestId("activity-s1"));
    expect(row.getByTestId("activity-blend-apps")).toHaveAccessibleName("Shop, Blog");
    expect(row.getAllByTestId("project-mark")).toHaveLength(2);
    expect(row.getByTestId("activity-blend-apps")).toHaveTextContent("2 apps");
    // Each app's database is its own: only what they share is shown.
    expect(row.getByTestId("activity-facts")).toHaveTextContent(/^41 rows$/);
    row.getByTestId("activity-filter-target").click();
    row.getByTestId("activity-filter-actor").click();
    row.getByTestId("activity-filter-verb").click();
    expect(state.navigate.map((nav) => nav.search({}))).toEqual([{ kind: "database" }, { actor: "u1" }, { verb: "query_database" }]);
  });
});

describe("mergeFeeds", () => {
  const facets = { answers: { actor: undefined, verb: undefined, kind: undefined, via: undefined }, support: "pending" as const };
  const feed = (events: ActivityEvent[], hasMore: boolean) => ({ events, loading: false, error: null, hasMore, fetchingMore: false, more: () => undefined, facets });

  it("holds an event older than a feed that has more back until that feed reaches it", () => {
    const apps = APPS.slice(0, 2);
    const busy = feed([event("s1", "shop", 1000), event("s2", "shop", 900)], true);
    const quiet = feed([event("b1", "blog", 950), event("b2", "blog", 100)], false);
    const merged = mergeFeeds(apps, new Map([["shop", busy], ["blog", quiet]]));
    expect(merged.events.map((entry) => entry.event.id)).toEqual(["s1", "b1", "s2"]);
    expect(merged.held).toBe(1);
    expect(merged.events[1]!.app?.app).toBe("blog");
  });
});
