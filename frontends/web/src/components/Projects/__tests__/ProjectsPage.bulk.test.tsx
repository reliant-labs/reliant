// Copyright (c) 2026 Reliant Labs

/**
 * The Projects page's bulk selection: a checkbox per row, Select all for the
 * rows the filter and search show (and only those), Hide N in one write, and
 * Delete N over the rows this person can delete. A member's app-only rows,
 * and projects shared with them, can be hidden but not deleted, and say so.
 */

import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { create } from "@bufbuild/protobuf";

import { HostedAppsState, ProjectSchema } from "@/gen/reliant/v1/project_pb";
import { DELETE_APP_NEEDS_ADMIN } from "@/services/forge/appDeletion";
import { catalogFromResponse, type ProjectCatalog, type WireHostedApp, type WireProjectWithApps } from "@/services/projects/catalog";
import type { BulkTarget } from "@/services/projects/bulkDelete";

const state = vi.hoisted(() => ({
  catalog: undefined as ProjectCatalog | undefined,
  hidden: new Set<string>(),
  setHiddenMany: vi.fn(),
  authority: "admin" as "admin" | "member" | "unknown",
  dialog: vi.fn(),
}));

vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  useNavigate: () => vi.fn(),
  useSearch: () => ({}),
  useLocation: () => ({ pathname: "/projects" }),
  Link: ({ to, children, ...rest }: { to: string; children: ReactNode }) => (
    <a href={to} {...rest}>
      {children}
    </a>
  ),
}));
vi.mock("@/hooks/project-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/project-queries")>()),
  useDeletedProjects: () => ({ projects: [], failed: false, refetch: vi.fn() }),
}));
vi.mock("@/hooks/project-catalog-queries", () => ({
  useProjectCatalog: () => ({ catalog: state.catalog, isLoading: false, error: null, refetch: vi.fn() }),
}));
vi.mock("@/hooks/sidebar-project-queries", () => ({
  useSidebarProjectPrefs: () => ({
    prefs: { pinned: new Set(), hidden: state.hidden, showAll: false },
    writable: true,
    loadFailed: false,
    retry: vi.fn(),
    setPinned: vi.fn(),
    setHidden: vi.fn(),
    setHiddenMany: state.setHiddenMany,
    setShowAll: vi.fn(),
  }),
}));
vi.mock("../../Forge/orgAuthority", () => ({ useOrgAuthority: () => state.authority }));
// The org's name for a row's share state (useShareProjectDialog).
vi.mock("@/hooks/useOrgs", () => ({ useActiveOrg: () => ({ orgs: [{ id: "acme", name: "Acme" }], active: { id: "acme", name: "Acme" } }) }));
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
vi.mock("../MergeProjectsDialog", () => ({ MergeProjectsDialog: () => null }));
// The dialog has its own tests (BulkDeleteDialog.test.tsx); here, what it is opened on.
vi.mock("../BulkDeleteDialog", () => ({
  BulkDeleteDialog: ({ open, targets }: { open: boolean; targets: BulkTarget[] }) => {
    state.dialog(open, targets);
    return open ? <div data-testid="bulk-dialog" data-keys={targets.map((t) => t.key).join(",")} /> : null;
  },
}));

import { ProjectsBody } from "../ProjectsPage";

function hosted(name: string, over: Partial<WireHostedApp> = {}): WireHostedApp {
  return { name, createdAt: "2026-01-01T00:00:00Z", environments: [], hasStaticSite: false, sources: [], warning: "", ...over };
}

function project(id: string, lastActive: string, viewerAccess = false): WireProjectWithApps {
  return {
    project: create(ProjectSchema, { id, name: id, path: `/home/me/${id}`, lastActive, viewerAccess }),
    repos: [],
    apps: [],
    checkouts: [],
  };
}

function catalog(): ProjectCatalog {
  return catalogFromResponse({
    orgId: "org-1",
    hostedAppsState: HostedAppsState.OK,
    projects: [project("shop", "2026-03-01T00:00:00Z"), project("notes", "2026-02-01T00:00:00Z"), project("team-api", "2026-01-01T00:00:00Z", true)],
    unlinkedApps: [hosted("ledger", { environments: ["prod"] })],
  });
}

/** App-only rows are folded until opened. */
const openApps = () => fireEvent.click(screen.getByTestId("projects-section-apps-toggle"));

const rowBox = (key: string) =>
  within(screen.getAllByTestId("projects-row").find((row) => row.getAttribute("data-row-key") === key)!).getByTestId("projects-row-select");

beforeEach(() => {
  vi.clearAllMocks();
  state.catalog = catalog();
  state.hidden = new Set();
  state.authority = "admin";
});

describe("bulk selection on the Projects page", () => {
  it("selects rows one by one, and shows the actions only with a selection", () => {
    render(<ProjectsBody />);
    openApps();
    expect(screen.getByTestId("projects-selected-count")).toHaveTextContent("Select all 4");
    expect(screen.queryByTestId("projects-bulk-delete")).not.toBeInTheDocument();

    fireEvent.click(rowBox("shop"));
    fireEvent.click(rowBox("app:ledger"));
    expect(screen.getByTestId("projects-selected-count")).toHaveTextContent("2 selected");
    expect(screen.getByTestId("projects-select-all")).toHaveProperty("indeterminate", true);
    expect(screen.getByTestId("projects-bulk-delete")).toHaveTextContent("Delete 2");
    expect(screen.getByTestId("projects-bulk-hide")).toHaveTextContent("Hide 2 for me");

    fireEvent.click(screen.getByTestId("projects-select-clear"));
    expect(screen.getByTestId("projects-selected-count")).toHaveTextContent("Select all 4");
  });

  it("selects all of the filter's and search's results only, and drops rows the filter puts out of sight", () => {
    render(<ProjectsBody />);
    fireEvent.change(screen.getByTestId("projects-search"), { target: { value: "o" } });
    // The projects match "o" (their folders are under /home); ledger does not.
    fireEvent.click(screen.getByTestId("projects-select-all"));
    expect(screen.getByTestId("projects-selected-count")).toHaveTextContent("3 selected");
    expect(screen.getAllByTestId("projects-row").filter((r) => r.getAttribute("data-selected") === "true").map((r) => r.getAttribute("data-row-key"))).toEqual([
      "shop",
      "notes",
      "team-api",
    ]);

    fireEvent.click(screen.getByTestId("projects-filter-with_apps"));
    fireEvent.change(screen.getByTestId("projects-search"), { target: { value: "" } });
    // The with-apps filter showed only ledger: the projects left the selection with the view.
    expect(screen.getByTestId("projects-selected-count")).toHaveTextContent("Select all 1");
  });

  it("hides the selection in one write, and unhides an all-hidden selection", () => {
    state.hidden = new Set(["notes"]);
    render(<ProjectsBody />);
    openApps();
    fireEvent.click(rowBox("shop"));
    fireEvent.click(rowBox("app:ledger"));
    fireEvent.click(screen.getByTestId("projects-bulk-hide"));
    expect(state.setHiddenMany).toHaveBeenCalledWith(["shop", "app:ledger"], true);

    fireEvent.click(screen.getByTestId("projects-select-clear"));
    fireEvent.click(screen.getByTestId("projects-show-hidden"));
    fireEvent.click(rowBox("notes"));
    expect(screen.getByTestId("projects-bulk-hide")).toHaveTextContent("Unhide 1 for me");
    fireEvent.click(screen.getByTestId("projects-bulk-hide"));
    expect(state.setHiddenMany).toHaveBeenLastCalledWith(["notes"], false);
  });

  it("opens the dialog on the rows that can be deleted, leaving a shared project to be hidden", () => {
    render(<ProjectsBody />);
    openApps();
    fireEvent.click(screen.getByTestId("projects-select-all"));
    expect(screen.getByTestId("projects-bulk-delete")).toHaveTextContent("Delete 3");
    expect(screen.getByTestId("projects-bulk-blocked")).toHaveTextContent("1 can only be hidden");
    fireEvent.click(screen.getByTestId("projects-bulk-delete"));
    expect(screen.getByTestId("bulk-dialog")).toHaveAttribute("data-keys", "shop,notes,app:ledger");
  });

  it("does not let a member delete an app-only row, and says why on the row", () => {
    state.authority = "member";
    render(<ProjectsBody />);
    openApps();
    const ledger = rowBox("app:ledger");
    expect(ledger).toHaveAttribute("data-delete-blocked", "true");
    expect(rowBox("shop")).not.toHaveAttribute("data-delete-blocked");
    // The tooltip describes the checkbox.
    const describedBy = ledger.getAttribute("aria-describedby");
    expect(describedBy).toBeTruthy();
    expect(document.getElementById(describedBy!)).toHaveTextContent(`Hide only: ${DELETE_APP_NEEDS_ADMIN}`);

    fireEvent.click(ledger);
    expect(screen.getByTestId("projects-bulk-delete")).toHaveTextContent("Delete 0");
    expect(screen.getByTestId("projects-bulk-delete")).toBeDisabled();
    expect(screen.getByTestId("projects-bulk-hide")).toBeEnabled();
  });
});
