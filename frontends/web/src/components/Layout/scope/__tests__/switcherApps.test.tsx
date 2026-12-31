// Copyright (c) 2026 Reliant Labs

/**
 * THE SWITCHER DOES NOT CALL AN APP A PROJECT, AND SHARES A GROUP (owner,
 * 2026-12-31: a colleague's switcher listed the org's hosted apps under
 * Projects, which read as private and deleted projects being shown to them):
 *
 *   - apps no project contains have their own section below Projects, saying
 *     project sharing doesn't limit who sees them; those with nothing deployed
 *     are folded, never the pinned one or the one in view, and a search finds
 *     them;
 *   - a group the viewer may edit has a Share button on its row, which opens
 *     the group's share step and sends the editor's request;
 *   - a project shared with the org says so.
 */

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render as rtlRender, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactElement } from "react";

import { ResourceVisibility } from "@/gen/reliant/v1/common_pb";
import type { ScopeGroup } from "@/lib/projectGroups";
import type { AppOnlyCatalogRow, ProjectCatalog, ProjectCatalogRow } from "@/services/projects/catalog";
import type { Project } from "@/store/projectStore";

const state = vi.hoisted(() => ({
  groups: [] as ScopeGroup[],
  admin: false,
  own: [] as Project[],
  catalog: undefined as ProjectCatalog | undefined,
  pinned: new Set<string>(),
  update: vi.fn(),
  navigate: vi.fn(),
}));
vi.mock("@/services/controlPlane/config", () => ({ hasControlPlane: true }));
vi.mock("../../shellScopeNav", () => ({ navigateWithShellScope: state.navigate, navigateWithLens: vi.fn() }));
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
vi.mock("@/hooks/sidebar-project-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/sidebar-project-queries")>()),
  useSidebarProjectPrefs: () => ({ prefs: { filter: [], pinned: state.pinned, hidden: new Set(), showUngrouped: false, defaultScope: "" }, writable: true, loadFailed: false }),
}));

const { ScopeSwitcherPanel } = await import("../ScopeSwitcher");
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
    else if (el.tagName === "DIV" && el.getAttribute("role") === "presentation") heading = el.querySelector("span")!.textContent!;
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
  state.update.mockReset();
  state.navigate.mockReset();
  useShellLastPick.setState({ key: null });
});
afterEach(() => {
  cleanup();
  closeGroupEditor();
});

describe("apps no project contains", () => {
  beforeEach(memberWorld);

  it("are never listed or counted as projects, and say project sharing doesn't limit them", () => {
    panel();
    expect(sections().Projects).toEqual([row("design"), row("notes")]);
    expect(sections().Apps).toEqual([row("app:umami"), "scope-apps-fold"]);
    expect(screen.getByTestId("shell-switcher-all-projects")).toHaveTextContent("2");
    expect(screen.getByTestId("scope-apps-note")).toHaveTextContent("Hosted in Acme. Project sharing doesn’t limit who sees them.");
  });

  it("are folded when nothing is deployed, until shown", () => {
    panel();
    const fold = screen.getByTestId("scope-apps-fold");
    expect(fold).toHaveTextContent("Show 2 with nothing deployed");
    fireEvent.click(fold);
    expect(sections().Apps).toEqual([row("app:umami"), "scope-apps-fold", row("app:sandbox-llm"), row("app:sandbox-ops")]);
    expect(screen.getByTestId("scope-apps-fold")).toHaveTextContent("Hide 2 with nothing deployed");
  });

  it("are found by search though folded, under Apps and not Projects", () => {
    panel();
    fireEvent.change(search(), { target: { value: "sandbox" } });
    expect(sections().Projects).toBeUndefined();
    expect(sections().Apps).toEqual([row("app:sandbox-ops"), row("app:sandbox-llm")]);
    expect(screen.queryByTestId("scope-apps-fold")).toBeNull();
  });

  it("are not folded away when pinned", () => {
    state.pinned = new Set(["app:sandbox-ops"]);
    panel();
    expect(sections().Apps).toEqual([row("app:sandbox-ops"), row("app:umami"), "scope-apps-fold"]);
  });

  it.each([
    { by: "the page", pathname: "/forge/p/sandbox-ops", lastPick: null },
    { by: "the last pick", pathname: "/settings", lastPick: "app:sandbox-ops" },
  ])("are not folded away when in view (named by $by), and are checked", ({ pathname, lastPick }) => {
    useShellLastPick.setState({ key: lastPick });
    panel(pathname);
    expect(sections().Apps).toEqual([row("app:sandbox-ops"), row("app:umami"), "scope-apps-fold"]);
    expect(screen.getByTestId(row("app:sandbox-ops"))).toHaveAttribute("aria-selected", "true");
    expect(activeRow()).toBe(row("app:sandbox-ops"));
  });

  it("follow the projects in keyboard order, the fold opening with Enter", () => {
    panel();
    const visited = [activeRow()];
    const down = () => {
      fireEvent.keyDown(search(), { key: "ArrowDown" });
      visited.push(activeRow());
    };
    for (let i = 0; i < 5; i++) down();
    expect(visited).toEqual(["shell-switcher-all-projects", row("design"), row("notes"), row("app:umami"), "scope-apps-fold", "scope-tag-team:web"]);

    fireEvent.keyDown(search(), { key: "ArrowUp" });
    fireEvent.keyDown(search(), { key: "Enter" });
    down();
    expect(activeRow()).toBe(row("app:sandbox-llm"));
    fireEvent.keyDown(search(), { key: "Enter" });
    expect(state.navigate).toHaveBeenLastCalledWith(undefined, { to: "/forge/p/sandbox-llm" });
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
