// Copyright (c) 2026 Reliant Labs

/**
 * The blended Releases page (dev-docs/design/group-console.md) over two
 * deployed apps and one that is not: the group's DORA figures from ONE read
 * naming the apps, a link to the Environments page's one "what's live where"
 * matrix, and ONE newest-first release list from ONE ListReleases.projects
 * read, in the one-app list's columns plus each row's app, live where its own
 * app runs it. `?only=` narrows it to one app, whose own row of what is live
 * where it then draws.
 */

import { cleanup, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { ReleaseRecord } from "@/services/forge/releases";

const state = vi.hoisted(() => ({
  search: {} as Record<string, unknown>,
  dora: [] as unknown[],
  across: [] as string[][],
  incomplete: false,
}));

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
vi.mock("../../Console/severalProjectSections", () => ({ useProjectConsoleValue: () => ({ value: null, listed: false }) }));
vi.mock("@/fixtures/scope", () => ({ AppScopeProvider: ({ children }: { children: React.ReactNode }) => <>{children}</> }));
// The Tests column answers for the newest release; each cell is its own app's release.
vi.mock("../../Tests/surfaces/ReleaseTestsColumn", () => ({
  useReleaseTestsColumn: () => ({ key: "tests", header: "Tests", render: () => null }),
  ReleaseTestsMark: ({ project, version }: { project: string; version: string }) => <span data-testid={`tests-mark-${project}-${version}`} />,
}));

const env = (app: string, release: string) => ({
  id: `${app}-prod`,
  name: "prod",
  preview: false,
  verdict: "converged",
  release,
  deployedAt: "2026-12-14T10:00:00Z",
  links: [],
  loading: false,
  unread: false,
});
const SUMMARIES = [
  { name: "shop", envs: [env("shop", "v2.0.0")], previews: 0, lastDeployedAt: "2026-12-14T10:00:00Z" },
  { name: "blog", envs: [env("blog", "v1.0.0")], previews: 0, lastDeployedAt: "2026-12-13T10:00:00Z" },
];
vi.mock("@/hooks/apps-queries", () => ({ useApps: () => ({ apps: SUMMARIES, loading: false }) }));

const release = (project: string, version: string, createdAt: string, subject: string): ReleaseRecord => ({
  id: `r-${project}-${version}`,
  version,
  project,
  gitCommit: "abc1234",
  gitTag: "",
  dirty: false,
  createdAt,
  createdByUserId: "",
  subject,
  author: "Ada",
  branch: "main",
  repo: "",
  forgeVersion: "",
  run: null,
  artifacts: [],
  commits: null,
});
const RELEASES: Record<string, ReleaseRecord[]> = {
  shop: [release("shop", "v2.0.0", "2026-12-14T09:00:00Z", "Shop checkout"), release("shop", "v1.9.0", "2026-12-12T09:00:00Z", "Shop cart")],
  blog: [release("blog", "v1.0.0", "2026-12-13T09:00:00Z", "Blog posts")],
};
const MERGED = [...RELEASES.shop!, ...RELEASES.blog!].sort((a, b) => (b.createdAt ?? "").localeCompare(a.createdAt ?? ""));
const EMPTY: never[] = [];

vi.mock("@/hooks/release-queries", () => ({
  useProjectReleases: (project: string) => ({ data: RELEASES[project], isLoading: false, error: null }),
  useEnvPromotions: (ids: readonly string[]) => new Map(ids.map((id) => [id, { data: EMPTY, isLoading: false, error: null }])),
  useReleasesAcross: (projects: readonly string[]) => {
    state.across.push([...projects]);
    const keep = new Set(projects);
    return { data: { pages: [{ releases: MERGED.filter((r) => keep.has(r.project)), next: "", incomplete: state.incomplete }] }, hasNextPage: false, error: null };
  },
}));
vi.mock("@/hooks/observability-queries", () => ({
  useObservabilityOrg: () => ({ orgId: "org-1", isLoading: false }),
  useReleases: () => ({ data: undefined }),
  useDoraMetrics: (scope: unknown) => {
    state.dora.push(scope);
    return { data: undefined, isLoading: false, error: null };
  },
}));

const { ReleasesBlendedPage } = await import("../ReleasesBlendedPage");

const APPS = [
  { key: "p1", name: "Shop", app: "shop", deployed: true },
  { key: "p2", name: "Blog", app: "blog", deployed: true },
  { key: "p3", name: "Docs", app: "docs", deployed: false },
];

beforeEach(() => {
  state.search = {};
  state.dora = [];
  state.across = [];
  state.incomplete = false;
});
afterEach(cleanup);

const rowsOf = () => within(screen.getByTestId("releases-blend-table")).getAllByTestId(/^release-blend-row-/);

describe("ReleasesBlendedPage", () => {
  it("lists every app's releases in one newest-first list, each tagged and live where its app runs it", async () => {
    state.search = { every: true };
    render(<ReleasesBlendedPage page={{ kind: "releases" }} apps={APPS} mode="many" />);
    await screen.findByTestId("releases-blend-table");
    expect(rowsOf().map((row) => row.getAttribute("data-testid"))).toEqual([
      "release-blend-row-shop/r-shop-v2.0.0",
      "release-blend-row-blog/r-blog-v1.0.0",
      "release-blend-row-shop/r-shop-v1.9.0",
    ]);
    // The one-app list's columns, the app right after the version: one line per release.
    expect(within(screen.getByTestId("releases-blend-table")).getAllByRole("columnheader").map((th) => th.textContent)).toEqual([
      "Version",
      "App",
      "Commit",
      "Tests",
      "Checks",
      "Live in",
      "Author",
      "Age",
      "Actions",
    ]);
    const shop = screen.getByTestId("release-blend-row-shop/r-shop-v2.0.0");
    expect(within(shop).getByTestId("app-tag-shop")).toHaveAttribute("href", "/forge/p/shop/releases");
    expect(within(shop).getByTestId("release-live-shop/r-shop-v2.0.0")).toHaveTextContent("prod");
    // Each row's tests are its own app's release's.
    expect(within(shop).getByTestId("tests-mark-shop-v2.0.0")).toBeInTheDocument();
    expect(within(screen.getByTestId("release-blend-row-blog/r-blog-v1.0.0")).getByTestId("app-tag-blog")).toBeInTheDocument();
    // One read across the deployed apps: never the undeployed one.
    expect(state.across.at(-1)).toEqual(["shop", "blog"]);
  });

  it("links to the Environments page's one matrix and reads the group's DORA once, in the chosen environment across the apps", async () => {
    render(<ReleasesBlendedPage page={{ kind: "releases" }} apps={APPS} mode="many" />);
    // Several apps: what is live where is the Environments page's matrix, not a second one here.
    expect(await screen.findByTestId("releases-blend-where-live")).toHaveAttribute("href", "/forge/p/shop/environments?env=prod");
    expect(screen.queryByTestId("releases-pipeline")).toBeNull();
    expect(state.dora.at(-1)).toEqual({ orgId: "org-1", projectIds: ["shop", "blog"], envIds: ["shop-prod", "blog-prod"] });
  });

  it("names the undeployed app on its pill and never asks to select one project", async () => {
    render(<ReleasesBlendedPage page={{ kind: "releases" }} apps={APPS} mode="many" />);
    // A muted pill that says so (Console/severalProjects.tsx ProjectFilter), not a notes line repeating it.
    expect(await screen.findByTestId("project-filter-docs")).toHaveAccessibleDescription("Not deployed");
    expect(screen.queryByTestId("blend-notes")).toBeNull();
    expect(screen.queryByText(/select one project/i)).toBeNull();
  });

  it("narrows to the app `?only=` names", async () => {
    state.search = { only: "blog" };
    render(<ReleasesBlendedPage page={{ kind: "releases" }} apps={APPS} mode="many" />);
    await screen.findByTestId("releases-blend-table");
    expect(rowsOf().map((row) => row.getAttribute("data-app"))).toEqual(["blog"]);
    // One app shown: its own row of what is live where, as on its own page, and no link to a matrix of one.
    expect(await screen.findByTestId("pipeline-prod")).toHaveTextContent("v1.0.0");
    expect(screen.queryByTestId("releases-blend-where-live")).toBeNull();
    // Nor does the list repeat its tag, or keep an App column.
    expect(screen.queryByTestId(/^app-tag-/)).toBeNull();
    expect(screen.queryByRole("columnheader", { name: "App" })).toBeNull();
    expect(state.across.at(-1)).toEqual(["blog"]);
  });

  it("keeps the releases that ran in the environment, and shows the rest on request", async () => {
    state.search = { every: true };
    render(<ReleasesBlendedPage page={{ kind: "releases" }} apps={APPS} mode="many" />);
    await screen.findByTestId("releases-blend-table");
    expect(rowsOf()).toHaveLength(3);
    cleanup();
    state.search = {};
    render(<ReleasesBlendedPage page={{ kind: "releases" }} apps={APPS} mode="many" />);
    await screen.findByTestId("releases-blend-table");
    // v1.9.0 never ran in prod (no ledger, not live there): held back, and counted.
    expect(rowsOf()).toHaveLength(2);
    expect(screen.getByTestId("releases-blend-show-hidden")).toHaveTextContent("Show 1 more");
    // The ink-wash segmented control says which releases show: the ones that ran in prod.
    expect(screen.getByTestId("releases-blend-chip-env-ran")).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByTestId("releases-blend-chip-env-every")).toHaveAttribute("aria-pressed", "false");
  });

  it("says the list may miss releases when the server answered one bounded page without paging", async () => {
    state.search = { every: true };
    state.incomplete = true;
    render(<ReleasesBlendedPage page={{ kind: "releases" }} apps={APPS} mode="many" />);
    expect(await screen.findByTestId("releases-blend-incomplete")).toHaveTextContent("may miss some");
    expect(screen.queryByTestId("releases-blend-empty")).toBeNull();
  });
});
