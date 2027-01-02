// Copyright (c) 2026 Reliant Labs

/**
 * A FOLDER IS A SCOPE (folders, owner 2026-11-29):
 *
 *   - `?group=<id>` shows the group's projects as several, so every page
 *     across several (useShellSeveralApps: the aggregate Overview, Services, …)
 *     shows the group; `?tag=` shows the projects carrying it;
 *   - `?projects=<id>` beside it is one project zoomed into, the group kept;
 *   - the page bar of a folder has Share and Edit folder, which shows where
 *     the editor has something for the viewer (useCanEditFolder);
 *   - another surface's "+ New folder" opens the editor (reliant:open-group-editor).
 */

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, render as rtlRender, renderHook, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactElement, ReactNode } from "react";

import { ObsReadOnlyProvider } from "@/components/Forge/Observability/obsReadOnly";
import { requestGroupEditor } from "@/lib/groupEditorRequest";
import type { ScopeGroup } from "@/lib/projectGroups";
import type { ProjectCatalog, ProjectCatalogRow } from "@/services/projects/catalog";
import { useAddProjectDialogStore } from "@/store/addProjectDialogStore";
import type { Project } from "@/store/projectStore";

const state = vi.hoisted(() => ({
  groups: [] as ScopeGroup[],
  own: [] as Project[],
  navigate: vi.fn(),
  chat: undefined as { id: string; projectId: string; projectGroupId?: string } | undefined,
}));
vi.mock("../../shellScopeNav", () => ({ navigateWithShellScope: state.navigate, navigateWithLens: vi.fn() }));

const row = (id: string, tags: string[] = []): ProjectCatalogRow => ({
  kind: "project",
  key: id,
  name: id,
  activityAt: 0,
  project: { id, name: id, path: `/${id}`, is_git_repo: true, last_active: "", created_at: "", updated_at: "", is_forge: true, forge_project_name: id, tags } as Project,
  shared: false,
  repos: [],
  apps: [{ name: id, link: "source", state: "live", isStaticSite: false, environments: ["prod"] }],
  checkouts: [],
  hasCheckout: true,
});
const catalog: ProjectCatalog = {
  orgId: "org",
  hostedAppsState: "ok",
  rows: [row("forge", ["team:platform"]), row("reliant", ["team:platform"]), row("control-plane"), row("taskapp", ["team:mobile"])],
};

const group = (fields: Partial<ScopeGroup> & Pick<ScopeGroup, "id" | "name">): ScopeGroup => ({
  orgId: "org",
  createdBy: "me",
  visibility: "org",
  membership: "explicit",
  tagRule: [],
  memberIds: [],
  canEdit: true,
  ...fields,
});

vi.mock("../../../Projects/ProjectSelector", () => ({ useSelectorCatalog: () => ({ catalog, loading: false }) }));
vi.mock("@/hooks/project-group-queries", () => ({
  useProjectGroups: () => ({ groups: state.groups, available: true }),
  useProjectTagCounts: () => undefined,
}));
vi.mock("@/hooks/useOrgs", () => ({ useActiveOrg: () => ({ active: { id: "org", name: "Acme", role: "member" }, orgs: [{ id: "org", name: "Acme" }] }) }));
vi.mock("@/services/controlPlane/config", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/services/controlPlane/config")>()),
  hasControlPlane: true,
}));
vi.mock("@/hooks/project-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/project-queries")>()),
  useProjects: () => ({ projects: state.own, isLoading: false, error: null, refetch: vi.fn() }),
}));
// The blended Overview has its own tests (BlendedOverview.test.tsx): here, what the Home puts in its header.
vi.mock("../../../Forge/Workloads/blend/BlendedOverview", () => ({
  BlendedOverviewPage: ({ headerActions }: { headerActions?: ReactNode }) => <div data-testid="blended-overview">{headerActions}</div>,
}));
// The Share dialog has its own tests (folders.test.tsx): here, what opens it.
vi.mock("../../../Sharing/ShareDialog", () => ({
  ShareDialog: ({ target }: { target: { group?: { id: string } } }) => <div data-testid="share-dialog" data-folder={target.group?.id} />,
}));
vi.mock("@/hooks/project-group-service-hooks_gen", () => {
  const mutation = () => ({ mutate: vi.fn(), isPending: false, error: null });
  return { useCreateProjectGroup: mutation, useUpdateProjectGroup: mutation, useDeleteProjectGroup: mutation };
});
vi.mock("@/hooks/chat-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/chat-queries")>()),
  useChat: (chatId?: string) => ({ data: state.chat && state.chat.id === chatId ? state.chat : undefined }),
}));
vi.mock("@/hooks/sidebar-project-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/sidebar-project-queries")>()),
  useSidebarProjectPrefs: () => ({ prefs: { filter: [], pinned: new Set(), hidden: new Set(), showUngrouped: false, defaultScope: "" }, writable: true, loadFailed: false }),
}));

const { useShellProject, usePublishShellScope } = await import("../../sidebar/shellProject");
const { ProjectsOverview } = await import("../../../Forge/Console/ProjectsOverview");
const { useShellSeveralApps } = await import("../../../Forge/Console/severalProjects");
const { resetShellScopeForTests, useShellChatScope } = await import("@/lib/urlState/shellScopeStore");
const { ScopeSwitcherPanel } = await import("../ScopeSwitcher");
const { useScopeActions } = await import("../scopeActions");
const { GroupEditActions } = await import("../GroupEditActions");
const { ScopeBreadcrumb } = await import("../ScopeBreadcrumb");
const { GroupEditor, GroupEditorDialog } = await import("../GroupEditor");
const { closeGroupEditor, useGroupEditorStore } = await import("../groupEditorStore");

/** The editor reads the project list (react-query) through the scope's moves. */
function render(ui: ReactElement) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, enabled: false } } });
  return rtlRender(<QueryClientProvider client={client}>{ui}</QueryClientProvider>);
}

const platform = group({ id: "g-platform", name: "Platform", memberIds: ["forge", "reliant", "control-plane"] });

/** The nav on screen (it publishes its scope), and an aggregate page under it. */
function useShellAndPage(search: Record<string, unknown>) {
  const shell = useShellProject("/forge/p/forge", search);
  usePublishShellScope(shell, search);
  return { shell, several: useShellSeveralApps() };
}

beforeEach(() => {
  state.groups = [platform];
  state.own = [];
  state.chat = undefined;
  resetShellScopeForTests();
});
afterEach(() => {
  cleanup();
  closeGroupEditor();
  useAddProjectDialogStore.getState().closeAddProject();
  resetShellScopeForTests();
});

describe("adding a project from the scope switcher", () => {
  it("opens the shared Add project dialog even when search has no matches", () => {
    const close = vi.fn();
    render(<ScopeSwitcherPanel pathname="/" onClose={close} />);
    fireEvent.change(screen.getByRole("combobox", { name: "Switch scope" }), { target: { value: "no such project" } });
    expect(screen.getByText(/Nothing matches/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Add project" }));
    expect(close).toHaveBeenCalledOnce();
    expect(useAddProjectDialogStore.getState()).toMatchObject({ isOpen: true, method: null });
  });

  it("does not start creation on a public read-only host", () => {
    render(
      <ObsReadOnlyProvider value={{ readOnly: true, unavailableReason: "Read-only demo" }}>
        <ScopeSwitcherPanel pathname="/" onClose={vi.fn()} />
      </ObsReadOnlyProvider>,
    );
    const add = screen.getByRole("button", { name: "Add project" });
    expect(add).toBeDisabled();
    expect(add).toHaveAttribute("title", "Read-only demo");
    fireEvent.click(add);
    expect(useAddProjectDialogStore.getState().isOpen).toBe(false);
  });
});

describe("a folder scope", () => {
  it("opens a project's service destination without a lens", () => {
    const client = new QueryClient({ defaultOptions: { queries: { enabled: false } } });
    const { result } = renderHook(() => useScopeActions("/forge/p/forge/services"), {
      wrapper: ({ children }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>,
    });
    act(() => result.current.zoomInto(row("forge"), "/forge/p/forge/prod/service/api"));
    expect(state.navigate).toHaveBeenLastCalledWith(undefined, { to: "/forge/p/forge/prod/service/api" });
  });

  it.each([{ group: "empty" }, { group: "deleted" }, { tag: "team:missing" }])("keeps an empty lens distinct from All (%j)", (search) => {
    state.groups = [group({ id: "empty", name: "Empty" })];
    const { result } = renderHook(() => {
      const { shell } = useShellAndPage(search);
      return { shell, chatScope: useShellChatScope() };
    });
    expect(result.current.shell.mode).toBe("many");
    expect(result.current.shell.ids).toEqual([]);
    expect(result.current.chatScope).toBe("projects:");
  });

  it("lets an org with no folders create its first from the switcher", () => {
    state.groups = [];
    render(<ScopeSwitcherPanel pathname="/" onClose={() => {}} />);
    expect(screen.getByText("Folders")).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("scope-new-group"));
    expect(useGroupEditorStore.getState().target).toMatchObject({ mode: "new" });
  });

  it("shows the folder's projects as several, and feeds the pages across them", () => {
    const { result } = renderHook(() => useShellAndPage({ group: "g-platform" }));
    expect(result.current.shell.mode).toBe("many");
    expect(result.current.shell.ids).toEqual(["forge", "reliant", "control-plane"]);
    expect(result.current.shell.lensName).toBe("Platform");
    expect(result.current.several).toEqual({
      mode: "many",
      apps: [
        { key: "forge", name: "forge", app: "forge", deployed: true, path: "/forge" },
        { key: "reliant", name: "reliant", app: "reliant", deployed: true, path: "/reliant" },
        { key: "control-plane", name: "control-plane", app: "control-plane", deployed: true, path: "/control-plane" },
      ],
    });
  });

  it("a tag shows the projects carrying it", () => {
    const { result } = renderHook(() => useShellAndPage({ tag: "team:platform" }));
    expect(result.current.shell.mode).toBe("many");
    expect(result.current.several?.apps.map((app) => app.key)).toEqual(["forge", "reliant"]);
  });

  it("wins over a ?projects= of several in the same URL", () => {
    const { result } = renderHook(() => useShellAndPage({ group: "g-platform", projects: "taskapp,forge" }));
    expect(result.current.shell.ids).toEqual(["forge", "reliant", "control-plane"]);
  });

  it("?projects=<id> beside it is one project zoomed into, the folder kept for the way back", () => {
    const { result } = renderHook(() => useShellAndPage({ group: "g-platform", projects: "control-plane" }));
    expect(result.current.shell.mode).toBe("one");
    expect(result.current.shell.projectId).toBe("control-plane");
    expect(result.current.shell.lens).toEqual({ kind: "group", groupId: "g-platform" });
    expect(result.current.several).toBeNull();
  });

  it("old ?projects= URLs read as before", () => {
    const { result } = renderHook(() => useShellAndPage({ projects: "forge,taskapp" }));
    expect(result.current.shell.lens).toBeNull();
    expect(result.current.several?.apps.map((app) => app.key)).toEqual(["forge", "taskapp"]);
  });
});

describe("a folder chat lives under its folder (owner, 2026-12-16)", () => {
  /** The nav on a chat's page. */
  function onChat(search: Record<string, unknown> = {}) {
    return renderHook(() => {
      const shell = useShellProject("/c/chat-g", search);
      usePublishShellScope(shell, search);
      return { shell };
    }).result;
  }

  it("opening it shows its folder's lens, not its primary project", () => {
    state.chat = { id: "chat-g", projectId: "control-plane", projectGroupId: "g-platform" };
    const result = onChat();
    expect(result.current.shell.mode).toBe("many");
    expect(result.current.shell.lens).toEqual({ kind: "group", groupId: "g-platform" });
    expect(result.current.shell.lensName).toBe("Platform");
    expect(result.current.shell.ids).toEqual(["forge", "reliant", "control-plane"]);
  });

  it("a chat of one project still shows its project", () => {
    state.chat = { id: "chat-g", projectId: "control-plane" };
    const result = onChat();
    expect(result.current.shell.mode).toBe("one");
    expect(result.current.shell.projectId).toBe("control-plane");
    expect(result.current.shell.lens).toBeNull();
  });

  it("a folder the viewer no longer sees falls back to the primary project", () => {
    state.chat = { id: "chat-g", projectId: "control-plane", projectGroupId: "g-deleted" };
    const result = onChat();
    expect(result.current.shell.mode).toBe("one");
    expect(result.current.shell.projectId).toBe("control-plane");
    expect(result.current.shell.lens).toBeNull();
  });

  it("a scope or lens the URL names stays, as for any chat opened within it", () => {
    state.chat = { id: "chat-g", projectId: "control-plane", projectGroupId: "g-platform" };
    expect(onChat({ projects: "all" }).current.shell.mode).toBe("all");
    const one = onChat({ projects: "taskapp" }).current.shell;
    expect(one.mode).toBe("one");
    expect(one.projectId).toBe("taskapp");
    expect(one.lens).toBeNull();
    expect(onChat({ tag: "team:mobile" }).current.shell.lens).toEqual({ kind: "tag", tags: ["team:mobile"] });
  });
});

describe("the switcher's needs-you dots", () => {
  it("counts a folder chat toward its folder, never its primary project", async () => {
    const { chatKeys } = await import("@/hooks/chat-queries");
    const client = new QueryClient({ defaultOptions: { queries: { retry: false, enabled: false } } });
    const waiting = (id: string, projectId: string, projectGroupId?: string) => ({
      id,
      projectId,
      projectGroupId,
      title: id,
      state: 0,
      unread: true,
      createdAt: "2024-01-01T00:00:00.000Z",
      updatedAt: "2024-01-01T00:00:00.000Z",
    });
    client.setQueryData(chatKeys.list(null), {
      chats: [waiting("on-group", "control-plane", "g-platform"), waiting("one", "forge"), waiting("two", "forge")],
      lastUserUpdateSequence: 0,
      mainWorktrees: [],
    });
    rtlRender(
      <QueryClientProvider client={client}>
        <ScopeSwitcherPanel pathname="/" onClose={() => {}} />
      </QueryClientProvider>,
    );
    expect(screen.getByTestId("scope-group-needs-you-g-platform")).toHaveAccessibleName("A chat needs you");
    expect(screen.getByTestId("scope-project-needs-you-forge")).toHaveAccessibleName("2 chats need you");
    expect(screen.queryByTestId("scope-project-needs-you-control-plane")).toBeNull();
  });
});

describe("a folder's page bar", () => {
  function onFolder(fields: Partial<ScopeGroup>) {
    state.groups = [{ ...platform, ...fields }];
    renderHook(() => useShellAndPage({ group: "g-platform" }));
    return render(<GroupEditActions />);
  }

  it("has Share, which opens the Share dialog on the folder", () => {
    onFolder({});
    fireEvent.click(screen.getByRole("button", { name: "Share Platform" }));
    expect(screen.getByTestId("share-dialog")).toHaveAttribute("data-folder", "g-platform");
  });

  it("has Share in the folder's own menu too, where a phone's bar has no room for the button", () => {
    renderHook(() => useShellAndPage({ group: "g-platform" }));
    render(<ScopeBreadcrumb app="forge" page={{ kind: "overview" }} env="prod" crumbs={[]} across pathname="/forge/p/forge" />);
    fireEvent.click(screen.getByTestId("scope-crumb-lens"));
    fireEvent.click(screen.getByTestId("scope-crumb-share-group"));
    expect(screen.getByTestId("share-dialog")).toHaveAttribute("data-folder", "g-platform");
  });

  it("shows Edit folder to someone who may rename it", () => {
    onFolder({ canEdit: true });
    fireEvent.click(screen.getByRole("button", { name: "Edit folder" }));
    expect(useGroupEditorStore.getState().target).toMatchObject({ mode: "edit", group: { id: "g-platform" } });
  });

  it("shows it to someone who may not, while they have projects of their own to add", () => {
    state.own = [{ ...row("forge").project, org_id: "org" } as Project];
    onFolder({ canEdit: false });
    expect(screen.getByTestId("scope-edit-group")).toBeInTheDocument();
  });

  it("and hides it from someone with none", () => {
    onFolder({ canEdit: false });
    expect(screen.queryByTestId("scope-edit-group")).toBeNull();
    expect(screen.getByTestId("scope-share-group")).toBeInTheDocument();
  });

  it("is on the Projects page's Home of a folder too", () => {
    renderHook(() => useShellAndPage({ group: "g-platform" }));
    render(<ProjectsOverview />);
    const home = screen.getByTestId("blended-overview");
    expect(home).toContainElement(screen.getByRole("button", { name: "Share Platform" }));
    expect(home).toContainElement(screen.getByRole("button", { name: "Edit folder" }));
  });

  it("says what is missing when the person tries to save an empty folder", () => {
    render(<GroupEditorDialog group={null} onClose={() => {}} />);
    expect(screen.queryByText("Give the folder a name.")).toBeNull();
    fireEvent.click(screen.getByTestId("group-editor-save"));
    expect(screen.getByText("Give the folder a name.")).toBeInTheDocument();
    expect(screen.getByText("Pick at least one project.")).toBeInTheDocument();
  });
});

describe("another surface's + New folder", () => {
  it("opens the mounted editor, which answers the request", () => {
    render(<GroupEditor />);
    const onCreated = vi.fn();
    let opened = false;
    act(() => {
      opened = requestGroupEditor({ onCreated });
    });
    expect(opened).toBe(true);
    expect(useGroupEditorStore.getState().target).toEqual({ mode: "new", onCreated });
    expect(screen.getByTestId("group-editor")).toBeInTheDocument();
  });
});
