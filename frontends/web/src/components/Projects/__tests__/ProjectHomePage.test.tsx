// Copyright (c) 2026 Reliant Labs

/**
 * `/projects/<id>` decides between the console and the project's page on what
 * the catalog says, not on the plain project list that stands in for it until
 * it answers: that list cannot tell a deployed app from one never deployed,
 * so an undeployed project went to the console whenever it answered first.
 */

import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import { create } from "@bufbuild/protobuf";

import { HostedAppsState, ProjectAppLink, ProjectSchema } from "@/gen/reliant/v1/project_pb";
import { catalogFromResponse, type ProjectCatalog } from "@/services/projects/catalog";
import type { Project } from "@/store/projectStore";

const state = vi.hoisted(() => ({
  view: { catalog: undefined as ProjectCatalog | undefined, isLoading: true, error: null as Error | null },
  navigate: vi.fn(),
}));

vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  useNavigate: () => state.navigate,
  useParams: () => ({ projectId: "shop" }),
}));
vi.mock("@/hooks/project-catalog-queries", () => ({ useProjectCatalog: () => ({ ...state.view, refetch: vi.fn() }) }));
vi.mock("@/hooks/project-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/project-queries")>()),
  useProjects: () => ({ projects: [PLAIN], isLoading: false }),
}));
vi.mock("../ProjectPage", () => ({ ProjectPage: () => <div data-testid="project-page" /> }));

import { ProjectHomePage } from "../ProjectHomePage";

/** The project as the plain list has it: a forge project, deployed or not. */
const PLAIN = { id: "shop", name: "shop", path: "/shop", is_git_repo: true, last_active: "", created_at: "", updated_at: "", is_forge: true, forge_project_name: "shop" } as Project;

function catalog(environments: string[]): ProjectCatalog {
  return catalogFromResponse({
    orgId: "org-1",
    hostedAppsState: HostedAppsState.OK,
    projects: [
      {
        project: create(ProjectSchema, { id: "shop", name: "shop", path: "/shop", isForge: true, forgeProjectName: "shop" }),
        repos: [{ id: "r1", name: "shop", relativePath: "", remote: "" }],
        apps: [
          environments.length === 0
            ? { name: "shop", repoId: "r1", subpath: "", link: ProjectAppLink.NOT_HOSTED }
            : {
                name: "shop",
                repoId: "r1",
                subpath: "",
                link: ProjectAppLink.SOURCE,
                hosted: { name: "shop", createdAt: "2026-01-01T00:00:00Z", lastDeployedAt: "2026-02-01T00:00:00Z", environments, hasStaticSite: false, sources: [], warning: "" },
              },
        ],
        checkouts: [],
      },
    ],
    unlinkedApps: [],
  });
}

const TO_CONSOLE = expect.objectContaining({ replace: true });

beforeEach(() => {
  vi.clearAllMocks();
  state.view = { catalog: undefined, isLoading: true, error: null };
});

describe("ProjectHomePage", () => {
  it("goes nowhere on the plain list, then opens the page of a project with nothing deployed", () => {
    const { rerender } = render(<ProjectHomePage />);
    expect(state.navigate).not.toHaveBeenCalled();
    expect(screen.queryByTestId("project-page")).not.toBeInTheDocument();

    state.view = { catalog: catalog([]), isLoading: false, error: null };
    rerender(<ProjectHomePage />);
    expect(screen.getByTestId("project-page")).toBeInTheDocument();
    expect(state.navigate).not.toHaveBeenCalled();
  });

  it("goes to the console of a deployed app once the catalog names it", () => {
    const { rerender } = render(<ProjectHomePage />);
    state.view = { catalog: catalog(["prod"]), isLoading: false, error: null };
    rerender(<ProjectHomePage />);
    expect(state.navigate).toHaveBeenCalledExactlyOnceWith(TO_CONSOLE);
    expect(screen.queryByTestId("project-page")).not.toBeInTheDocument();
  });

  it("still goes to a forge project's console when the catalog cannot be read", () => {
    state.view = { catalog: undefined, isLoading: false, error: new Error("unavailable") };
    render(<ProjectHomePage />);
    expect(state.navigate).toHaveBeenCalledExactlyOnceWith(TO_CONSOLE);
  });
});
