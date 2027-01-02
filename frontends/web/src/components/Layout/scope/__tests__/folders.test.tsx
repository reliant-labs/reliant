// Copyright (c) 2026 Reliant Labs

/**
 * FOLDERS (a ProjectGroup, on screen "folder"):
 *
 *   - a folder's Share button opens the one Share dialog, which lists the
 *     person's own private projects in it with nothing ticked and shares
 *     exactly what they tick: in one request where they may edit the folder,
 *     one project at a time where they may not;
 *   - the editor has a name and the projects, and no access setting. Every
 *     request it sends opts into folder rules, and one that may say anything
 *     about sharing what is added says no;
 *   - no edit changes who sees a folder: one only its owner sees stays so
 *     until they share projects from it, and the dialog says that it shows
 *     the folder's name;
 *   - the screens don't say "group".
 *
 * Folders are built from wire messages (scopeGroupFromProto), as the app reads
 * them.
 */

import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render as rtlRender, screen, waitFor, within } from "@testing-library/react";
import type { ReactElement } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ResourceVisibility } from "@/gen/reliant/v1/common_pb";
import { ProjectGroupMembership, ProjectGroupSchema } from "@/gen/reliant/v1/project_group_pb";
import { scopeGroupFromProto, type ScopeGroup } from "@/lib/projectGroups";
import type { ProjectCatalog, ProjectCatalogRow } from "@/services/projects/catalog";
import { useActiveOrgStore } from "@/store/activeOrgStore";
import { useAuthStore } from "@/store/authStore";
import type { Project } from "@/store/projectStore";

const state = vi.hoisted(() => ({
  groups: [] as ScopeGroup[],
  catalog: undefined as ProjectCatalog | undefined,
  own: [] as Project[],
  create: vi.fn(),
  createError: null as Error | null,
  update: vi.fn(),
  updateAsync: vi.fn(),
  share: vi.fn(),
  toast: vi.fn(),
  names: new Map<string, string>(),
}));

vi.mock("@/services/controlPlane/config", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/services/controlPlane/config")>()),
  hasControlPlane: true,
}));
vi.mock("@/lib/toast-manager", () => ({ toast: { success: state.toast, error: vi.fn(), info: vi.fn(), notify: vi.fn() } }));
vi.mock("../../shellScopeNav", () => ({ navigateWithShellScope: vi.fn(), navigateKeepingShellScope: vi.fn(), navigateWithLens: vi.fn() }));
vi.mock("../../../Projects/ProjectSelector", () => ({ useSelectorCatalog: () => ({ catalog: state.catalog, loading: false }) }));
vi.mock("@/hooks/project-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/project-queries")>()),
  useProjects: () => ({ projects: state.own, isLoading: false, error: null, refetch: vi.fn() }),
}));
vi.mock("@/hooks/project-group-queries", () => ({
  useProjectGroups: () => ({ groups: state.groups, available: true }),
  useProjectTagCounts: () => undefined,
  useIsOrgAdmin: () => true,
}));
vi.mock("@/hooks/useOrgs", () => ({
  useActiveOrg: () => ({ active: { id: "org", name: "Acme", role: "member" }, orgs: [{ id: "org", name: "Acme" }] }),
}));
vi.mock("@/hooks/sharing-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/sharing-queries")>()),
  useOrgMemberNames: () => state.names,
  useSetProjectShared: () => ({ share: state.share, unshare: vi.fn(), isPending: false }),
  useSetChatShared: () => ({ share: vi.fn(), unshare: vi.fn(), isPending: false }),
}));
vi.mock("@/hooks/project-group-service-hooks_gen", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/project-group-service-hooks_gen")>()),
  useCreateProjectGroup: () => ({ mutate: state.create, isPending: false, error: state.createError }),
  useUpdateProjectGroup: () => ({ mutate: state.update, mutateAsync: state.updateAsync, isPending: false, error: null }),
  useDeleteProjectGroup: () => ({ mutate: vi.fn(), isPending: false, error: null }),
}));
vi.mock("@/hooks/sidebar-project-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/sidebar-project-queries")>()),
  useSidebarProjectPrefs: () => ({ prefs: { filter: [], pinned: new Set(), hidden: new Set(), showUngrouped: false, defaultScope: "" }, writable: true, loadFailed: false }),
}));

const { GroupEditorDialog } = await import("../GroupEditor");
const { ScopeSwitcherDialog } = await import("../ScopeSwitcher");
const { ScopeNavSection } = await import("../ScopeNavSection");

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
/** Two private projects of the person's, one they shared already, a teammate's shared one, and one in no folder. */
const ROWS = [
  row("api"),
  row("web"),
  row("docs", { visibility: "org" }),
  row("sams-cli", { visibility: "org", viewer_access: true }, true),
  row("notes"),
];

const folder = (id: string, name: string, fields: { members?: string[]; canEdit?: boolean; createdBy?: string; sharesAdded?: boolean; onlyMine?: boolean } = {}): ScopeGroup =>
  scopeGroupFromProto(
    create(ProjectGroupSchema, {
      id,
      name,
      orgId: "org",
      createdByUserId: fields.createdBy ?? "me",
      visibility: fields.onlyMine ? ResourceVisibility.PRIVATE : ResourceVisibility.ORG,
      membership: ProjectGroupMembership.EXPLICIT,
      memberProjectIds: fields.members ?? ["api", "web"],
      canEdit: fields.canEdit ?? true,
      shareAddedProjects: fields.sharesAdded ?? false,
    }),
  );

function render(ui: ReactElement) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, enabled: false } } });
  return rtlRender(ui, { wrapper: ({ children }) => <QueryClientProvider client={client}>{children}</QueryClientProvider> });
}

beforeEach(() => {
  state.groups = [];
  state.catalog = { orgId: "org", hostedAppsState: "ok", rows: ROWS };
  state.own = ROWS.filter((r) => !r.shared).map((r) => r.project);
  state.createError = null;
  state.names = new Map([["sam", "Sam"]]);
  state.create.mockReset();
  state.update.mockReset();
  state.updateAsync.mockReset().mockImplementation(async (request: { shareProjectIds: string[] }) => ({ sharedProjectIds: request.shareProjectIds }));
  state.share.mockReset().mockResolvedValue({});
  state.toast.mockReset();
  useActiveOrgStore.setState({ userId: "me", chosenId: "org", effectiveId: "org", resolved: true });
  useAuthStore.setState({ user: { id: "me" } as never });
});
afterEach(() => cleanup());

/** Opens the Share dialog of a folder from its switcher row. */
function shareFrom(group: ScopeGroup) {
  state.groups = [group];
  render(<ScopeSwitcherDialog open onClose={() => {}} pathname="/" />);
  fireEvent.click(screen.getByRole("button", { name: `Share ${group.name}` }));
  return screen.getByRole("dialog", { name: `Share projects in ${group.name}` });
}
const box = (dialog: HTMLElement, name: string) => within(dialog).getByRole("checkbox", { name: new RegExp(`${name}$`) });
const confirm = () => screen.getByTestId("share-folder-confirm");

describe("sharing a folder", () => {
  const mixed = () => folder("g", "Platform", { members: ["api", "web", "docs", "sams-cli"] });

  it("opens the Share dialog with the person's own private projects, nothing ticked", () => {
    const dialog = shareFrom(mixed());
    expect(within(dialog).getAllByRole("checkbox").map((c) => c.closest("label")?.textContent)).toEqual([
      expect.stringMatching(/api$/),
      expect.stringMatching(/web$/),
    ]);
    for (const checkbox of within(dialog).getAllByRole("checkbox")) expect(checkbox).not.toBeChecked();
    expect(confirm()).toBeDisabled();
    expect(dialog).toHaveTextContent("Already open to everyone in Acme: docs.");
    expect(within(dialog).getByTestId("share-folder-others")).toHaveTextContent("sams-cli. Only their owners can share these.");
    expect(dialog).toHaveTextContent("Members can see");
    expect(dialog).toHaveTextContent("People who can open a project in this folder also see the folder’s name.");
    expect(dialog).toHaveTextContent("Project sharing doesn’t limit who sees its apps.");
    fireEvent.click(confirm());
    expect(state.updateAsync).not.toHaveBeenCalled();
    expect(state.share).not.toHaveBeenCalled();
  });

  it("shares exactly the ticked project, opting into folder rules and turning off sharing what is added", async () => {
    const dialog = shareFrom(folder("g", "Platform", { sharesAdded: true }));
    fireEvent.click(box(dialog, "web"));
    expect(confirm()).toHaveTextContent("Share 1 project with Acme");
    fireEvent.click(confirm());
    await waitFor(() => expect(state.toast).toHaveBeenCalledWith("Shared 1 project with Acme"));
    expect(state.updateAsync).toHaveBeenCalledOnce();
    const [request] = state.updateAsync.mock.calls[0];
    expect(request.shareProjectIds).toEqual(["web"]);
    expect(request.folderRules).toBe(true);
    expect(request.shareAddedProjects).toBe(false);
    expect(request.members).toBeUndefined();
    expect(state.share).not.toHaveBeenCalled();
  });

  const NOW_ONLY_YOU = "Only you see this folder now. Sharing also shows its name to people who can open a project in it.";

  it("says that sharing from a folder only its owner sees shows its name, and makes it the org's", async () => {
    const dialog = shareFrom(folder("g", "Platform", { onlyMine: true }));
    expect(dialog).toHaveTextContent(NOW_ONLY_YOU);
    expect(dialog).not.toHaveTextContent("also see the folder’s name");
    fireEvent.click(box(dialog, "api"));
    fireEvent.click(confirm());
    await waitFor(() => expect(state.updateAsync).toHaveBeenCalledOnce());
    const [request] = state.updateAsync.mock.calls[0];
    expect(request).toMatchObject({ visibility: ResourceVisibility.ORG, shareProjectIds: ["api"] });
    expect(request.folderRules).toBe(true);
  });

  it("does not say it of a folder the org already sees", () => {
    expect(shareFrom(folder("g", "Platform"))).not.toHaveTextContent("Only you see this folder");
  });

  it("shares each project by itself for someone who can't edit the folder, and says which were not", async () => {
    state.share.mockImplementation(async (id: string) => {
      if (id === "web") throw new ConnectError("the project is being deleted", Code.FailedPrecondition);
    });
    const dialog = shareFrom(folder("g", "Platform", { canEdit: false, createdBy: "sam" }));
    fireEvent.click(box(dialog, "api"));
    fireEvent.click(box(dialog, "web"));
    fireEvent.click(confirm());
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("Shared: api. Not shared: web. the project is being deleted");
    expect(state.share.mock.calls.map(([id]) => id)).toEqual(["api", "web"]);
    expect(state.updateAsync).not.toHaveBeenCalled();
  });

  it("asks to try again when the folder changed underneath", async () => {
    state.updateAsync.mockRejectedValue(new ConnectError("the folder changed while you were editing it; try again", Code.Aborted));
    const dialog = shareFrom(folder("g", "Platform"));
    fireEvent.click(box(dialog, "api"));
    fireEvent.click(confirm());
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("The folder changed while you were sharing it. Check the list and try again.");
  });

  it("has nothing to confirm where none of their projects in it is private", () => {
    const dialog = shareFrom(folder("g", "Platform", { members: ["docs"] }));
    expect(within(dialog).getByTestId("share-folder-none")).toHaveTextContent("You have no private projects in this folder.");
    expect(screen.queryByTestId("share-folder-confirm")).toBeNull();
    expect(dialog).not.toHaveTextContent("Members can see");
  });
});

const editor = (group: ScopeGroup | null) => render(<GroupEditorDialog group={group} onClose={() => {}} />);
const member = (name: string) => within(screen.getByTestId("group-editor-members")).getByText(name);
const save = () => fireEvent.click(screen.getByTestId("group-editor-save"));

describe("the folder editor", () => {
  it("omits membership on a rename after a query refresh adds a project", () => {
    const opened = folder("g", "Platform");
    state.groups = [opened];
    const view = editor(opened);
    fireEvent.change(screen.getByTestId("group-editor-name"), { target: { value: "Infra" } });
    state.groups = [folder("g", "Platform", { members: ["api", "web", "sams-cli"] })];
    view.rerender(<GroupEditorDialog group={opened} onClose={() => {}} />);
    save();
    const [request] = state.update.mock.calls[0];
    expect(request.name).toBe("Infra");
    expect(request.members).toBeUndefined();
    // An omitted replacement leaves the newly readable project in the folder.
    expect(request.members?.projectIds ?? state.groups[0].memberIds).toContain("sams-cli");
  });

  it.each([true, false])("reconciles member edits with refreshed additions and removals (editor: %s)", (canEdit) => {
    const opened = folder("g", "Platform", { canEdit });
    state.groups = [opened];
    const view = editor(opened);
    fireEvent.click(member("web"));
    fireEvent.click(member("notes"));
    state.groups = [folder("g", "Platform", { canEdit, members: ["web", "docs"] })];
    view.rerender(<GroupEditorDialog group={opened} onClose={() => {}} />);
    save();
    const [request] = state.update.mock.calls[0];
    expect(request.members.projectIds).toEqual(["docs", "notes"]);
  });

  it("has a name and projects, and no access setting or tag rule", () => {
    state.groups = [folder("g", "Platform")];
    editor(state.groups[0]);
    const dialog = screen.getByRole("dialog", { name: /Edit folder/ });
    expect(within(dialog).queryAllByRole("radio")).toEqual([]);
    expect(dialog).not.toHaveTextContent(/who sees it|just me|tag rule|added later/i);
    expect(dialog).toHaveTextContent("Only a project’s owner can put it in a folder, and it is in one folder at a time.");
    // Only the person's own projects are offered.
    expect(within(screen.getByTestId("group-editor-members")).queryByText("sams-cli")).toBeNull();
  });

  it("creates an org folder that never shares what is added to it", () => {
    editor(null);
    fireEvent.change(screen.getByTestId("group-editor-name"), { target: { value: "Platform" } });
    fireEvent.click(member("api"));
    save();
    expect(screen.getByRole("dialog")).not.toHaveTextContent("Only you see this folder");
    const [request] = state.create.mock.calls[0];
    expect(request).toMatchObject({ orgId: "org", name: "Platform", visibility: ResourceVisibility.ORG, memberProjectIds: ["api"] });
    expect(request.folderRules).toBe(true);
    expect(request.shareAddedProjects).toBe(false);
    expect(request.shareProjectIds).toEqual([]);
  });

  it("saves a folder that had sharing-what-is-added on with it off", () => {
    state.groups = [folder("g", "Platform", { sharesAdded: true })];
    editor(state.groups[0]);
    fireEvent.change(screen.getByTestId("group-editor-name"), { target: { value: "Infra" } });
    save();
    const [request] = state.update.mock.calls[0];
    expect(request).toMatchObject({ groupId: "g", name: "Infra" });
    expect(request.folderRules).toBe(true);
    expect(request.shareAddedProjects).toBe(false);
    expect(request.shareProjectIds).toEqual([]);
  });

  it("says only you see a private folder, and saving it leaves it that way", () => {
    state.groups = [folder("g", "Mine", { onlyMine: true })];
    editor(state.groups[0]);
    const dialog = screen.getByRole("dialog", { name: /Edit folder/ });
    expect(dialog).toHaveTextContent("Only you see this folder.");
    expect(dialog).not.toHaveTextContent("also see the folder’s name");
    expect(within(dialog).queryAllByRole("radio")).toEqual([]);
  });

  it.each([
    { change: "renaming it", act: () => fireEvent.change(screen.getByTestId("group-editor-name"), { target: { value: "Still mine" } }) },
    { change: "adding a project", act: () => fireEvent.click(member("notes")) },
  ])("sends no visibility for a private folder, $change", ({ act }) => {
    state.groups = [folder("g", "Mine", { onlyMine: true })];
    editor(state.groups[0]);
    act();
    save();
    const [request] = state.update.mock.calls[0];
    expect(request.visibility).toBeUndefined();
    expect(request.folderRules).toBe(true);
    expect(request.shareAddedProjects).toBe(false);
  });

  it("sends only the projects for someone adding their own to a folder they can't edit", () => {
    state.groups = [folder("g", "Sam's", { members: ["sams-cli"], canEdit: false, createdBy: "sam" })];
    editor(state.groups[0]);
    const dialog = screen.getByRole("dialog", { name: /Your projects in Sam's/ });
    expect(within(dialog).queryByTestId("group-editor-name")).toBeNull();
    expect(within(dialog).queryByTestId("group-editor-delete")).toBeNull();
    expect(within(dialog).getByTestId("group-editor-also-here")).toHaveTextContent("Also in this folder: sams-cli.");
    fireEvent.click(member("api"));
    save();
    const [request] = state.update.mock.calls[0];
    expect(request.folderRules).toBe(true);
    expect(request.members.projectIds).toEqual(["sams-cli", "api"]);
    for (const field of ["name", "visibility", "shareAddedProjects"]) expect(request[field]).toBeUndefined();
    expect(request.shareProjectIds).toEqual([]);
  });

  it("says which folder a project would move out of", () => {
    state.groups = [folder("web", "Web", { members: ["web"] }), folder("g", "Platform", { members: ["api"] })];
    editor(state.groups[1]);
    expect(screen.getByTestId("group-editor-note-web")).toHaveTextContent("In Web");
    fireEvent.click(member("web"));
    expect(screen.getByTestId("group-editor-note-web")).toHaveTextContent("Moves out of Web");
  });

  it("shows the server's refusal, as an older server's to a member", () => {
    state.createError = new ConnectError("only an org owner or admin can share a group with the organization", Code.PermissionDenied);
    editor(null);
    expect(screen.getByRole("alert")).toHaveTextContent("only an org owner or admin can share a group with the organization");
  });
});

/** What a person reads, and what is read to them. */
function words(): string {
  const labels = [...document.body.querySelectorAll("[aria-label],[title],[placeholder]")].flatMap((el) =>
    ["aria-label", "title", "placeholder"].map((name) => el.getAttribute(name) ?? ""),
  );
  return [document.body.textContent ?? "", ...labels].join(" | ");
}

describe("two folders with one name", () => {
  it("show who made each", () => {
    state.groups = [folder("mine", "Platform"), folder("sams", "Platform", { createdBy: "sam", canEdit: false })];
    render(<ScopeSwitcherDialog open onClose={() => {}} pathname="/" />);
    expect(screen.getByTestId("scope-group-creator-mine")).toHaveTextContent("by you");
    expect(screen.getByTestId("scope-group-creator-sams")).toHaveTextContent("by Sam");
  });
});

describe("the word on screen is folder", () => {
  const folders = () => [folder("g", "Platform", { sharesAdded: true }), folder("s", "Design", { members: ["sams-cli"], canEdit: false, createdBy: "sam" })];

  it("in the switcher", () => {
    state.groups = folders();
    render(<ScopeSwitcherDialog open onClose={() => {}} pathname="/" />);
    expect(screen.getByText("Folders")).toBeInTheDocument();
    expect(words()).not.toMatch(/\bgroups?\b/i);
  });

  it.each([
    { which: "a new folder", at: -1 },
    { which: "a folder to edit", at: 0 },
    { which: "someone else's folder", at: 1 },
  ])("in the editor, for $which", ({ at }) => {
    state.groups = folders();
    editor(at < 0 ? null : state.groups[at]);
    save();
    expect(words()).not.toMatch(/\bgroups?\b/i);
  });

  it("in the folder's Share dialog", () => {
    shareFrom(folder("g", "Platform"));
    expect(words()).not.toMatch(/\bgroups?\b/i);
  });

  it("in the nav's list of the folder's projects", () => {
    state.groups = folders();
    const shell = { lens: { kind: "group", groupId: "g" }, catalog: state.catalog, mode: "many", ids: [] } as never;
    render(<ScopeNavSection shell={shell} pathname="/" onNavigate={() => {}} />);
    expect(screen.getByRole("button", { name: "Edit Platform" })).toBeInTheDocument();
    expect(words()).not.toMatch(/\bgroups?\b/i);
  });
});
