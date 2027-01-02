// Copyright (c) 2026 Reliant Labs

/**
 * Only an org owner or admin deletes an app. A member's delete dialog says the
 * apps stay and where each goes; a project holding nothing but such an app is
 * offered no delete; and the notice after a delete names the app's new
 * project and opens it.
 */

import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { ProjectAppDeletionStatus } from "@/gen/reliant/v1/project_pb";
import { announceDelete, keptAppsHome, keptAppsNotice } from "@/hooks/project-queries";
import type { AppChipModel, ProjectCatalog, ProjectCatalogRow } from "@/services/projects/catalog";
import type { Project } from "@/store/projectStore";

const state = vi.hoisted(() => ({
  catalog: undefined as ProjectCatalog | undefined,
  authority: "member" as "member" | "admin",
  chats: [] as { projectId: string }[] | undefined,
  archived: [] as { projectId: string }[],
  moreArchived: false,
  triggers: [] as unknown[],
}));
const toasts = vi.hoisted(() => ({ notify: vi.fn(), info: vi.fn(), success: vi.fn(), error: vi.fn() }));
vi.mock("@/lib/toast-manager", () => ({ toast: toasts }));
vi.mock("@/hooks/project-catalog-queries", () => ({
  useProjectCatalog: () => ({ catalog: state.catalog, isLoading: false, error: null, refetch: () => {} }),
}));
vi.mock("@/components/Forge/orgAuthority", () => ({ useOrgAuthority: () => state.authority }));
vi.mock("@/hooks/chat-queries", () => ({
  useChatList: () => ({ data: state.chats }),
  useArchivedChats: () => ({ data: state.archived, hasNextPage: state.moreArchived }),
}));
vi.mock("@/hooks/trigger-queries", () => ({ useTriggers: () => ({ data: state.triggers }) }));

const { RemoveProjectModal, holdsOnlyItsApps } = await import("../RemoveProjectModal");

const owned = (name: string): AppChipModel => ({
  name,
  link: "name",
  state: "live",
  repoId: "",
  subpath: "",
  owns: true,
  isStaticSite: false,
  environments: ["prod"],
  hosted: { name, createdAt: "", environments: ["prod"], hasStaticSite: false, sources: [], warning: "" },
});

const row = (id: string, over: Partial<ProjectCatalogRow> = {}): ProjectCatalogRow => ({
  kind: "project",
  key: id,
  name: id,
  activityAt: 0,
  project: { id, name: id, path: `/home/workspace/projects/${id}`, is_git_repo: false, last_active: "", created_at: "", updated_at: "" } as unknown as Project,
  shared: false,
  repos: [],
  apps: [owned("shop")],
  checkouts: [],
  hasCheckout: false,
  ...over,
});

const show = (r: ProjectCatalogRow, others: ProjectCatalogRow[] = []) => {
  state.catalog = { orgId: "o", hostedAppsState: "ok", rows: [r, ...others] };
  render(<RemoveProjectModal isOpen onClose={() => {}} onConfirm={() => {}} project={r.project} />);
};

afterEach(() => {
  cleanup();
  Object.assign(state, { catalog: undefined, authority: "member", chats: [], archived: [], moreArchived: false, triggers: [] });
});

describe("the remove dialog, for a member", () => {
  it("says the apps stay and where each goes", () => {
    show(row("shop", { checkouts: [{ daemonId: "d", daemonName: "laptop", installState: 0 }] }));
    const words = screen.getByTestId("remove-project-apps").textContent?.replace(/\s+/g, " ");
    expect(words).toContain("Its hosted app stays");
    expect(words).toContain("It gets its own project, or moves to the one of yours that has its code.");
    expect(words).not.toContain("is deleted too");
    expect(screen.getByTestId("remove-project-confirm").textContent).toBe("Remove project");
  });

  it("offers no delete of a project that holds only such an app", () => {
    show(row("shop"));
    expect(screen.getByTestId("remove-project-stays").textContent).toBe("Only an admin can delete shop, so this project stays.");
    expect(screen.queryByTestId("remove-project-confirm")).toBeNull();
  });

  it.each([
    ["a chat", () => (state.chats = [{ projectId: "shop" }])],
    ["an archived chat", () => (state.archived = [{ projectId: "shop" }])],
    ["an automation", () => (state.triggers = [{}])],
    ["archived chats not all read", () => (state.moreArchived = true)],
    ["chats not read yet", () => (state.chats = undefined)],
  ])("offers the delete when there is %s", (_, set) => {
    set();
    show(row("shop"));
    expect(screen.queryByTestId("remove-project-stays")).toBeNull();
    expect(screen.getByTestId("remove-project-confirm").textContent).toBe("Remove project");
  });

  it("offers an admin the delete of project and app", () => {
    state.authority = "admin";
    show(row("shop"));
    expect(screen.queryByTestId("remove-project-stays")).toBeNull();
    expect(screen.getByTestId("remove-project-apps").textContent).toContain("Its hosted app is deleted too");
    expect(screen.getByTestId("remove-project-confirm").textContent).toBe("Remove project and apps");
  });
});

describe("holdsOnlyItsApps", () => {
  const repo = (remote: string) => [{ id: "r", name: "r", relativePath: "", remote }];
  const catalogOf = (...rows: ProjectCatalogRow[]): ProjectCatalog => ({ orgId: "o", hostedAppsState: "ok", rows });

  it("is false when another project of theirs has the code: the app would move there", () => {
    const made = row("shop (app)", { repos: repo("github.com/acme/shop") });
    const code = row("shop", { repos: repo("github.com/acme/shop"), apps: [] });
    expect(holdsOnlyItsApps(catalogOf(made), made.key)).toBe(true);
    expect(holdsOnlyItsApps(catalogOf(made, code), made.key)).toBe(false);
  });

  it("is false for an app the project doesn't own, and one already being deleted", () => {
    const named = row("shop", { apps: [{ ...owned("shop"), owns: false }] });
    const going = row("shop", { apps: [{ ...owned("shop"), state: "scheduled_for_deletion" }] });
    expect(holdsOnlyItsApps(catalogOf(named), "shop")).toBe(false);
    expect(holdsOnlyItsApps(catalogOf(going), "shop")).toBe(false);
  });
});

describe("the notice after a delete", () => {
  const kept = { app: "shop", status: ProjectAppDeletionStatus.NEEDS_ADMIN, message: "Kept: ... It is now in the project shop (app)." };

  it("names the home and links it", () => {
    const moved = { ...kept, homeProjectId: "p-1", homeProjectName: "shop (app)" };
    expect(keptAppsNotice([moved])).toBe(
      "shop was kept: deleting an app needs an org owner or admin. It is now in the project shop (app).",
    );
    expect(keptAppsHome([moved])).toEqual({ label: "Open shop (app)", href: "/projects/p-1" });
    expect(keptAppsHome([moved, { ...moved, app: "api", homeProjectId: "p-2" }])).toEqual({ label: "Open Projects", href: "/projects" });
  });

  it("is one notice with the way to the home, not a second one on top of it", () => {
    announceDelete([{ ...kept, homeProjectId: "p-1", homeProjectName: "shop (app)" }]);
    expect(toasts.notify).toHaveBeenCalledWith(
      "Project deleted. shop was kept: deleting an app needs an org owner or admin. It is now in the project shop (app).",
      expect.objectContaining({ action: expect.objectContaining({ label: "Open shop (app)" }) }),
    );
    expect(toasts.success).not.toHaveBeenCalled();

    announceDelete([]);
    expect(toasts.success).toHaveBeenCalledWith("Project deleted successfully");
  });

  it("is today's without a home, as from an older server", () => {
    expect(keptAppsNotice([kept])).toBe("shop was kept: deleting an app needs an org owner or admin.");
    expect(keptAppsHome([kept])).toBeNull();
  });
});
