// Copyright (c) 2026 Reliant Labs

/**
 * The blended Runbooks page (dev-docs/design/group-console.md): every shown
 * app's pages (one ListPages per app: RunbooksService reads one project a
 * call) in one index grouped by kind, each row tagged with its app and
 * opening the page in that app; `?only=` narrows; an undeployed app is
 * named, never read.
 */

import { cleanup, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { Runbook } from "@/services/controlPlane/observability/runbooksApi";

const state = vi.hoisted(() => ({ search: {} as Record<string, unknown>, read: [] as string[], failing: false }));

vi.mock("@tanstack/react-router", async (orig) => ({
  ...(await orig<typeof import("@tanstack/react-router")>()),
  useNavigate: () => vi.fn(),
  useSearch: () => state.search,
}));
vi.mock("../../../../Layout/sidebar/shellProject", () => ({
  useShellSeveral: () => ({ mode: null, rows: [] }),
  sectionsAppOf: () => null,
  deployedAppOf: () => null,
}));
vi.mock("../../../Console/severalProjectSections", () => ({ useProjectConsoleValue: () => ({ value: null, listed: false }) }));
vi.mock("@/fixtures/scope", () => ({ AppScopeProvider: ({ children }: { children: React.ReactNode }) => <>{children}</> }));

const prod = (app: string) => ({ id: `${app}-prod`, name: "prod", preview: false, verdict: "converged", release: "v1", links: [], loading: false, unread: false });
const SUMMARIES = [
  { name: "shop", envs: [prod("shop")], previews: 0 },
  { name: "blog", envs: [prod("blog")], previews: 0 },
];
vi.mock("@/hooks/apps-queries", () => ({ useApps: () => ({ apps: SUMMARIES, loading: false }) }));
vi.mock("@/hooks/observability-queries", () => ({ useObservabilityOrg: () => ({ orgId: "org-1", isLoading: false }) }));

const page = (name: string, kind: Runbook["kind"]): Runbook => ({
  id: name,
  name,
  description: `About ${name}`,
  kind,
  binds: { alerts: [], services: [], issues: [], envs: [] },
  links: [],
  store: "hosted",
  revision: null,
  createdMs: 0,
  updatedMs: 0,
  archivedMs: 0,
  archiveNote: "",
  matched: [],
});
const PAGES: Record<string, { pages: Runbook[] }> = {
  shop: { pages: [page("alerts/error-rate", "alert"), page("services/checkout", "service")] },
  blog: { pages: [page("alerts/error-rate", "alert")] },
};

vi.mock("@/hooks/runbook-queries", () => ({
  useRunbookIndex: (scope: { projectId: string }, _filters: unknown, enabled: boolean) => {
    if (enabled) state.read.push(scope.projectId);
    if (state.failing) return { data: undefined, isLoading: false, error: new Error("unavailable"), hasNextPage: false };
    return { data: enabled ? PAGES[scope.projectId] : undefined, isLoading: false, error: null, hasNextPage: false };
  },
  useResolvedRunbooks: () => ({ data: undefined, isLoading: false, error: null }),
}));

const { RunbooksBlendedPage } = await import("../RunbooksBlendedPage");

const APPS = [
  { key: "p1", name: "Shop", app: "shop", deployed: true },
  { key: "p2", name: "Blog", app: "blog", deployed: true },
  { key: "p3", name: "Docs", app: "docs", deployed: false },
];

beforeEach(() => {
  state.search = {};
  state.read = [];
  state.failing = false;
});
afterEach(cleanup);

describe("RunbooksBlendedPage", () => {
  it("lists every app's pages in one index grouped by kind, each row tagged and opening in its app", async () => {
    render(<RunbooksBlendedPage page={{ kind: "runbooks" }} apps={APPS} mode="many" />);
    const alerts = await screen.findByTestId("runbooks-group-alert");
    expect(screen.getAllByTestId(/^runbooks-group-/).map((group) => group.getAttribute("data-testid"))).toEqual(["runbooks-group-alert", "runbooks-group-service"]);
    const shop = within(alerts).getByTestId("runbook-row-shop-alerts/error-rate");
    const blog = within(alerts).getByTestId("runbook-row-blog-alerts/error-rate");
    expect(within(shop).getByTestId("app-tag-shop")).toBeInTheDocument();
    expect(within(blog).getByTestId("app-tag-blog")).toBeInTheDocument();
    expect(within(blog).getByRole("link", { name: /Blog: alerts\/error-rate/ })).toHaveAttribute("href", "/forge/p/blog/observability/runbooks/alerts/error-rate");
    expect(within(screen.getByTestId("runbooks-group-service")).getByTestId("runbook-row-shop-services/checkout")).toBeInTheDocument();
    expect(new Set(state.read)).toEqual(new Set(["shop", "blog"]));
  });

  it("names the undeployed app on its pill and never asks to select one project", async () => {
    render(<RunbooksBlendedPage page={{ kind: "runbooks" }} apps={APPS} mode="many" />);
    // A muted pill that says so (Console/severalProjects.tsx ProjectFilter), not a notes line repeating it.
    expect(await screen.findByTestId("project-filter-docs")).toHaveAccessibleDescription("Not deployed");
    expect(screen.queryByTestId("blend-notes")).toBeNull();
    expect(screen.queryByText(/select one project/i)).toBeNull();
  });

  it("narrows to the app `?only=` names", async () => {
    state.search = { only: "shop" };
    render(<RunbooksBlendedPage page={{ kind: "runbooks" }} apps={APPS} mode="many" />);
    await screen.findByTestId("runbooks-group-alert");
    expect(screen.queryByTestId("runbook-row-blog-alerts/error-rate")).toBeNull();
    expect(screen.getByTestId("runbook-row-shop-alerts/error-rate")).toBeInTheDocument();
    // One app shown: its rows carry no app tag.
    expect(screen.queryByTestId(/^app-tag-/)).toBeNull();
    expect(new Set(state.read)).toEqual(new Set(["shop"]));
  });

  it("says every app's runbooks could not be read, never that there are none", async () => {
    state.failing = true;
    render(<RunbooksBlendedPage page={{ kind: "runbooks" }} apps={APPS} mode="many" />);
    expect(await screen.findByTestId("runbooks-blend-failed")).toHaveTextContent("Shop, Blog could not be read");
    expect(screen.queryByTestId("runbooks-blend-empty")).toBeNull();
  });
});
