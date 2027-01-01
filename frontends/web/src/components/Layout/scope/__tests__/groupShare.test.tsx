// Copyright (c) 2026 Reliant Labs

/**
 * SHARING A GROUP'S PROJECTS WITH IT (owner, 2026-12-22; org-sharing mockup c):
 *
 *   - saving a group everyone in the org sees, whose projects are private to
 *     the editor, asks first: those projects listed and ticked, one button
 *     that says how many it shares, sent in the group's own request;
 *   - an already-shared group offers it too (the owner's own case), and says
 *     when it lists projects only other people can share, never naming them;
 *   - "share projects added later" is offered for an explicit group only;
 *   - a teammate whose org group resolves to nothing is told its projects are
 *     not shared with them, in the switcher and in the nav.
 */

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render as rtlRender, screen, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactElement } from "react";

import type { ScopeGroup } from "@/lib/projectGroups";
import type { ProjectCatalog, ProjectCatalogRow } from "@/services/projects/catalog";
import type { Project } from "@/store/projectStore";

const state = vi.hoisted(() => ({
  groups: [] as ScopeGroup[],
  create: vi.fn(),
  update: vi.fn(),
}));
vi.mock("@/services/controlPlane/config", () => ({ hasControlPlane: true }));
vi.mock("../../shellScopeNav", () => ({ navigateWithShellScope: vi.fn(), navigateWithLens: vi.fn() }));

const row = (id: string, fields: Partial<Project> = {}, shared = false): ProjectCatalogRow => ({
  kind: "project",
  key: id,
  name: id,
  activityAt: 0,
  project: { id, name: id, path: `/${id}`, is_git_repo: true, last_active: "", created_at: "", updated_at: "", is_forge: true, org_id: "org", ...fields } as Project,
  shared,
  repos: [],
  apps: [],
  checkouts: [],
  hasCheckout: true,
});
const catalog: ProjectCatalog = {
  orgId: "org",
  hostedAppsState: "ok",
  rows: [
    row("control-plane"),
    row("forge"),
    row("landing", { visibility: "org" }),
    row("teammates", { visibility: "org", viewer_access: true }, true),
    row("mobile", { tags: ["team:mobile"] }),
  ],
};

vi.mock("../../../Projects/ProjectSelector", () => ({ useSelectorCatalog: () => ({ catalog, loading: false }) }));
vi.mock("@/hooks/project-group-queries", () => ({
  useProjectGroups: () => ({ groups: state.groups, available: true }),
  useProjectTagCounts: () => undefined,
  useIsOrgAdmin: () => true,
}));
vi.mock("@/hooks/useOrgs", () => ({ useActiveOrg: () => ({ active: { id: "org", name: "Acme", role: "owner" }, orgs: [{ id: "org", name: "Acme" }] }) }));
vi.mock("@/hooks/project-group-service-hooks_gen", () => ({
  useCreateProjectGroup: () => ({ mutate: state.create, isPending: false, error: null }),
  useUpdateProjectGroup: () => ({ mutate: state.update, isPending: false, error: null }),
  useDeleteProjectGroup: () => ({ mutate: vi.fn(), isPending: false, error: null }),
}));
vi.mock("@/hooks/sidebar-project-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/sidebar-project-queries")>()),
  useSidebarProjectPrefs: () => ({ prefs: { filter: [], pinned: new Set(), hidden: new Set(), showUngrouped: false, defaultScope: "" }, writable: true, loadFailed: false }),
}));

const { GroupEditorDialog } = await import("../GroupEditor");
const { ScopeSwitcherPanel } = await import("../ScopeSwitcher");
const { ScopeNavSection } = await import("../ScopeNavSection");

function render(ui: ReactElement) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, enabled: false } } });
  return rtlRender(<QueryClientProvider client={client}>{ui}</QueryClientProvider>);
}

const group = (fields: Partial<ScopeGroup> & Pick<ScopeGroup, "id" | "name">): ScopeGroup => ({
  visibility: "org",
  membership: "explicit",
  tagRule: [],
  memberIds: [],
  canEdit: true,
  ...fields,
});

beforeEach(() => {
  state.groups = [];
  state.create.mockReset();
  state.update.mockReset();
});
afterEach(() => cleanup());

describe("the group editor's share prompt", () => {
  it("asks, on saving a new org group, to share the editor's own private members, and sends them with the group", () => {
    render(<GroupEditorDialog group={null} onClose={() => {}} />);
    fireEvent.change(screen.getByTestId("group-editor-name"), { target: { value: "Reliant Labs" } });
    const members = within(screen.getByTestId("group-editor-members"));
    for (const name of ["control-plane", "forge", "landing", "teammates"]) fireEvent.click(members.getByText(name));
    fireEvent.click(screen.getByTestId("group-editor-visibility-org").querySelector("input")!);
    expect(screen.getByTestId("group-editor-private-members")).toHaveTextContent("2 projects in this group are private to you");

    fireEvent.click(screen.getByTestId("group-editor-save"));
    expect(state.create).not.toHaveBeenCalled();
    const prompt = screen.getByTestId("group-share-prompt");
    expect(screen.getByText("Share “Reliant Labs” with Acme")).toBeInTheDocument();
    // Only the editor's own private projects: not one already shared, never a teammate's.
    const candidates = within(screen.getByTestId("group-share-candidates"));
    expect(candidates.getAllByRole("checkbox").map((box) => box.closest("label")?.textContent)).toEqual([
      expect.stringContaining("control-plane"),
      expect.stringContaining("forge"),
    ]);
    expect(prompt).toHaveTextContent("read-only");
    expect(prompt).toHaveTextContent("repositories, apps and team memory.");
    expect(prompt).toHaveTextContent("Your chats stay private until you share each one.");
    expect(within(screen.getByTestId("group-share-added")).getByRole("checkbox")).toBeChecked();
    expect(screen.getByTestId("group-share-confirm")).toHaveTextContent("Share group and 2 projects");

    // Unticked stays private.
    fireEvent.click(screen.getByTestId("group-share-candidate-forge"));
    expect(screen.getByTestId("group-share-confirm")).toHaveTextContent("Share group and 1 project");
    fireEvent.click(screen.getByTestId("group-share-confirm"));
    expect(state.create).toHaveBeenCalledOnce();
    const [req] = state.create.mock.calls[0];
    expect(req.shareProjectIds).toEqual(["control-plane"]);
    expect(req.shareAddedProjects).toBe(true);
    expect(req.memberProjectIds).toEqual(["control-plane", "forge", "landing", "teammates"]);
  });

  it("saves an unrelated edit of an already-shared group directly, never re-offering what was kept private", () => {
    const shared = group({ id: "g", name: "Reliant Labs", memberIds: ["control-plane", "forge", "landing"] });
    render(<GroupEditorDialog group={shared} onClose={() => {}} />);
    fireEvent.change(screen.getByTestId("group-editor-name"), { target: { value: "Reliant" } });
    fireEvent.click(screen.getByTestId("group-editor-save"));
    expect(screen.queryByTestId("group-share-prompt")).toBeNull();
    expect(state.update).toHaveBeenCalledOnce();
    const [req] = state.update.mock.calls[0];
    expect(req.name).toBe("Reliant");
    expect(req.shareProjectIds).toEqual([]);
    expect(req.shareAddedProjects).toBeUndefined();
  });

  it.each([
    { flag: "off", stored: false },
    { flag: "already on", stored: true },
  ])("asks about only the private projects an edit adds, and sends an unticked one as kept private (flag $flag)", ({ stored }) => {
    const shared = group({ id: "g", name: "Reliant Labs", memberIds: ["control-plane", "landing"], shareAddedProjects: stored });
    render(<GroupEditorDialog group={shared} onClose={() => {}} />);
    fireEvent.click(within(screen.getByTestId("group-editor-members")).getByText("forge"));
    fireEvent.click(screen.getByTestId("group-editor-save"));
    // Only forge, the project this edit adds: control-plane was there before.
    const candidates = within(screen.getByTestId("group-share-candidates"));
    expect(candidates.getAllByRole("checkbox")).toHaveLength(1);
    expect(screen.getByTestId("group-share-candidate-forge")).toBeChecked();
    expect(screen.getByTestId("group-share-reason")).toHaveTextContent("the 1 project you’re adding is private to you");
    // "Share later" shows what is stored; it is not pre-ticked for an edit that adds a project.
    expect(within(screen.getByTestId("group-share-added")).getByRole("checkbox")).toHaveProperty("checked", stored);

    fireEvent.click(screen.getByTestId("group-share-candidate-forge"));
    expect(screen.getByTestId("group-share-confirm")).toHaveTextContent("Save without sharing");
    fireEvent.click(screen.getByTestId("group-share-confirm"));
    const [req] = state.update.mock.calls[0];
    expect(req.members.projectIds).toEqual(["control-plane", "landing", "forge"]);
    expect(req.shareProjectIds).toEqual([]);
    expect(req.keepPrivateProjectIds).toEqual(["forge"]);
  });

  it("offers an already-shared group's private projects too, and says when only other people can share some", () => {
    const shared = group({ id: "g", name: "Reliant Labs", memberIds: ["control-plane", "forge", "landing"], hasUnreadableMembers: true });
    render(<GroupEditorDialog group={shared} onClose={() => {}} />);
    expect(screen.getByTestId("group-editor-others-private")).toHaveTextContent("Only their owners can share them.");
    fireEvent.click(screen.getByTestId("group-editor-share-projects"));
    expect(screen.getByTestId("group-share-reason")).toHaveTextContent("Everyone in Acme already sees this group, but 2 projects in it are private to you");
    expect(screen.getByTestId("group-share-others-private")).toBeInTheDocument();
    expect(screen.getByTestId("group-share-confirm")).toHaveTextContent("Share 2 projects");

    fireEvent.click(screen.getByTestId("group-share-confirm"));
    expect(state.update).toHaveBeenCalledOnce();
    const [req] = state.update.mock.calls[0];
    expect(req.groupId).toBe("g");
    expect(req.shareProjectIds).toEqual(["control-plane", "forge"]);
    expect(req.shareAddedProjects).toBe(true);
    // Nothing else about the group changed.
    expect(req.members).toBeUndefined();
    expect(req.visibility).toBeUndefined();
  });

  it("saves without asking when every member is already shared", () => {
    const shared = group({ id: "g", name: "Web", memberIds: ["landing"] });
    render(<GroupEditorDialog group={shared} onClose={() => {}} />);
    expect(screen.queryByTestId("group-editor-private-members")).toBeNull();
    fireEvent.click(screen.getByTestId("group-editor-save"));
    expect(screen.queryByTestId("group-share-prompt")).toBeNull();
    expect(state.update).toHaveBeenCalledOnce();
    expect(state.update.mock.calls[0][0].shareProjectIds).toEqual([]);
  });

  it("asks nothing of a private group", () => {
    const mine = group({ id: "g", name: "Mine", visibility: "private", memberIds: ["control-plane"] });
    render(<GroupEditorDialog group={mine} onClose={() => {}} />);
    expect(screen.queryByTestId("group-editor-private-members")).toBeNull();
    expect(screen.queryByTestId("group-editor-share-added")).toBeNull();
    fireEvent.click(screen.getByTestId("group-editor-save"));
    expect(state.update).toHaveBeenCalledOnce();
  });

  it("offers a tag rule the one-time share, never sharing what a tag adds later", () => {
    const rule = group({ id: "g", name: "Mobile", membership: "tag_rule", tagRule: ["team:mobile"], memberIds: ["mobile"] });
    render(<GroupEditorDialog group={rule} onClose={() => {}} />);
    expect(screen.queryByTestId("group-editor-share-added")).toBeNull();
    fireEvent.click(screen.getByTestId("group-editor-share-projects"));
    expect(screen.getByTestId("group-share-prompt")).toBeInTheDocument();
    expect(screen.queryByTestId("group-share-added")).toBeNull();
    fireEvent.click(screen.getByTestId("group-share-confirm"));
    const [req] = state.update.mock.calls[0];
    expect(req.shareProjectIds).toEqual(["mobile"]);
    expect(req.shareAddedProjects).toBeUndefined();
  });
});

describe("a teammate's org group whose projects are not shared with them", () => {
  const empty = group({ id: "g-empty", name: "Reliant Labs", canEdit: false, hasUnreadableMembers: true });

  it("says so in the switcher, without naming or counting them", () => {
    state.groups = [empty];
    render(<ScopeSwitcherPanel pathname="/" onClose={() => {}} />);
    const label = screen.getByTestId("scope-group-not-shared-g-empty");
    expect(label).toHaveTextContent("Its projects aren’t shared with you yet");
    expect(label.textContent).not.toMatch(/\d/);
  });

  it("says so in the nav for the group's lens", () => {
    state.groups = [empty];
    const shell = { lens: { kind: "group", groupId: "g-empty" }, catalog, mode: "many", ids: [] } as never;
    render(<ScopeNavSection shell={shell} pathname="/" onNavigate={() => {}} />);
    expect(screen.getByTestId("scope-nav-not-shared")).toHaveTextContent("Its projects aren’t shared with you yet. Ask the people who own them to share them with Acme.");
  });

  it("an empty group with nothing hidden from them reads as before", () => {
    state.groups = [{ ...empty, hasUnreadableMembers: false }];
    render(<ScopeSwitcherPanel pathname="/" onClose={() => {}} />);
    expect(screen.queryByTestId("scope-group-not-shared-g-empty")).toBeNull();
  });
});
