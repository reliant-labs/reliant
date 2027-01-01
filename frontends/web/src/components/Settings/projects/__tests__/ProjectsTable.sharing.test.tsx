// Copyright (c) 2026 Reliant Labs

/**
 * Settings › Projects says whether each project is shared with its org, and
 * shares it from there: people looked for Share on this page and found only
 * rename, hide and remove. The same rule as the project's own Sharing
 * section (canShareProject): a control plane, a project of an org, its
 * owner. Settings › Projects lists only the caller's own projects
 * (ListProjects), so a project shared with them never appears here.
 */

import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";

import type { Project } from "@/store/projectStore";

const config = vi.hoisted(() => ({ hasControlPlane: true, visibility: undefined as "org" | undefined }));
const state = vi.hoisted(() => ({ share: vi.fn(async () => {}), unshare: vi.fn(async () => {}), update: vi.fn(async () => {}) }));
vi.mock("@/services/controlPlane/config", () => ({
  get hasControlPlane() {
    return config.hasControlPlane;
  },
}));
vi.mock("@/components/forge-ui/tooltip", () => ({
  default: ({ children }: { children: ReactNode }) => <>{children}</>,
}));
vi.mock("@/hooks/sharing-queries", () => ({
  useSetProjectShared: () => ({ share: state.share, unshare: state.unshare }),
}));
vi.mock("@/lib/toast-manager", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));
// ProjectsSection's own reads, for the wiring test below.
vi.mock("@tanstack/react-router", () => ({ useNavigate: () => vi.fn() }));
vi.mock("@/hooks/useOrgs", () => ({ useActiveOrg: () => ({ orgs: [{ id: "acme", name: "Acme" }], canSwitch: false }) }));
vi.mock("@/hooks/project-queries", () => ({
  useProjects: () => ({ projects: [project("a", { org_id: "acme", visibility: config.visibility })], isLoading: false, error: null, refetch: vi.fn() }),
}));
vi.mock("@/hooks/sidebar-project-queries", () => ({
  useSidebarProjectPrefs: () => ({ prefs: { hidden: new Set() }, setHidden: vi.fn(), writable: true }),
}));
vi.mock("@/store/projectStore", () => ({
  useProjectStore: (select: (s: unknown) => unknown) => select({ currentProject: null, setProjectFilter: vi.fn(), updateProject: state.update, deleteProject: vi.fn() }),
}));
vi.mock("../ProjectMachines", () => ({ ProjectMachines: () => null }));
vi.mock("../../../Projects/RemoveProjectModal", () => ({ RemoveProjectModal: () => null }));
vi.mock("../../../Sharing/ShareProjectDialog", () => ({
  SHARED_PROJECT_SEES: ["Its name"],
  SHARED_PROJECT_DOES_NOT_SEE: ["Its chats"],
  ShareProjectDialog: ({ project }: { project: Project }) => <div data-testid="share-project-dialog" data-project={project.id} />,
}));

const { ProjectsTable } = await import("../ProjectsTable");
const { ProjectsSection } = await import("../../ProjectsSection");

function project(id: string, over: Partial<Project> = {}): Project {
  return {
    id,
    name: `Project ${id}`,
    path: `/p/${id}`,
    is_git_repo: true,
    is_forge: false,
    created_at: "2025-01-01T00:00:00.000Z",
    updated_at: "2025-01-01T00:00:00.000Z",
    last_active: "2025-01-01T00:00:00.000Z",
    ...over,
  };
}

describe("ProjectsTable's Sharing column", () => {
  it("says each project's state in words, and opens the share dialog for the owner's", () => {
    const onShare = vi.fn();
    render(
      <ProjectsTable
        projects={[
          project("private", { org_id: "acme" }),
          project("shared", { org_id: "acme", visibility: "org" }),
          project("no-org"),
        ]}
        onOpen={vi.fn()}
        onRemove={vi.fn()}
        onShare={onShare}
        orgNameOf={() => "Acme"}
      />,
    );
    expect(screen.getByRole("columnheader", { name: "Sharing" })).toBeInTheDocument();
    // The state in words, and a button that says what it does.
    const share = screen.getByRole("button", { name: "Share Project private with Acme" });
    expect(share).toHaveTextContent(/^Share$/);
    expect(share).toHaveAttribute("data-testid", "settings-project-share-private");
    expect(share.parentElement).toHaveTextContent("Private");
    const shared = screen.getByRole("button", { name: "Stop sharing Project shared with Acme" });
    expect(shared).toHaveTextContent(/^Stop sharing$/);
    expect(shared.parentElement).toHaveTextContent("Shared");
    expect(screen.getByTestId("settings-project-sharing-no-org")).toHaveTextContent("—");

    fireEvent.click(screen.getByTestId("settings-project-share-private"));
    expect(onShare).toHaveBeenCalledWith(expect.objectContaining({ id: "private" }));
    fireEvent.click(shared);
    expect(onShare).toHaveBeenLastCalledWith(expect.objectContaining({ id: "shared" }));
  });

  it("offers no action without a control plane", () => {
    config.hasControlPlane = false;
    render(<ProjectsTable projects={[project("private", { org_id: "acme" })]} onOpen={vi.fn()} onRemove={vi.fn()} onShare={vi.fn()} />);
    expect(screen.queryByTestId("settings-project-share-private")).toBeNull();
    config.hasControlPlane = true;
  });

  it("has no Sharing column without onShare", () => {
    render(<ProjectsTable projects={[project("a", { org_id: "acme" })]} onOpen={vi.fn()} onRemove={vi.fn()} />);
    expect(screen.queryByRole("columnheader", { name: "Sharing" })).toBeNull();
  });
});

describe("Settings › Projects", () => {
  afterEach(() => {
    config.visibility = undefined;
  });

  it("shares a project from the list", () => {
    render(<ProjectsSection />);
    fireEvent.click(screen.getByTestId("settings-project-share-a"));
    expect(screen.getByTestId("share-project-dialog")).toHaveAttribute("data-project", "a");
  });

  it("says members stop seeing the memory when the pencil stops sharing", () => {
    config.visibility = "org";
    render(<ProjectsSection />);
    fireEvent.click(screen.getByTestId("settings-project-edit-a"));
    fireEvent.click(screen.getByRole("radio", { name: /Only me/ }));
    expect(screen.getByText(/will no longer see this project or its team memory\./)).toBeInTheDocument();
  });

  it("edits the name and the sharing from the pencil, saying what members will see first", async () => {
    render(<ProjectsSection />);
    fireEvent.click(screen.getByTestId("settings-project-edit-a"));
    expect(screen.getByRole("radio", { name: /Only me/ })).toBeChecked();
    expect(screen.queryByText("Members can see")).toBeNull();

    fireEvent.click(screen.getByRole("radio", { name: /Everyone in Acme/ }));
    expect(screen.getByText("Members can see")).toBeInTheDocument();
    expect(screen.getByText("Members cannot see")).toBeInTheDocument();
    expect(state.share).not.toHaveBeenCalled();
    fireEvent.change(screen.getByTestId("edit-project-name"), { target: { value: "Renamed" } });
    fireEvent.click(screen.getByRole("button", { name: "Save and share with Acme" }));

    await waitFor(() => expect(state.share).toHaveBeenCalledWith("a"));
    expect(state.update).toHaveBeenCalledWith("a", { name: "Renamed" });
    await waitFor(() => expect(screen.queryByTestId("edit-project-save")).toBeNull());
  });
});
