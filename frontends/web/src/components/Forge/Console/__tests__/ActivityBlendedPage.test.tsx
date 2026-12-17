// Copyright (c) 2026 Reliant Labs

/**
 * The blended Activity page (dev-docs/design/group-console.md): each shown
 * app's feed (ActivityScope names one project, so one read per app) merged
 * into ONE newest-first feed, every event tagged with its app, an org-wide
 * event once; `?only=` narrows; an undeployed app is named, never read. And
 * mergeFeeds' watermark: an older event of a quiet app waits until the busy
 * app's feed has been read back past it.
 */

import { cleanup, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { ActivityEvent } from "@/services/controlPlane/observability/activityApi";

const state = vi.hoisted(() => ({ search: {} as Record<string, unknown>, scopes: [] as unknown[] }));

vi.mock("@tanstack/react-router", async (orig) => ({
  ...(await orig<typeof import("@tanstack/react-router")>()),
  useNavigate: () => vi.fn(),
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

vi.mock("@/hooks/observability-queries", () => ({
  useObservabilityOrg: () => ({ orgId: "org-1", isLoading: false }),
  useActivity: (scope: { projectId: string } | null) => {
    state.scopes.push(scope);
    return { data: scope ? FEEDS[scope.projectId] : undefined, isLoading: false, error: null, hasNextPage: false, isFetchingNextPage: false, fetchNextPage: NEXT };
  },
}));

const { ActivityBlendedPage, mergeFeeds } = await import("../ActivityBlendedPage");

const APPS = [
  { key: "p1", name: "Shop", app: "shop", deployed: true },
  { key: "p2", name: "Blog", app: "blog", deployed: true },
  { key: "p3", name: "Docs", app: "docs", deployed: false },
];

beforeEach(() => {
  state.search = {};
  state.scopes = [];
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

describe("mergeFeeds", () => {
  const feed = (events: ActivityEvent[], hasMore: boolean) => ({ events, loading: false, error: null, hasMore, fetchingMore: false, more: () => undefined });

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
