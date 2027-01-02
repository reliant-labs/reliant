// Copyright (c) 2026 Reliant Labs

/**
 * THE SWITCHER LISTS PROJECTS, NEVER APPS, AND SHARES A GROUP (owner,
 * 2026-12-31: a colleague's switcher listed the org's hosted apps under
 * Projects, which read as private and deleted projects being shown to them):
 *
 *   - apps no project contains are never rows of it, browsing or searching,
 *     pinned or in view. One row counts those the Projects page lists and
 *     leads to them there, searched for what is typed;
 *   - a group the viewer may edit has a Share button on its row, which opens
 *     the group's share step and sends the editor's request;
 *   - a project shared with the org says so, and each of the viewer's own has
 *     Share, which opens its Share dialog over the switcher.
 */

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render as rtlRender, screen } from "@testing-library/react";
import { defaultParseSearch } from "@tanstack/react-router";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactElement } from "react";

import { ResourceVisibility } from "@/gen/reliant/v1/common_pb";
import type { ScopeGroup } from "@/lib/projectGroups";
import { projectsSearchSchema } from "@/routeSchemas";
import type { AppOnlyCatalogRow, ProjectCatalog, ProjectCatalogRow } from "@/services/projects/catalog";
import type { Project } from "@/store/projectStore";

const state = vi.hoisted(() => ({
  groups: [] as ScopeGroup[],
  admin: false,
  own: [] as Project[],
  catalog: undefined as ProjectCatalog | undefined,
  pinned: new Set<string>(),
  hidden: new Set<string>(),
  update: vi.fn(),
  navigate: vi.fn(),
}));
vi.mock("@/services/controlPlane/config", () => ({ hasControlPlane: true }));
vi.mock("../../shellScopeNav", () => ({ navigateWithShellScope: state.navigate, navigateKeepingShellScope: state.navigate, navigateWithLens: vi.fn() }));
vi.mock("../../../Projects/ProjectSelector", () => ({ useSelectorCatalog: () => ({ catalog: state.catalog, loading: false }) }));
vi.mock("@/hooks/project-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/project-queries")>()),
  useProjects: () => ({ projects: state.own, isLoading: false, error: null, refetch: vi.fn() }),
}));
vi.mock("@/hooks/project-group-queries", () => ({
  useProjectGroups: () => ({ groups: state.groups, available: true }),
  useProjectTagCounts: () => [{ tag: "team:web", count: 1 }],
  useIsOrgAdmin: () => state.admin,
}));
vi.mock("@/hooks/useOrgs", () => ({ useActiveOrg: () => ({ active: { id: "org", name: "Acme" }, orgs: [{ id: "org", name: "Acme" }] }) }));
vi.mock("@/hooks/project-group-service-hooks_gen", () => ({
  useCreateProjectGroup: () => ({ mutate: vi.fn(), isPending: false, error: null }),
  useUpdateProjectGroup: () => ({ mutate: state.update, isPending: false, error: null }),
  useDeleteProjectGroup: () => ({ mutate: vi.fn(), isPending: false, error: null }),
}));
// The Share dialog has its own tests (Sharing/__tests__/ShareDialog.test.tsx): here, what opens it.
vi.mock("../../../Sharing/ShareDialog", () => ({
  ShareDialog: ({ target, onClose }: { target: { project: { id: string } }; onClose: () => void }) => (
    <div data-testid="share-dialog" data-project={target.project.id}>
      <button type="button" onClick={onClose}>
        close the dialog
      </button>
    </div>
  ),
}));
vi.mock("@/hooks/sidebar-project-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/sidebar-project-queries")>()),
  useSidebarProjectPrefs: () => ({ prefs: { filter: [], pinned: state.pinned, hidden: state.hidden, showUngrouped: false, defaultScope: "" }, writable: true, loadFailed: false }),
}));

const { ScopeSwitcherPanel, ScopeSwitcherDialog } = await import("../ScopeSwitcher");
const { GroupEditor } = await import("../GroupEditor");
const { closeGroupEditor } = await import("../groupEditorStore");
const { useShellLastPick } = await import("../../sidebar/shellProject");

const project = (id: string, fields: Partial<Project> = {}): ProjectCatalogRow => ({
  kind: "project",
  key: id,
  name: id,
  activityAt: 0,
  project: { id, name: id, path: `/${id}`, is_git_repo: true, last_active: "", created_at: "", updated_at: "", is_forge: true, org_id: "org", ...fields } as Project,
  shared: !!fields.viewer_access,
  repos: [],
  apps: [],
  checkouts: [],
  hasCheckout: true,
});

const app = (name: string, environments: string[] = []): AppOnlyCatalogRow => ({
  kind: "app",
  key: `app:${name}`,
  name,
  activityAt: 0,
  app: { name, link: null, state: environments.length ? "live" : "not_deployed", isStaticSite: false, environments },
});

const APPS = [app("umami", ["prod"]), app("sandbox-ops"), app("sandbox-llm")];

/** A plain member's org: their own project, a teammate's shared one, and the org's apps, whose projects they may not see. */
function memberWorld() {
  const notes = project("notes");
  const design = project("design", { visibility: "org", viewer_access: true });
  state.own = [notes.project];
  state.catalog = { orgId: "org", hostedAppsState: "ok", rows: [notes, design, ...APPS] };
}

/** An owner's org: two private projects in an org group, a shared one, and a private group of their own. */
function ownerWorld() {
  const rows = [project("control-plane"), project("forge"), project("landing", { visibility: "org" })];
  state.admin = true;
  state.own = rows.map((row) => row.project);
  state.catalog = { orgId: "org", hostedAppsState: "ok", rows: [...rows, ...APPS] };
}

const group = (fields: Partial<ScopeGroup> & Pick<ScopeGroup, "id" | "name">): ScopeGroup => ({
  visibility: "org",
  membership: "explicit",
  tagRule: [],
  memberIds: [],
  canEdit: true,
  ...fields,
});

function render(ui: ReactElement) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, enabled: false } } });
  return rtlRender(<QueryClientProvider client={client}>{ui}</QueryClientProvider>);
}

const panel = (pathname = "/") => render(<ScopeSwitcherPanel pathname={pathname} onClose={() => {}} />);

/** The rows listed under each section heading, in order. */
function sections(): Record<string, string[]> {
  const out: Record<string, string[]> = {};
  let heading = "";
  for (const el of screen.getByRole("listbox").children) {
    if (el.getAttribute("role") === "option") (out[heading] ??= []).push(el.getAttribute("data-testid")!);
    // A rule has no label: what follows it is under no heading.
    else if (el.tagName === "DIV" && el.getAttribute("role") === "presentation") heading = el.querySelector("span")?.textContent ?? "";
  }
  return out;
}

const row = (key: string) => `project-selector-row-${key}`;
const search = () => screen.getByRole("combobox", { name: "Switch scope" });
const activeRow = () => document.getElementById(search().getAttribute("aria-activedescendant")!)!.getAttribute("data-testid");

beforeEach(() => {
  state.groups = [];
  state.admin = false;
  state.pinned = new Set();
  state.hidden = new Set();
  state.update.mockReset();
  state.navigate.mockReset();
  useShellLastPick.setState({ key: null });
});
afterEach(() => {
  cleanup();
  closeGroupEditor();
});

const appRows = () => screen.queryAllByTestId(/^project-selector-row-app:/);
const appsRow = () => screen.queryByTestId("scope-apps");
const type = (value: string) => fireEvent.change(search(), { target: { value } });
const press = (key: string) => fireEvent.keyDown(search(), { key });
/** Where the last pick went, as the route reads it. */
function opened() {
  const [href] = state.navigate.mock.lastCall as [string];
  const [path, query] = href.split("?");
  return { path, search: projectsSearchSchema.parse(defaultParseSearch(query)) };
}

describe("apps no project contains", () => {
  beforeEach(memberWorld);

  it.each([
    { when: "browsing", pathname: "/", query: "", lastPick: null, pinned: [] },
    { when: "searching for one", pathname: "/", query: "sandbox", lastPick: null, pinned: [] },
    { when: "one is pinned", pathname: "/", query: "", lastPick: null, pinned: ["app:sandbox-ops"] },
    { when: "the page is one's console", pathname: "/forge/p/sandbox-ops", query: "", lastPick: null, pinned: [] },
    { when: "one was the last pick", pathname: "/settings", query: "", lastPick: "app:sandbox-ops", pinned: [] },
  ])("are never rows of the switcher, and nothing is checked for one: $when", ({ pathname, query, lastPick, pinned }) => {
    state.pinned = new Set(pinned);
    useShellLastPick.setState({ key: lastPick });
    panel(pathname);
    type(query);
    expect(appRows()).toEqual([]);
    expect(appsRow()).toBeInTheDocument();
    expect(screen.getAllByRole("option").filter((option) => option.getAttribute("aria-selected") === "true")).toEqual([]);
  });

  it("are one row after the projects, and no part of All projects' count", () => {
    panel();
    expect(sections().Projects).toEqual([row("design"), row("notes")]);
    expect(appsRow()).toHaveTextContent("3 apps without a project");
    expect(screen.getByTestId("shell-switcher-all-projects")).toHaveTextContent("2");
    expect(screen.queryByText("Apps")).toBeNull();
  });

  it("are counted without the hidden ones, and the row is reached with ↓ and opened with ↵", () => {
    state.hidden = new Set(["app:sandbox-llm"]);
    panel();
    expect(appsRow()).toHaveTextContent("2 apps without a project");
    const visited = [activeRow()];
    for (let i = 0; i < 4; i++) {
      press("ArrowDown");
      visited.push(activeRow());
    }
    expect(visited).toEqual(["shell-switcher-all-projects", row("design"), row("notes"), "scope-apps", "scope-tag-team:web"]);
    press("ArrowUp");
    press("Enter");
    expect(state.navigate).toHaveBeenCalledOnce();
    expect(opened()).toEqual({ path: "/projects", search: { browse: 1, section: "apps" } });
  });

  it("are counted by what a search matches, and the row takes the search along", () => {
    panel();
    type("sandbox");
    expect(sections().Projects).toBeUndefined();
    expect(appsRow()).toHaveTextContent("2 apps without a project");
    expect(activeRow()).toBe("scope-apps");
    press("Enter");
    expect(opened()).toEqual({ path: "/projects", search: { browse: 1, section: "apps", q: "sandbox" } });
  });

  it("brings the apps back into sight when picked on the page it opens", () => {
    const heading = document.body.appendChild(document.createElement("h2"));
    heading.id = "projects-section-apps";
    const scroll = vi.fn();
    heading.scrollIntoView = scroll;
    panel();
    fireEvent.click(appsRow()!);
    expect(scroll).toHaveBeenCalledWith({ block: "start" });
    heading.remove();
  });

  it("opens from a click too, and says one app as one", () => {
    panel();
    type("umami");
    expect(appsRow()).toHaveTextContent("1 app without a project");
    fireEvent.click(appsRow()!);
    expect(opened().search.q).toBe("umami");
  });

  it("have no row when a search matches none, or all are hidden", () => {
    panel();
    type("notes");
    expect(appsRow()).toBeNull();
    cleanup();
    state.hidden = new Set(APPS.map((a) => a.key));
    panel();
    expect(appsRow()).toBeNull();
    type("sandbox");
    expect(screen.getByTestId("scope-switcher-empty")).toHaveTextContent("Nothing matches “sandbox”.");
  });

  it("don't count the tour's sample app, which the Projects page doesn't list", () => {
    state.catalog = { ...state.catalog!, rows: [...state.catalog!.rows, app("sample_shop", ["prod"])] };
    panel();
    expect(appsRow()).toHaveTextContent("3 apps without a project");
  });

  it("says which projects are shared with the org", () => {
    panel();
    expect(screen.getByTestId("scope-project-shared-design")).toHaveTextContent("Shared");
    expect(screen.queryByTestId("scope-project-shared-notes")).toBeNull();
  });
});

describe("sharing a group from its row", () => {
  beforeEach(ownerWorld);
  const labs = group({ id: "labs", name: "Reliant Labs", memberIds: ["control-plane", "forge", "landing"] });
  const switcherWithEditor = () =>
    render(
      <>
        <ScopeSwitcherPanel pathname="/" onClose={() => {}} />
        <GroupEditor />
      </>,
    );

  it("says how many of the viewer's projects the org can't see, and shares them with the editor's request", () => {
    state.groups = [labs];
    switcherWithEditor();
    expect(screen.getByTestId("scope-group-private-labs")).toHaveTextContent("2 projects private");
    const share = screen.getByRole("button", { name: "Share Reliant Labs with Acme" });
    // In the Tab order, unlike the pencil.
    expect(share).not.toHaveAttribute("tabindex", "-1");
    fireEvent.click(share);
    expect(screen.getByText("Share “Reliant Labs” with Acme")).toBeInTheDocument();
    expect(screen.getByTestId("group-share-confirm")).toHaveTextContent("Share 2 projects");
    fireEvent.click(screen.getByTestId("group-share-confirm"));
    expect(state.update).toHaveBeenCalledOnce();
    const [req] = state.update.mock.calls[0];
    expect(req.groupId).toBe("labs");
    expect(req.shareProjectIds).toEqual(["control-plane", "forge"]);
    expect(req.keepPrivateProjectIds).toEqual([]);
    expect(req.shareAddedProjects).toBe(true);
    expect(req.visibility).toBeUndefined();
    expect(req.members).toBeUndefined();
    // The row was not picked underneath.
    expect(state.navigate).not.toHaveBeenCalled();
  });

  it("opens with ⇧↵ on the group's row", () => {
    state.groups = [labs];
    switcherWithEditor();
    fireEvent.keyDown(search(), { key: "ArrowDown" });
    expect(activeRow()).toBe("scope-group-labs");
    fireEvent.keyDown(search(), { key: "Enter", shiftKey: true });
    expect(screen.getByTestId("group-share-prompt")).toBeInTheDocument();
  });

  it("shares an admin's private group with nothing private in it, without turning on sharing later", () => {
    state.groups = [group({ id: "web", name: "Web", visibility: "private", memberIds: ["landing"] })];
    switcherWithEditor();
    expect(screen.queryByTestId("scope-group-private-web")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Share Web with Acme" }));
    expect(screen.getByTestId("group-share-reason")).toHaveTextContent("Everyone in Acme will see this group.");
    expect(screen.queryByTestId("group-share-candidates")).toBeNull();
    expect(screen.getByTestId("group-share-confirm")).toHaveTextContent("Share group");
    fireEvent.click(screen.getByTestId("group-share-confirm"));
    const [req] = state.update.mock.calls[0];
    expect(req.visibility).toBe(ResourceVisibility.ORG);
    expect(req.shareProjectIds).toEqual([]);
    expect(req.shareAddedProjects).toBeUndefined();
  });

  it.each([
    { why: "the viewer can't edit it", admin: true, fields: { canEdit: false } },
    { why: "a member can't share a private group with the org", admin: false, fields: { visibility: "private" as const } },
    { why: "everything of theirs in it is already shared", admin: true, fields: { memberIds: ["landing"] } },
  ])("offers no Share when $why", ({ admin, fields }) => {
    state.admin = admin;
    state.groups = [{ ...labs, ...fields }];
    switcherWithEditor();
    expect(screen.queryByTestId("scope-group-share-labs")).toBeNull();
  });
});

describe("sharing a project from its row", () => {
  beforeEach(memberWorld);

  it("opens the Share dialog in the switcher's place, and closing it closes the switcher", () => {
    const onClose = vi.fn();
    render(<ScopeSwitcherDialog open onClose={onClose} pathname="/" />);
    // The viewer's own project has Share; a teammate's doesn't.
    expect(screen.queryByTestId("scope-project-share-design")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Share notes" }));
    expect(screen.getByTestId("share-dialog")).toHaveAttribute("data-project", "notes");
    expect(screen.queryByTestId("scope-switcher")).toBeNull();
    // The row was not picked underneath, and the overlay stays for the dialog.
    expect(state.navigate).not.toHaveBeenCalled();
    expect(onClose).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "close the dialog" }));
    expect(onClose).toHaveBeenCalledOnce();
  });

  it("offers no Share where its host opens no dialog", () => {
    panel();
    expect(screen.queryByTestId("scope-project-share-notes")).toBeNull();
  });
});
