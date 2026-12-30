// Copyright (c) 2026 Reliant Labs

/**
 * The blended Experiments page (dev-docs/design/group-console.md): every
 * shown app's changes in ONE list from one ListChanges read over the apps,
 * each row tagged with its app and environment; `?only=` narrows; an app with
 * nothing deployed is named, never read; "New flag" asks which app.
 */

import { cleanup, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { changeOf } from "@/services/controlPlane/changes/changesWire";

vi.mock("@/hooks/apps-queries", async () => {
  const { blendSummaries } = await import("../../Security/__tests__/blendTestHarness");
  return { useApps: () => ({ apps: blendSummaries.map((app) => ({
    ...app,
    envs: [...app.envs, { ...app.envs[0]!, id: `${app.name}-preview`, name: "pr-42", preview: true }],
  })), loading: false }) };
});
vi.mock("@/fixtures/scope", () => ({ AppScopeProvider: ({ children }: { children: React.ReactNode }) => <>{children}</> }));
vi.mock("../../../Layout/sidebar/shellProject", () => ({
  useShellLastPick: (select: (state: { set: (key: string) => void }) => unknown) => select({ set: () => {} }),
  useShellSeveral: () => ({ mode: null, rows: [] }),
  sectionsAppOf: () => null,
  deployedAppOf: () => null,
}));

const reads = vi.hoisted(() => ({ across: [] as string[][], declared: [] as string[][] }));

/** What each app's prod release declares; a test sets its own. */
const declarations = vi.hoisted(() => ({ data: [] as unknown[] }));
const declaring = (changes: Record<string, string[]> = {}) =>
  ["shop", "blog"].map((app) => ({
    environmentId: `${app}-prod`,
    project: app,
    approvalRequired: false,
    unreadable: false,
    changes: (changes[app] ?? []).map((key) => ({ key, changeId: "", declaration: { type: "bool", defaultVariant: "off", variants: [], description: "" } })),
  }));

function change(project: string, id: string, key: string) {
  return changeOf({ id, orgId: "org-1", environmentId: `${project}-prod`, key, description: `${key} of ${project}`, mode: "CHANGE_MODE_OFF", unit: "CHANGE_UNIT_USER", revision: "1", project });
}

const CHANGES = [change("shop", "c1", "new-checkout"), change("blog", "c2", "dark-mode"), change("shop", "c3", "banner")];
const answers = new Map<string, unknown>();

vi.mock("@/hooks/changes-queries", () => ({
  CHANGES_MAX_PROJECTS: 50,
  NO_REFETCH: { invalidate: false },
  useRememberChange: () => () => undefined,
  useChangeWrites: () => ({}),
  rememberChange: () => undefined,
  refreshFlagLists: () => undefined,
  useDeclaredChanges: (ids: readonly string[]) => {
    reads.declared.push([...ids]);
    return { data: declarations.data, error: null, isLoading: false };
  },
  useChangesOrg: () => ({ orgId: "org-1", isLoading: false, error: null }),
  useChangesAcross: (_orgId: string | null, projects: readonly string[]) => {
    reads.across.push([...projects]);
    const key = [...projects].sort().join(",");
    if (!answers.has(key)) {
      // The server answers the named apps' changes only.
      answers.set(key, { data: { changes: CHANGES.filter((c) => projects.includes(c.project ?? "")), truncated: false }, error: null, tooMany: false, isFetching: false, refetch: () => undefined });
    }
    return answers.get(key);
  },
}));

const { renderBlended } = await import("../../Security/__tests__/blendTestHarness");
const { ExperimentsBlendedPage } = await import("../ExperimentsBlendedPage");

beforeEach(() => {
  declarations.data = declaring();
});

afterEach(() => {
  cleanup();
  reads.across.length = 0;
});

describe("ExperimentsBlendedPage", () => {
  it("lists every app's changes in one table, each tagged with its app and environment, from one read of the shown apps", async () => {
    renderBlended(ExperimentsBlendedPage, { kind: "experiments" }, "/forge/p/shop/experiments");
    const table = await screen.findByRole("table", { name: "Flags" });
    const shop = within(table).getByTestId("change-row-shop-new-checkout");
    const blog = within(table).getByTestId("change-row-blog-dark-mode");
    expect(within(shop).getByTestId("app-tag-shop")).toBeInTheDocument();
    expect(within(blog).getByTestId("app-tag-blog")).toBeInTheDocument();
    expect(within(blog).getByRole("link", { name: "prod" })).toHaveAttribute("href", "/forge/p/blog/environments/prod");
    expect(within(blog).getByRole("link", { name: "dark-mode" })).toHaveAttribute("href", "/forge/p/blog/experiments/c2");
    expect(within(table).getByTestId("change-row-shop-banner")).toBeInTheDocument();
    // The app with nothing deployed is named on its pill (Console/severalProjects.tsx ProjectFilter), and never asked for.
    expect(screen.getByTestId("project-filter-draft")).toHaveAccessibleDescription("Not deployed");
    expect(screen.queryByTestId("blend-notes")).toBeNull();
    expect(new Set(reads.across.map((p) => [...p].sort().join(",")))).toEqual(new Set(["blog,shop"]));
    expect(screen.queryByText(/select one project/i)).toBeNull();
  });

  it("lists an app's declared flags nobody has created, tagged with that app", async () => {
    declarations.data = declaring({ blog: ["comments"] });
    renderBlended(ExperimentsBlendedPage, { kind: "experiments" }, "/forge/p/shop/experiments");
    const row = await screen.findByTestId("change-row-blog-comments");
    expect(within(row).getByTestId("app-tag-blog")).toBeInTheDocument();
    expect(row).toHaveTextContent("Off");
    expect(screen.queryByTestId("change-row-shop-comments")).toBeNull();
    expect(reads.declared.at(-1)?.slice().sort()).toEqual(["blog-prod", "shop-prod"]);
  });

  it("requests and lists a selected preview's never-created flags", async () => {
    declarations.data = declaring({ blog: ["preview-comments"] }).map((env) => ({ ...env, environmentId: env.environmentId.replace("-prod", "-preview") }));
    renderBlended(ExperimentsBlendedPage, { kind: "experiments" }, "/forge/p/shop/experiments?env=pr-42");
    const row = await screen.findByTestId("change-row-blog-preview-comments");
    expect(row).toHaveTextContent("Off");
    expect(row).toHaveTextContent("pr-42");
    expect(reads.declared.at(-1)).toEqual(expect.arrayContaining(["blog-preview", "shop-preview"]));
    expect(screen.queryByText("No flags yet")).not.toBeInTheDocument();
  });

  it("narrows to one app with ?only=", async () => {
    renderBlended(ExperimentsBlendedPage, { kind: "experiments" }, "/forge/p/shop/experiments?only=blog");
    const table = await screen.findByRole("table", { name: "Flags" });
    // One app shown: its rows carry no App column (the header names the app).
    expect(within(table).getByTestId("change-row-dark-mode")).toBeInTheDocument();
    expect(within(table).queryByTestId(/^app-tag-/)).toBeNull();
  });

  it("says a server that ignored the apps may miss changes, never that there are none", async () => {
    // A control plane from before ListChanges.projects: the answer held no row of the named app.
    answers.set("blog", { data: { changes: [], truncated: false, incomplete: true }, error: null, tooMany: false, isFetching: false, refetch: () => undefined });
    try {
      renderBlended(ExperimentsBlendedPage, { kind: "experiments" }, "/forge/p/shop/experiments?only=blog");
      expect(await screen.findByText("Flags across apps aren't available here yet")).toBeInTheDocument();
      expect(screen.queryByText("No flags yet")).toBeNull();
    } finally {
      answers.delete("blog");
    }
  });

  it("asks which app a new change is for, then opens that app's new-change form", async () => {
    const user = userEvent.setup();
    renderBlended(ExperimentsBlendedPage, { kind: "experiments" }, "/forge/p/shop/experiments");
    await user.click(await screen.findByTestId("experiments-new"));
    const picker = await screen.findByTestId("experiments-pick-app");
    expect(within(picker).getByTestId("experiments-pick-shop")).toBeInTheDocument();
    expect(within(picker).queryByTestId("experiments-pick-draft")).toBeNull();
    await user.click(within(picker).getByTestId("experiments-pick-blog"));
    expect(await screen.findByTestId("new-change-submit")).toBeInTheDocument();
    expect(screen.getByRole("option", { name: "prod" })).toHaveAttribute("value", "blog-prod");
  });
});
