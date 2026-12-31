// Copyright (c) 2026 Reliant Labs

/**
 * The Projects page's folds: app-only rows with no live environment fold
 * under "Apps not deployed (N)", closed by default, below the live ones (a project
 * row never folds); a search still finds them; the filter counts count them.
 * Apps scheduled for deletion leave the list for everyone, and an org owner
 * or admin alone sees them under a folded "Recently deleted", each with its
 * purge date and a link to its page (Cancel deletion). An owner or admin can
 * select everything under Apps not deployed and delete it through
 * BulkDeleteDialog; a member cannot.
 */

import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { create } from "@bufbuild/protobuf";

import { HostedAppsState, ProjectSchema } from "@/gen/reliant/v1/project_pb";
import { catalogFromResponse, type ProjectCatalog, type WireHostedApp, type WireProjectWithApps } from "@/services/projects/catalog";
import type { BulkTarget } from "@/services/projects/bulkDelete";

const state = vi.hoisted(() => ({
  catalog: undefined as ProjectCatalog | undefined,
  authority: "admin" as "admin" | "member" | "unknown",
  hidden: new Set<string>(),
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
    setHiddenMany: vi.fn(),
    setShowAll: vi.fn(),
  }),
}));
vi.mock("../../Forge/orgAuthority", () => ({ useOrgAuthority: () => state.authority }));
// Sharing needs a control plane (shareTargets.sharingAvailable).
vi.mock("@/services/controlPlane/config", () => ({ hasControlPlane: true }));
vi.mock("../../Sharing/ShareProjectDialog", () => ({ ShareProjectDialog: () => null }));
// The org's name for a row's share state (useShareProjectDialog).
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
vi.mock("../MergeProjectsDialog", () => ({ MergeProjectsDialog: () => null }));
// The dialog has its own tests (BulkDeleteDialog.test.tsx); here, what it is opened on.
vi.mock("../BulkDeleteDialog", () => ({
  BulkDeleteDialog: ({ open, targets }: { open: boolean; targets: BulkTarget[] }) =>
    open ? <div data-testid="bulk-dialog" data-keys={targets.map((t) => t.key).join(",")} /> : null,
}));

import { ProjectsBody } from "../ProjectsPage";

function hosted(name: string, over: Partial<WireHostedApp> = {}): WireHostedApp {
  return { name, createdAt: "2026-01-01T00:00:00Z", environments: [], hasStaticSite: false, sources: [], warning: "", ...over };
}

function project(id: string, lastActive: string): WireProjectWithApps {
  return { project: create(ProjectSchema, { id, name: id, path: `/home/me/${id}`, lastActive, orgId: "org-1" }), repos: [], apps: [], checkouts: [] };
}

const PURGE = "2026-03-08T12:00:00Z";

/** Two projects (neither with an app), two live apps, three with no live environment, two scheduled for deletion. */
function catalog(): ProjectCatalog {
  return catalogFromResponse({
    orgId: "org-1",
    hostedAppsState: HostedAppsState.OK,
    projects: [project("shop", "2026-03-01T00:00:00Z"), project("notes", "2026-02-01T00:00:00Z")],
    unlinkedApps: [
      hosted("ledger", { environments: ["prod"], lastDeployedAt: "2026-02-20T00:00:00Z" }),
      hosted("status", { environments: ["prod"], lastDeployedAt: "2026-02-10T00:00:00Z", hasStaticSite: true }),
      hosted("demo-01", { createdAt: "2026-01-05T00:00:00Z" }),
      hosted("demo-02", { createdAt: "2026-01-04T00:00:00Z" }),
      hosted("spike-03", { createdAt: "2026-01-03T00:00:00Z" }),
      hosted("legacy-storefront", { purgeAfter: PURGE }),
      hosted("promo-2025", { purgeAfter: "2026-03-11T12:00:00Z" }),
    ],
  });
}

const rowKeys = () => screen.queryAllByTestId("projects-row").map((row) => row.getAttribute("data-row-key"));
const section = (id: string) => screen.queryByTestId(`projects-section-${id}`);

beforeEach(() => {
  state.catalog = catalog();
  state.authority = "admin";
  state.hidden = new Set();
});

describe("Apps not deployed", () => {
  it("says the apps are not projects, and project sharing doesn't limit who sees them", () => {
    render(<ProjectsBody />);
    expect(screen.getByTestId("projects-section-apps-note")).toHaveTextContent("Not projects. Project sharing doesn’t limit who in Acme sees these apps.");
    fireEvent.click(screen.getByTestId("projects-section-not_deployed-toggle"));
    expect(screen.getByTestId("projects-section-not_deployed-note")).toHaveTextContent("Project sharing doesn’t limit who in Acme sees these apps.");
    expect(screen.queryByTestId("projects-section-yours-note")).not.toBeInTheDocument();
  });

  it("folds the app-only rows with no live environment, closed, below the live ones; projects stay", () => {
    render(<ProjectsBody />);
    expect(rowKeys()).toEqual(["shop", "notes", "app:ledger", "app:status"]);
    const fold = section("not_deployed")!;
    expect(fold).toHaveAttribute("data-open", "false");
    const toggle = within(fold).getByTestId("projects-section-not_deployed-toggle");
    expect(toggle).toHaveTextContent("Apps not deployed(3)");
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    expect(section("apps")!.compareDocumentPosition(fold) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();

    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute("aria-expanded", "true");
    expect(within(fold).getAllByTestId("projects-row").map((r) => r.getAttribute("data-row-key"))).toEqual(["app:demo-01", "app:demo-02", "app:spike-03"]);
  });

  it("is found by a search: the fold opens on the match", () => {
    render(<ProjectsBody />);
    fireEvent.change(screen.getByTestId("projects-search"), { target: { value: "spike" } });
    expect(section("not_deployed")).toHaveAttribute("data-open", "true");
    expect(rowKeys()).toEqual(["app:spike-03"]);
  });

  it("keeps the counts truthful: the folded rows are counted, the scheduled ones are not", () => {
    render(<ProjectsBody />);
    const counts = Object.fromEntries(["all", "with_apps", "sites", "code_only"].map((id) => [id, screen.getByTestId(`projects-filter-${id}`).textContent]));
    expect(counts).toEqual({ all: "All7", with_apps: "With apps5", sites: "Sites1", code_only: "Code only2" });
    // The header counts deployed by the fold's rule: its "not deployed" is the fold's N.
    expect(screen.getByTestId("projects-counts")).toHaveTextContent("2 projects · 2 deployed apps · 3 not deployed");
    expect(screen.getByTestId("projects-section-not_deployed-toggle")).toHaveTextContent("Apps not deployed(3)");
  });

  it("selects only the rows in sight: Select all leaves a closed fold alone", () => {
    render(<ProjectsBody />);
    expect(screen.getByTestId("projects-selected-count")).toHaveTextContent("Select all 4");
    fireEvent.click(screen.getByTestId("projects-select-all"));
    expect(screen.getByTestId("projects-selected-count")).toHaveTextContent("4 selected");
  });

  it("lets an owner or admin select everything under it and delete it through the bulk dialog", () => {
    render(<ProjectsBody />);
    fireEvent.click(screen.getByTestId("projects-section-not_deployed-select-all"));
    expect(section("not_deployed")).toHaveAttribute("data-open", "true");
    expect(screen.getByTestId("projects-selected-count")).toHaveTextContent("3 selected");
    expect(screen.getByTestId("projects-bulk-delete")).toHaveTextContent("Delete 3");
    fireEvent.click(screen.getByTestId("projects-bulk-delete"));
    expect(screen.getByTestId("bulk-dialog")).toHaveAttribute("data-keys", "app:demo-01,app:demo-02,app:spike-03");
  });

  it("leaves hidden apps out of the header and the fold until Show hidden, then folds them so Select all takes them", () => {
    // The owner's case: the undeployed apps hidden for themselves.
    state.hidden = new Set(["app:demo-01", "app:demo-02", "app:spike-03"]);
    render(<ProjectsBody />);
    expect(screen.getByTestId("projects-counts")).toHaveTextContent(/^2 projects · 2 deployed apps$/);
    expect(section("not_deployed")).not.toBeInTheDocument();
    expect(screen.getByTestId("projects-selected-count")).toHaveTextContent("Select all 4");

    fireEvent.click(screen.getByTestId("projects-show-hidden"));
    expect(screen.getByTestId("projects-counts")).toHaveTextContent("2 projects · 2 deployed apps · 3 not deployed");
    expect(screen.getByTestId("projects-section-not_deployed-toggle")).toHaveTextContent("Apps not deployed(3)");
    fireEvent.click(screen.getByTestId("projects-section-not_deployed-select-all"));
    expect(screen.getByTestId("projects-selected-count")).toHaveTextContent("3 selected");
    fireEvent.click(screen.getByTestId("projects-bulk-delete"));
    expect(screen.getByTestId("bulk-dialog")).toHaveAttribute("data-keys", "app:demo-01,app:demo-02,app:spike-03");
  });

  it("keeps each project's share state beside the folds, and a folded row hides for you only", () => {
    render(<ProjectsBody />);
    const rowOf = (key: string) => screen.getAllByTestId("projects-row").find((r) => r.getAttribute("data-row-key") === key)!;
    expect(within(rowOf("shop")).getByTestId("projects-row-share-state")).toHaveTextContent("Private·Share");

    fireEvent.click(screen.getByTestId("projects-section-not_deployed-toggle"));
    const folded = rowOf("app:demo-01");
    // An app-only row has no share state (a project's alone); its menu hides it for you.
    expect(within(folded).queryByTestId("projects-row-share-state")).toBeNull();
    fireEvent.click(within(folded).getByTestId("projects-row-menu"));
    expect(screen.getByTestId("projects-row-hide")).toHaveTextContent("Hide for me");
    expect(screen.queryByTestId("projects-row-share")).toBeNull();
  });

  it("offers a member no Select all to delete", () => {
    state.authority = "member";
    render(<ProjectsBody />);
    expect(section("not_deployed")).toBeInTheDocument();
    expect(screen.queryByTestId("projects-section-not_deployed-select-all")).not.toBeInTheDocument();
  });
});

describe("Recently deleted", () => {
  it("leaves the apps scheduled for deletion out of the list for everyone", () => {
    render(<ProjectsBody />);
    fireEvent.click(screen.getByTestId("projects-section-not_deployed-toggle"));
    expect(rowKeys()).not.toContain("app:legacy-storefront");
    expect(rowKeys()).not.toContain("app:promo-2025");
  });

  it("shows an owner or admin a folded section with each app's purge date and a link to its Cancel deletion", () => {
    render(<ProjectsBody />);
    const deleted = section("recently_deleted")!;
    const toggle = within(deleted).getByTestId("projects-section-recently_deleted-toggle");
    expect(toggle).toHaveTextContent("Recently deleted(2)");
    expect(within(deleted).queryAllByTestId("projects-deleted-row")).toHaveLength(0);

    fireEvent.click(toggle);
    const rows = within(deleted).getAllByTestId("projects-deleted-row");
    expect(rows.map((r) => r.getAttribute("data-row-key"))).toEqual(["app:legacy-storefront", "app:promo-2025"]);
    expect(within(rows[0]).getByTestId("projects-deleted-purge")).toHaveTextContent(/Purged after .*Mar.*8.*2026/);
    expect(within(rows[0]).getByRole("link")).toHaveAttribute("href", expect.stringContaining("/forge/p/legacy-storefront"));
  });

  it("is never shown to a member, or while the role is unknown", () => {
    for (const authority of ["member", "unknown"] as const) {
      state.authority = authority;
      const { unmount } = render(<ProjectsBody />);
      expect(section("recently_deleted")).not.toBeInTheDocument();
      unmount();
    }
  });

  it("is searched with the list", () => {
    render(<ProjectsBody />);
    fireEvent.change(screen.getByTestId("projects-search"), { target: { value: "promo" } });
    const deleted = section("recently_deleted")!;
    expect(within(deleted).getAllByTestId("projects-deleted-row").map((r) => r.getAttribute("data-row-key"))).toEqual(["app:promo-2025"]);
  });
});
