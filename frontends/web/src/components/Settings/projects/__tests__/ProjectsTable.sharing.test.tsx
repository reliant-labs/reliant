// Copyright (c) 2026 Reliant Labs

/**
 * Settings › Projects says whether each project is shared with its org, and
 * shares it from there: people looked for Share on this page and found only
 * rename, hide and remove. The same rule as the project's own Sharing
 * section (canShareProject): a control plane, a project of an org, its
 * owner. Settings › Projects lists only the caller's own projects
 * (ListProjects), so a project shared with them never appears here.
 */

import { fireEvent, render, screen } from "@testing-library/react";
import type { ReactNode } from "react";
import { describe, expect, it, vi } from "vitest";

import type { Project } from "@/store/projectStore";

const config = vi.hoisted(() => ({ hasControlPlane: true }));
vi.mock("@/services/controlPlane/config", () => ({
  get hasControlPlane() {
    return config.hasControlPlane;
  },
}));
vi.mock("@/components/forge-ui/tooltip", () => ({
  default: ({ children }: { children: ReactNode }) => <>{children}</>,
}));
// ProjectsSection's own reads, for the wiring test below.
vi.mock("@tanstack/react-router", () => ({ useNavigate: () => vi.fn() }));
vi.mock("@/hooks/useOrgs", () => ({ useActiveOrg: () => ({ orgs: [{ id: "acme", name: "Acme" }], canSwitch: false }) }));
vi.mock("@/hooks/project-queries", () => ({
  useProjects: () => ({ projects: [project("a", { org_id: "acme" })], isLoading: false, error: null, refetch: vi.fn() }),
}));
vi.mock("@/hooks/sidebar-project-queries", () => ({
  useSidebarProjectPrefs: () => ({ prefs: { hidden: new Set() }, setHidden: vi.fn(), writable: true }),
}));
vi.mock("@/store/projectStore", () => ({
  useProjectStore: (select: (s: unknown) => unknown) => select({ currentProject: null, setProjectFilter: vi.fn(), updateProject: vi.fn(), deleteProject: vi.fn() }),
}));
vi.mock("../ProjectMachines", () => ({ ProjectMachines: () => null }));
vi.mock("../../../Projects/RemoveProjectModal", () => ({ RemoveProjectModal: () => null }));
vi.mock("../../../Sharing/ShareProjectDialog", () => ({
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
    expect(screen.getByTestId("settings-project-share-private")).toHaveTextContent("Private·Share");
    // Narrow: "Shared", the org in the accessible label; it still opens the dialog that stops sharing.
    const shared = screen.getByTestId("settings-project-share-shared");
    expect(shared).toHaveTextContent(/^Shared$/);
    expect(shared).toHaveAccessibleName("Project shared is shared with Acme: stop sharing");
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
  it("shares a project from the list", () => {
    render(<ProjectsSection />);
    fireEvent.click(screen.getByTestId("settings-project-share-a"));
    expect(screen.getByTestId("share-project-dialog")).toHaveAttribute("data-project", "a");
  });
});
