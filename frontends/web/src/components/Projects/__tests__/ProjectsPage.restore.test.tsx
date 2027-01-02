// Copyright (c) 2026 Reliant Labs

/**
 * Restoring a deleted project from the Projects page, on the real hooks over a
 * mock server: "Recently deleted" lists the projects ListDeletedProjects
 * answers, to whoever it answers them, each with Restore; a restore re-reads
 * projects and chats and says what came back and what didn't; a refusal is
 * shown in the server's words and the row stays. A server without the rpc
 * means no section. Adding the folder of a deleted project points here rather
 * than at a command.
 */

import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";

import { HostedAppsState, ProjectAppDeletionStatus, ProjectSchema, type Project } from "@/gen/reliant/v1/project_pb";
import { chatServiceKeys } from "@/hooks/chat-service-hooks_gen";
import { triggerServiceKeys } from "@/hooks/trigger-service-hooks_gen";
import { createProjectFromRepo, createProjectWithResult } from "@/hooks/project-queries";
import { CHAT_LISTS_KEY } from "@/lib/chatListRecovery";
import { setTransport } from "@/lib/connect";
import { queryClient } from "@/lib/query-client";
import { mockTransport, renderWithTransport, type MockHandlers } from "@/lib/test-utils";
import type { WireHostedApp } from "@/services/projects/catalog";
import { useAuthStore } from "@/store/authStore";

const state = vi.hoisted(() => ({
  authority: "member" as "admin" | "member" | "unknown",
  toastError: vi.fn(),
  search: {} as Record<string, unknown>,
}));

vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  useNavigate: () => vi.fn(),
  useSearch: () => state.search,
  useLocation: () => ({ pathname: "/projects" }),
  Link: ({ to, children, ...rest }: { to: string; children: ReactNode }) => (
    <a href={to} {...rest}>
      {children}
    </a>
  ),
}));
vi.mock("@/lib/toast-manager", () => ({ toast: { success: vi.fn(), error: state.toastError, info: vi.fn(), warning: vi.fn(), loading: vi.fn(), dismiss: vi.fn() } }));
vi.mock("@/hooks/sidebar-project-queries", () => ({
  useSidebarProjectPrefs: () => ({
    prefs: { pinned: new Set(), hidden: new Set(), showAll: false },
    writable: true,
    loadFailed: false,
    retry: vi.fn(),
    setPinned: vi.fn(),
    setHidden: vi.fn(),
    setHiddenMany: vi.fn(),
    setShowAll: vi.fn(),
  }),
}));
vi.mock("../../Forge/orgAuthority", () => ({ useOrgAuthority: () => state.authority }));
vi.mock("@/hooks/useOrgs", () => ({ useActiveOrg: () => ({ orgs: [{ id: "org-1", name: "Acme" }], active: { id: "org-1", name: "Acme" } }) }));
vi.mock("@/hooks/useDaemonStatus", () => ({ useDaemonStatus: () => ({ daemons: [] }) }));
vi.mock("@/store/addProjectDialogStore", () => ({ openAddProject: vi.fn() }));
vi.mock("../../Layout/AreaShell", () => ({ AreaShell: ({ children }: { children: ReactNode }) => <>{children}</> }));
vi.mock("../../OnboardingFlow/useChatSetup", () => ({ useChatSetup: () => "ready" }));
vi.mock("../../Apps/startBuilding", () => ({ useStartBuildingApp: () => vi.fn() }));
vi.mock("@/hooks/useGoToBilling", () => ({ useGoToBilling: () => () => {} }));
vi.mock("@/lib/auth/use-auth", () => ({ useAuthIdentity: () => null }));
vi.mock("@/hooks/useOnboardingQueries", () => ({ useDaemonList: () => ({ data: [] }) }));
vi.mock("../../Forge/Console/ProjectsOverview", () => ({ ProjectsOverview: () => null }));
vi.mock("../../Layout/sidebar/shellProject", () => ({ useShellSeveral: () => ({ mode: null, rows: [] }) }));
vi.mock("../../Apps/WaitingOnBillingCard", () => ({ WaitingOnBillingCard: () => null }));
vi.mock("@/hooks/apps-queries", () => ({ useApps: () => ({ apps: [], loading: false }), useOrgEnvironments: () => ({ data: undefined }) }));
vi.mock("../MergeProjectsDialog", () => ({ MergeProjectsDialog: () => null }));
vi.mock("../BulkDeleteDialog", () => ({ BulkDeleteDialog: () => null }));

import { ProjectsBody } from "../ProjectsPage";

const WEB_REFUSAL =
  "You deleted a project that uses this folder or repository. Restore it from Recently deleted on the Projects page, or add it again once it is deleted for good, 7 days after you deleted it.";

const live = (id: string) => create(ProjectSchema, { id, name: id, path: `/home/me/${id}`, lastActive: "2026-03-01T00:00:00Z", orgId: "org-1" });
const deleted = (id: string) =>
  create(ProjectSchema, { id, name: id, path: `/home/me/code/${id}`, orgId: "org-1", deleteAfter: "2026-03-09T12:00:00Z", deletedByUserId: "me" });

function hosted(name: string, over: Partial<WireHostedApp> = {}): WireHostedApp {
  return { name, createdAt: "2026-01-01T00:00:00Z", environments: [], hasStaticSite: false, sources: [], warning: "", ...over };
}

/** The server: what is listed, what is deleted, and every call made for each. */
const server = {
  projects: [] as Project[],
  deleted: [] as Project[],
  apps: [] as WireHostedApp[],
  listDeleted: vi.fn(),
  restore: vi.fn(),
};

/** RestoreProject's usual answer: the project is listed again. */
function comesBack(extra: { triggersResumed?: number; appDeletions?: { app: string; status: ProjectAppDeletionStatus; message?: string }[] } = {}) {
  return (id: string) => {
    const project = server.deleted.find((p) => p.id === id)!;
    server.deleted = server.deleted.filter((p) => p.id !== id);
    server.projects = [...server.projects, live(project.id)];
    return { project: live(project.id), ...extra };
  };
}

let restoreAnswer: (id: string) => unknown;

function handlers(over: MockHandlers = {}): MockHandlers {
  return {
    "ProjectService.ListProjectsWithApps": () => ({
      orgId: "org-1",
      hostedAppsState: HostedAppsState.OK,
      projects: server.projects.map((project) => ({ project, repos: [], apps: [], checkouts: [] })),
      unlinkedApps: server.apps,
    }),
    "ProjectService.ListDeletedProjects": (req) => {
      server.listDeleted(req);
      return { projects: server.deleted };
    },
    "ProjectService.RestoreProject": (req) => {
      const { projectId } = req as { projectId: string };
      server.restore(projectId);
      return restoreAnswer(projectId);
    },
    ...over,
  };
}

const renderPage = (over: MockHandlers = {}) => renderWithTransport(<ProjectsBody />, { transport: mockTransport(handlers(over)), queryClient });

const section = () => screen.queryByTestId("projects-section-recently_deleted");
const deletedRows = () => screen.queryAllByTestId("projects-deleted-project");
const listedKeys = () => screen.queryAllByTestId("projects-row").map((row) => row.getAttribute("data-row-key"));
async function openRecentlyDeleted() {
  fireEvent.click(await screen.findByTestId("projects-section-recently_deleted-toggle"));
}
const restoreButton = (name: string) => screen.getByRole("button", { name: `Restore ${name}` });

beforeEach(() => {
  queryClient.clear();
  vi.clearAllMocks();
  useAuthStore.setState({ session: { access_token: "t" } as never });
  state.authority = "member";
  state.search = {};
  server.projects = [live("shop")];
  server.deleted = [deleted("notes")];
  server.apps = [];
  restoreAnswer = comesBack();
});

afterEach(() => {
  cleanup();
  setTransport(null);
  queryClient.clear();
});

describe("Recently deleted projects", () => {
  it("shows a plain member their deleted project with Restore and its date, and no apps", async () => {
    server.apps = [hosted("legacy-storefront", { purgeAfter: "2026-03-08T12:00:00Z" })];
    renderPage();
    await openRecentlyDeleted();
    expect(screen.getByTestId("projects-section-recently_deleted-toggle")).toHaveTextContent("Recently deleted(1)");
    const [row] = deletedRows();
    expect(row).toHaveTextContent("notes");
    expect(row).toHaveTextContent(/Deleted for good after .*Mar.*9.*2026/);
    expect(row).toHaveTextContent("~/code/notes");
    expect(within(row).getByRole("button", { name: "Restore notes" })).toBeEnabled();
    expect(screen.queryByTestId("projects-deleted-row")).not.toBeInTheDocument();
    // Purging ones can't be restored, so they are not asked for.
    expect(server.listDeleted).toHaveBeenCalledWith(expect.objectContaining({ includePurging: false }));
  });

  it("lists projects before scheduled apps for an owner or admin, who keeps the apps and their purge dates", async () => {
    state.authority = "admin";
    server.apps = [hosted("legacy-storefront", { purgeAfter: "2026-03-08T12:00:00Z" })];
    renderPage();
    await openRecentlyDeleted();
    const project = await screen.findByTestId("projects-deleted-project");
    const app = screen.getByTestId("projects-deleted-row");
    expect(app).toHaveTextContent(/Purged after .*Mar.*8.*2026/);
    expect(project.compareDocumentPosition(app) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(screen.getByTestId("projects-section-recently_deleted-toggle")).toHaveTextContent("Recently deleted(2)");
  });

  it("is searched with the page, and a search that only finds a deleted project found something", async () => {
    server.deleted = [deleted("notes"), deleted("ledger")];
    renderPage();
    await screen.findByTestId("projects-section-recently_deleted");
    fireEvent.change(screen.getByTestId("projects-search"), { target: { value: "ledger" } });
    expect(deletedRows().map((row) => row.getAttribute("data-row-key"))).toEqual(["ledger"]);
    expect(screen.queryByTestId("projects-no-match")).not.toBeInTheDocument();
    fireEvent.change(screen.getByTestId("projects-search"), { target: { value: "zzz" } });
    expect(section()).not.toBeInTheDocument();
    expect(screen.getByTestId("projects-no-match")).toBeInTheDocument();
  });

  it("is there for a person whose only project was just deleted, beside the empty list", async () => {
    server.projects = [];
    renderPage();
    await openRecentlyDeleted();
    expect(screen.getByTestId("projects-empty")).toBeInTheDocument();
    expect(restoreButton("notes")).toBeInTheDocument();
  });

  it("is on the page, with the bulk bar, when a link opens the apps without a project", async () => {
    const scrolled = vi.fn();
    Element.prototype.scrollIntoView = scrolled;
    state.authority = "admin";
    state.search = { browse: 1, section: "apps" };
    server.apps = [hosted("spike-03")];
    renderPage();
    await screen.findByTestId("projects-section-recently_deleted-toggle");
    expect(screen.getByTestId("projects-section-apps")).toHaveAttribute("data-open", "true");
    expect(listedKeys()).toEqual(["shop", "app:spike-03"]);
    const heading = screen.getByRole("heading", { name: /^Apps without a project/ });
    expect(scrolled.mock.contexts).toEqual([heading]);
    // It lands below the sticky bar, not under it.
    expect(heading).toHaveClass("scroll-mt-20");
    fireEvent.click(screen.getByTestId("projects-section-apps-select"));
    expect(screen.getByTestId("projects-bulk-bar")).toHaveClass("sticky");
    expect(screen.getByTestId("projects-bulk-delete")).toHaveTextContent("Delete 1");
  });

  it("restores once, disables the button meanwhile, then re-reads projects and chats", async () => {
    let answer!: () => void;
    const back = comesBack({ triggersResumed: 2 });
    restoreAnswer = (id) => new Promise((resolve) => (answer = () => resolve(back(id))));
    const cached = [[...CHAT_LISTS_KEY, "*all-projects*", "*no-org*"], chatServiceKeys.all, triggerServiceKeys.all];
    for (const key of cached) queryClient.setQueryData(key, {});
    renderPage();
    await openRecentlyDeleted();

    fireEvent.click(restoreButton("notes"));
    await waitFor(() => expect(server.restore).toHaveBeenCalledTimes(1));
    expect(restoreButton("notes")).toBeDisabled();
    fireEvent.click(restoreButton("notes"));
    for (const key of cached) expect(queryClient.getQueryState(key)?.isInvalidated).toBe(false);

    await act(async () => answer());
    await waitFor(() => expect(listedKeys()).toContain("notes"));
    expect(server.restore).toHaveBeenCalledTimes(1);
    expect(server.listDeleted).toHaveBeenCalledTimes(2);
    expect(section()).not.toBeInTheDocument();
    for (const key of cached) expect(queryClient.getQueryState(key)?.isInvalidated).toBe(true);

    const notice = screen.getByTestId("projects-restored");
    expect(notice).toHaveTextContent("Restored notes");
    expect(notice).toHaveTextContent("Its chats and automations are back.");
    expect(notice).toHaveTextContent("2 automations the delete paused are on again.");
    await waitFor(() => expect(notice).toHaveFocus());
  });

  it("names an app whose purge has started as one that can't come back", async () => {
    restoreAnswer = comesBack({
      appDeletions: [
        { app: "storefront", status: ProjectAppDeletionStatus.CANCELLED },
        { app: "promo-2025", status: ProjectAppDeletionStatus.PURGE_STARTED, message: "the app's purge has begun; it cannot be brought back" },
      ],
    });
    renderPage();
    await openRecentlyDeleted();
    fireEvent.click(restoreButton("notes"));
    const notice = await screen.findByTestId("projects-restored");
    expect(notice).toHaveTextContent("promo-2025 can’t come back: its purge has already started.");
    expect(notice).toHaveTextContent("The deletion of storefront that came with the project is cancelled.");
    expect(notice).toHaveTextContent("Restoring doesn’t restart environments the delete stopped");
    expect(notice).toHaveTextContent("An app that was already purged is gone for good, and isn’t named here.");
  });

  it("keeps the row and shows the server's message when the restore is refused", async () => {
    restoreAnswer = () => {
      throw new ConnectError("the project is being deleted for good and can no longer be restored", Code.FailedPrecondition);
    };
    renderPage();
    await openRecentlyDeleted();
    fireEvent.click(restoreButton("notes"));
    expect(await screen.findByTestId("projects-restore-error")).toHaveTextContent(
      "the project is being deleted for good and can no longer be restored",
    );
    expect(deletedRows()).toHaveLength(1);
    expect(restoreButton("notes")).toBeEnabled();
    expect(screen.queryByTestId("projects-restored")).not.toBeInTheDocument();
    expect(server.listDeleted).toHaveBeenCalledTimes(1);
  });

  it("draws no section and asks once of a server that does not list deleted projects", async () => {
    const asked = vi.fn();
    renderPage({
      "ProjectService.ListDeletedProjects": () => {
        asked();
        throw new ConnectError("HTTP 404", Code.Unimplemented);
      },
    });
    await waitFor(() => expect(listedKeys()).toEqual(["shop"]));
    await waitFor(() => expect(asked).toHaveBeenCalledTimes(1));
    await act(async () => {
      await queryClient.invalidateQueries();
    });
    expect(asked).toHaveBeenCalledTimes(1);
    expect(section()).not.toBeInTheDocument();
    expect(screen.queryByTestId("projects-deleted-error")).not.toBeInTheDocument();
  });

  it("says so, with a retry, when the list fails any other way", async () => {
    let fail = true;
    renderPage({
      "ProjectService.ListDeletedProjects": () => {
        if (fail) throw new ConnectError("no permission to list", Code.PermissionDenied);
        return { projects: server.deleted };
      },
    });
    const banner = await screen.findByTestId("projects-deleted-error");
    fail = false;
    fireEvent.click(within(banner).getByRole("button", { name: "Try again" }));
    await screen.findByTestId("projects-section-recently_deleted");
    expect(screen.queryByTestId("projects-deleted-error")).not.toBeInTheDocument();
  });
});

describe("adding the folder or repository of a deleted project", () => {
  const refusal = () =>
    new ConnectError(
      `you deleted the project "notes" that uses this path or repository; it can be restored until 2026-03-09 12:00 UTC. Restore it ('reliant project restore p-1'), or delete it for good ('reliant project delete --now p-1'), to add it again`,
      Code.FailedPrecondition,
      new Headers({ "x-forge-error-reason": "project_scheduled_for_deletion" }),
    );
  const refusing = () => {
    throw refusal();
  };
  beforeEach(() => {
    setTransport(mockTransport({ "ProjectService.CreateProject": refusing, "ProjectService.CreateProjectFromRepo": refusing }));
  });

  it("points to Recently deleted, not a command, for a folder", async () => {
    await expect(createProjectWithResult({ name: "notes", path: "/home/me/code/notes" })).rejects.toMatchObject({
      rawMessage: WEB_REFUSAL,
      code: Code.FailedPrecondition,
    });
    expect(state.toastError).toHaveBeenCalledWith(expect.objectContaining({ message: WEB_REFUSAL }), { duration: 12_000 });
  });

  it("points there for a clone too", async () => {
    await expect(createProjectFromRepo({ cloneUrl: "https://github.com/acme/notes", daemonId: "d-1" })).rejects.toMatchObject({
      rawMessage: WEB_REFUSAL,
    });
  });
});
