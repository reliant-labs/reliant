// Copyright (c) 2026 Reliant Labs

/**
 * The Projects page's folds: every app no project contains sits under "Apps
 * without a project (N)", the running ones first (a project row never folds).
 * It starts closed, and starts open for a search (typed or `?q=`), the With
 * apps or Sites filter, a claim of one of them, a `?section=apps` link (which
 * scrolls to it too), or when there is no project at all; a click overrides;
 * the filter counts count what is in it. An owner or admin can select its apps
 * with nothing deployed, and never a running one, and delete them through
 * BulkDeleteDialog; a member cannot. Apps scheduled for deletion leave the
 * list for everyone, and an org owner or admin alone sees them under a folded
 * "Recently deleted", each with its purge date and a link to its page (Cancel
 * deletion).
 */

import type { ReactNode } from "react";
import { beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { create } from "@bufbuild/protobuf";

import { HostedAppsState, ProjectSchema } from "@/gen/reliant/v1/project_pb";
import { catalogFromResponse, type ProjectCatalog, type WireHostedApp, type WireProjectWithApps } from "@/services/projects/catalog";
import type { BulkTarget } from "@/services/projects/bulkDelete";

const state = vi.hoisted(() => ({
  catalog: undefined as ProjectCatalog | undefined,
  isLoading: false,
  error: null as Error | null,
  authority: "admin" as "admin" | "member" | "unknown",
  hidden: new Set<string>(),
  search: {} as Record<string, unknown>,
  navigate: vi.fn(),
  several: null as "all" | "many" | null,
}));

vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  useNavigate: () => state.navigate,
  useSearch: () => state.search,
  useLocation: () => ({ pathname: "/projects" }),
  Link: ({ to, children, ...rest }: { to: string; children: ReactNode }) => (
    <a href={to} {...rest}>
      {children}
    </a>
  ),
}));
// Restoring has its own tests, on the real hook (ProjectsPage.restore.test.tsx).
vi.mock("@/hooks/project-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/project-queries")>()),
  useDeletedProjects: () => ({ projects: [], failed: false, refetch: vi.fn() }),
}));
vi.mock("@/hooks/project-catalog-queries", () => ({
  useProjectCatalog: () => ({ catalog: state.catalog, isLoading: state.isLoading, error: state.error, refetch: vi.fn() }),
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
vi.mock("@/services/controlPlane/config", () => ({ hasControlPlane: true, CONTROL_PLANE_API_URL: "https://cp.test" }));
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
vi.mock("../../Layout/sidebar/shellProject", () => ({ useShellSeveral: () => ({ mode: state.several, rows: [] }) }));
vi.mock("../../Apps/WaitingOnBillingCard", () => ({ WaitingOnBillingCard: () => null }));
// A claim's card reads the claimed app and its environments.
vi.mock("@/hooks/apps-queries", () => ({ useApps: () => ({ apps: [], loading: false }), useOrgEnvironments: () => ({ data: undefined }) }));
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

/**
 * Two projects (neither with an app), two live apps (one a site), three with
 * no live environment (the most recently active rows of all, so only the
 * page's own order puts the live ones first), two scheduled for deletion.
 */
function catalog(): ProjectCatalog {
  return catalogFromResponse({
    orgId: "org-1",
    hostedAppsState: HostedAppsState.OK,
    projects: [project("shop", "2026-03-01T00:00:00Z"), project("notes", "2026-02-01T00:00:00Z")],
    unlinkedApps: [
      hosted("ledger", { environments: ["prod"], lastDeployedAt: "2026-02-20T00:00:00Z" }),
      hosted("status", { environments: ["prod"], lastDeployedAt: "2026-02-10T00:00:00Z", hasStaticSite: true }),
      hosted("demo-01", { createdAt: "2026-04-05T00:00:00Z" }),
      hosted("demo-02", { createdAt: "2026-04-04T00:00:00Z" }),
      hosted("spike-03", { createdAt: "2026-04-03T00:00:00Z" }),
      hosted("legacy-storefront", { purgeAfter: PURGE }),
      hosted("promo-2025", { purgeAfter: "2026-03-11T12:00:00Z" }),
    ],
  });
}

const rowKeys = () => screen.queryAllByTestId("projects-row").map((row) => row.getAttribute("data-row-key"));
const section = (id: string) => screen.queryByTestId(`projects-section-${id}`);
const selectedKeys = () =>
  screen
    .queryAllByTestId("projects-row")
    .filter((row) => row.getAttribute("data-selected") === "true")
    .map((row) => row.getAttribute("data-row-key"));
const search = (value: string) => fireEvent.change(screen.getByTestId("projects-search"), { target: { value } });
const filterBy = (id: "all" | "with_apps" | "sites" | "code_only") => fireEvent.click(screen.getByTestId(`projects-filter-${id}`));
const toggleApps = () => fireEvent.click(screen.getByTestId("projects-section-apps-toggle"));
const appsOpen = () => section("apps")!.getAttribute("data-open");
const selectUndeployed = () => screen.queryByTestId("projects-section-apps-select");

const LIVE = ["app:ledger", "app:status"];
const UNDEPLOYED = ["app:demo-01", "app:demo-02", "app:spike-03"];

beforeAll(() => {
  // jsdom has no layout; a claimed row scrolls itself into view.
  Element.prototype.scrollIntoView = vi.fn();
});

beforeEach(() => {
  state.catalog = catalog();
  state.isLoading = false;
  state.error = null;
  state.authority = "admin";
  state.hidden = new Set();
  state.search = {};
  state.navigate.mockReset();
  state.several = null;
});

describe("Apps without a project", () => {
  it("says the apps are not projects, and project sharing doesn't limit who sees them, once open", () => {
    render(<ProjectsBody />);
    expect(screen.queryByTestId("projects-section-apps-note")).not.toBeInTheDocument();
    toggleApps();
    expect(screen.getByTestId("projects-section-apps-note")).toHaveTextContent("Not projects. Project sharing doesn’t limit who in Acme sees these apps.");
    expect(screen.queryByTestId("projects-section-yours-note")).not.toBeInTheDocument();
  });

  it("folds every app-only row, running ones too, closed, below the projects; live ones first once opened", () => {
    render(<ProjectsBody />);
    // A deployed app is out of sight until the fold opens.
    expect(rowKeys()).toEqual(["shop", "notes"]);
    expect(appsOpen()).toBe("false");
    const toggle = screen.getByTestId("projects-section-apps-toggle");
    expect(toggle).toHaveTextContent("Apps without a project(5)");
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    expect(section("yours")!.compareDocumentPosition(section("apps")!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();

    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute("aria-expanded", "true");
    expect(within(section("apps")!).getAllByTestId("projects-row").map((r) => r.getAttribute("data-row-key"))).toEqual([...LIVE, ...UNDEPLOYED]);
  });

  it("is found by a search: the fold opens on the match, and a click still closes it", () => {
    render(<ProjectsBody />);
    search("spike");
    expect(appsOpen()).toBe("true");
    expect(rowKeys()).toEqual(["app:spike-03"]);
    toggleApps();
    expect(appsOpen()).toBe("false");
    search("");
    expect(appsOpen()).toBe("false");
  });

  it.each(["apps", "sites"])("starts open on a ?show=%s link, and a click closes it", (show) => {
    state.search = { show };
    render(<ProjectsBody />);
    expect(appsOpen()).toBe("true");
    expect(rowKeys()).toContain("app:status");
    toggleApps();
    expect(appsOpen()).toBe("false");
    expect(rowKeys()).not.toContain("app:status");
  });

  it("opens for the With apps and Sites filters, again after a click closed it, and not for All or Code only", () => {
    render(<ProjectsBody />);
    filterBy("with_apps");
    expect(rowKeys()).toEqual([...LIVE, ...UNDEPLOYED]);
    toggleApps();
    expect(appsOpen()).toBe("false");
    filterBy("sites");
    expect(rowKeys()).toEqual(["app:status"]);
    filterBy("all");
    expect(appsOpen()).toBe("false");
    filterBy("code_only");
    expect(section("apps")).not.toBeInTheDocument();
  });

  it("opens for a claim of an app in it, and stays closed for a claim of anything else", async () => {
    state.search = { claimed: "ledger" };
    const first = render(<ProjectsBody />);
    await screen.findByTestId("apps-claimed");
    expect(appsOpen()).toBe("true");
    const highlighted = screen.getAllByTestId("projects-row").filter((row) => row.getAttribute("data-highlighted") === "true");
    expect(highlighted.map((row) => row.getAttribute("data-row-key"))).toEqual(["app:ledger"]);
    first.unmount();

    state.search = { claimed: "fresh" };
    render(<ProjectsBody />);
    await screen.findByTestId("apps-claimed");
    expect(appsOpen()).toBe("false");
  });

  it("starts searched from ?q=, with the fold open on the match", () => {
    state.search = { q: "spike" };
    render(<ProjectsBody />);
    expect(screen.getByTestId("projects-search")).toHaveValue("spike");
    expect(appsOpen()).toBe("true");
    expect(rowKeys()).toEqual(["app:spike-03"]);
    // Editing the search drops `q` from the URL, and keeps the list rather than the Home.
    search("spik");
    const call = state.navigate.mock.calls.find(([arg]) => typeof arg?.search === "function");
    const [{ search: next }] = call as [{ search: (prev: object) => object }];
    expect(next({ q: "spike", show: "apps" })).toEqual({ q: undefined, show: "apps", browse: 1 });
    expect(screen.getByTestId("projects-search")).toHaveValue("spik");
  });

  it("follows a ?q= link while the page is open", () => {
    const { rerender } = render(<ProjectsBody />);
    filterBy("code_only");
    state.search = { q: "status" };
    rerender(<ProjectsBody />);
    expect(screen.getByTestId("projects-search")).toHaveValue("status");
    expect(rowKeys()).toEqual(["app:status"]);
  });

  it("drops ?q= on a filter click too, so the same link can be followed again", () => {
    state.search = { q: "spike" };
    render(<ProjectsBody />);
    filterBy("code_only");
    const [{ search: next }] = state.navigate.mock.calls.at(-1) as [{ search: (prev: object) => object }];
    expect(next({ q: "spike" })).toEqual({ q: undefined, browse: 1, show: "code" });
  });

  it("is the list, not the Home of several projects, on a ?q= link", () => {
    state.several = "all";
    state.search = { q: "spike" };
    render(<ProjectsBody />);
    expect(screen.getByTestId("projects-page")).not.toHaveAttribute("data-mode", "home");
    expect(rowKeys()).toEqual(["app:spike-03"]);
  });

  it("keeps the counts truthful: the folded rows are counted, the scheduled ones are not", () => {
    render(<ProjectsBody />);
    const counts = Object.fromEntries(["all", "with_apps", "sites", "code_only"].map((id) => [id, screen.getByTestId(`projects-filter-${id}`).textContent]));
    expect(counts).toEqual({ all: "All7", with_apps: "With apps5", sites: "Sites1", code_only: "Code only2" });
    // The header counts deployed by the select button's rule: its "not deployed" is the button's N.
    expect(screen.getByTestId("projects-counts")).toHaveTextContent("2 projects · 2 deployed apps · 3 not deployed");
    expect(screen.getByTestId("projects-section-apps-toggle")).toHaveTextContent("Apps without a project(5)");
    expect(selectUndeployed()).toHaveTextContent("Select 3 not deployed");
  });

  it("selects only the rows in sight: Select all leaves a closed fold alone", () => {
    render(<ProjectsBody />);
    expect(screen.getByTestId("projects-selected-count")).toHaveTextContent("Select all 2");
    fireEvent.click(screen.getByTestId("projects-select-all"));
    expect(screen.getByTestId("projects-selected-count")).toHaveTextContent("2 selected");
    expect(selectedKeys()).toEqual(["shop", "notes"]);
  });
});

describe("with no project at all", () => {
  /** The same apps, and no project of the person's or shared with them. */
  const appsOnly = (orgId = "org-1"): ProjectCatalog => {
    const full = catalog();
    return { ...full, orgId, rows: full.rows.filter((row) => row.kind === "app") };
  };

  it("starts the apps fold open: closed, the page would look empty", () => {
    state.catalog = appsOnly();
    render(<ProjectsBody />);
    expect(appsOpen()).toBe("true");
    expect(rowKeys()).toEqual([...LIVE, ...UNDEPLOYED]);
    // Open by default, not selected: the button still takes only the undeployed.
    expect(selectedKeys()).toEqual([]);
    fireEvent.click(selectUndeployed()!);
    expect(selectedKeys()).toEqual(UNDEPLOYED);
  });

  it("stays closed once closed, through a search and back", () => {
    state.catalog = appsOnly();
    render(<ProjectsBody />);
    toggleApps();
    expect(appsOpen()).toBe("false");
    search("spike");
    expect(appsOpen()).toBe("true");
    search("");
    expect(appsOpen()).toBe("false");
  });

  it("draws no fold while the list loads or after it failed, and opens it when the apps arrive", () => {
    state.catalog = undefined;
    state.isLoading = true;
    const { rerender } = render(<ProjectsBody />);
    expect(section("apps")).not.toBeInTheDocument();
    state.isLoading = false;
    state.error = new Error("offline");
    rerender(<ProjectsBody />);
    expect(section("apps")).not.toBeInTheDocument();
    state.error = null;
    state.catalog = appsOnly();
    rerender(<ProjectsBody />);
    expect(appsOpen()).toBe("true");
  });

  it("does not snap shut when a project arrives", () => {
    state.catalog = appsOnly();
    const { rerender } = render(<ProjectsBody />);
    state.catalog = catalog();
    rerender(<ProjectsBody />);
    expect(rowKeys()).toContain("shop");
    expect(appsOpen()).toBe("true");
  });

  it("does not carry over to another org, which has projects", () => {
    state.catalog = appsOnly("org-2");
    const { rerender } = render(<ProjectsBody />);
    state.catalog = catalog();
    rerender(<ProjectsBody />);
    expect(appsOpen()).toBe("false");
  });

  it("leaves it closed with one project, whatever a search or filter leaves, and with every project hidden", () => {
    const full = catalog();
    state.catalog = { ...full, rows: full.rows.filter((row) => row.kind === "app" || row.key === "shop") };
    const first = render(<ProjectsBody />);
    expect(appsOpen()).toBe("false");
    expect(rowKeys()).toEqual(["shop"]);
    search("spike");
    search("");
    expect(appsOpen()).toBe("false");
    first.unmount();

    // Hidden projects are still projects: Show hidden is there to bring them back.
    state.hidden = new Set(["shop"]);
    render(<ProjectsBody />);
    expect(appsOpen()).toBe("false");
  });
});

// The next click after this button is Delete, and the fold holds running apps too.
describe("Select N not deployed", () => {
  const deleteSelected = () => {
    fireEvent.click(screen.getByTestId("projects-bulk-delete"));
    return screen.getByTestId("bulk-dialog").getAttribute("data-keys")!.split(",");
  };

  it("selects every app with nothing deployed, no running one, and sends only those to the bulk dialog", () => {
    render(<ProjectsBody />);
    fireEvent.click(selectUndeployed()!);
    expect(appsOpen()).toBe("true");
    expect(rowKeys()).toEqual(["shop", "notes", ...LIVE, ...UNDEPLOYED]);
    expect(selectedKeys()).toEqual(UNDEPLOYED);
    expect(screen.getByTestId("projects-selected-count")).toHaveTextContent("3 selected");
    expect(screen.getByTestId("projects-bulk-delete")).toHaveTextContent("Delete 3");
    expect(deleteSelected()).toEqual(UNDEPLOYED);
  });

  it("keeps the bulk bar in sight while anything is selected, and says how many", () => {
    render(<ProjectsBody />);
    const bar = () => screen.getByTestId("projects-bulk-bar");
    const said = () => screen.getByTestId("projects-selected-announcement");
    expect(bar()).not.toHaveClass("sticky");
    expect(said()).toBeEmptyDOMElement();
    expect(said()).toHaveAttribute("role", "status");
    fireEvent.click(selectUndeployed()!);
    expect(bar()).toHaveClass("sticky", "top-0");
    expect(said()).toHaveTextContent("3 rows selected");
    // The count is not a different selection: the running apps stay unticked.
    expect(selectedKeys()).toEqual(UNDEPLOYED);
    fireEvent.click(screen.getByTestId("projects-select-clear"));
    expect(bar()).not.toHaveClass("sticky");
    expect(said()).toBeEmptyDOMElement();
  });

  it("drops a running app ticked by hand: the button's selection replaces it", () => {
    render(<ProjectsBody />);
    toggleApps();
    fireEvent.click(screen.getByRole("checkbox", { name: "Select ledger" }));
    expect(selectedKeys()).toEqual(["app:ledger"]);
    fireEvent.click(selectUndeployed()!);
    expect(selectedKeys()).toEqual(UNDEPLOYED);
  });

  it("takes only the matches with nothing deployed while searching", () => {
    render(<ProjectsBody />);
    // "d" finds a running app and two of the three empty ones.
    search("d");
    expect(rowKeys()).toEqual(["app:ledger", "app:demo-01", "app:demo-02"]);
    expect(selectUndeployed()).toHaveTextContent("Select 2 not deployed");
    fireEvent.click(selectUndeployed()!);
    expect(selectedKeys()).toEqual(["app:demo-01", "app:demo-02"]);
    expect(deleteSelected()).toEqual(["app:demo-01", "app:demo-02"]);
  });

  it("is not offered when a search leaves only running apps in the fold", () => {
    render(<ProjectsBody />);
    search("ledger");
    expect(rowKeys()).toEqual(["app:ledger"]);
    expect(selectUndeployed()).not.toBeInTheDocument();
  });

  it("takes only the apps with nothing deployed under the With apps filter", () => {
    render(<ProjectsBody />);
    filterBy("with_apps");
    fireEvent.click(selectUndeployed()!);
    expect(selectedKeys()).toEqual(UNDEPLOYED);
    expect(deleteSelected()).toEqual(UNDEPLOYED);
  });

  it("is not offered under the Sites filter, whose apps are all running", () => {
    render(<ProjectsBody />);
    filterBy("sites");
    expect(rowKeys()).toEqual(["app:status"]);
    expect(selectUndeployed()).not.toBeInTheDocument();
  });

  it("takes only the apps with nothing deployed with a search, a filter and Show hidden all on", () => {
    state.hidden = new Set(["app:ledger", "app:demo-02"]);
    render(<ProjectsBody />);
    fireEvent.click(screen.getByTestId("projects-show-hidden"));
    filterBy("with_apps");
    search("d");
    expect(rowKeys()).toEqual(["app:ledger", "app:demo-01", "app:demo-02"]);
    fireEvent.click(selectUndeployed()!);
    expect(selectedKeys()).toEqual(["app:demo-01", "app:demo-02"]);
    expect(deleteSelected()).toEqual(["app:demo-01", "app:demo-02"]);
  });

  it("leaves hidden apps out of the header and the button until Show hidden", () => {
    // The owner's case: the undeployed apps hidden for themselves.
    state.hidden = new Set(UNDEPLOYED);
    render(<ProjectsBody />);
    expect(screen.getByTestId("projects-counts")).toHaveTextContent(/^2 projects · 2 deployed apps$/);
    expect(screen.getByTestId("projects-section-apps-toggle")).toHaveTextContent("Apps without a project(2)");
    expect(selectUndeployed()).not.toBeInTheDocument();

    fireEvent.click(screen.getByTestId("projects-show-hidden"));
    expect(screen.getByTestId("projects-counts")).toHaveTextContent("2 projects · 2 deployed apps · 3 not deployed");
    fireEvent.click(selectUndeployed()!);
    expect(deleteSelected()).toEqual(UNDEPLOYED);
  });

  it("keeps each project's share state beside the fold, and a folded row hides for you only", () => {
    render(<ProjectsBody />);
    const rowOf = (key: string) => screen.getAllByTestId("projects-row").find((r) => r.getAttribute("data-row-key") === key)!;
    expect(within(rowOf("shop")).getByTestId("projects-row-share-state")).toHaveTextContent("Private·Share");

    toggleApps();
    const folded = rowOf("app:demo-01");
    // An app-only row has no share state (a project's alone); its menu hides it for you.
    expect(within(folded).queryByTestId("projects-row-share-state")).toBeNull();
    fireEvent.click(within(folded).getByTestId("projects-row-menu"));
    expect(screen.getByTestId("projects-row-hide")).toHaveTextContent("Hide for me");
    expect(screen.queryByTestId("projects-row-share")).toBeNull();
  });

  it("is never offered to a member", () => {
    state.authority = "member";
    render(<ProjectsBody />);
    expect(section("apps")).toBeInTheDocument();
    expect(selectUndeployed()).not.toBeInTheDocument();
    toggleApps();
    expect(selectUndeployed()).not.toBeInTheDocument();
  });
});

describe("Recently deleted", () => {
  it("leaves the apps scheduled for deletion out of the list for everyone", () => {
    render(<ProjectsBody />);
    toggleApps();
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

describe("a ?section=apps link (the scope switcher's apps row)", () => {
  const scrolledTo = () => vi.mocked(Element.prototype.scrollIntoView).mock.contexts;
  const appsHeading = () => screen.getByRole("heading", { name: /^Apps without a project/ });
  beforeEach(() => vi.mocked(Element.prototype.scrollIntoView).mockClear());

  it("opens the fold, which plain ?browse=1 leaves closed, and scrolls to it", () => {
    state.search = { browse: 1 };
    const plain = render(<ProjectsBody />);
    expect(appsOpen()).toBe("false");
    expect(scrolledTo()).toEqual([]);
    plain.unmount();

    state.search = { browse: 1, section: "apps" };
    render(<ProjectsBody />);
    expect(appsOpen()).toBe("true");
    expect(rowKeys()).toEqual(["shop", "notes", ...LIVE, ...UNDEPLOYED]);
    expect(scrolledTo()).toEqual([appsHeading()]);
  });

  it("is followed while the page is open, though a click had closed the fold", () => {
    state.search = { browse: 1 };
    const { rerender } = render(<ProjectsBody />);
    toggleApps();
    toggleApps();
    state.search = { browse: 1, section: "apps" };
    rerender(<ProjectsBody />);
    expect(appsOpen()).toBe("true");
    expect(scrolledTo()).toEqual([appsHeading()]);
  });

  it("clears an earlier link's search when the next one has none", () => {
    state.search = { browse: 1, section: "apps", q: "spike" };
    const { rerender } = render(<ProjectsBody />);
    expect(rowKeys()).toEqual(["app:spike-03"]);
    state.search = { browse: 1, section: "apps" };
    rerender(<ProjectsBody />);
    expect(screen.getByTestId("projects-search")).toHaveValue("");
    expect(rowKeys()).toEqual(["shop", "notes", ...LIVE, ...UNDEPLOYED]);
  });

  it("scrolls again for a link with another search, once the page shows it", () => {
    state.search = { browse: 1, section: "apps" };
    const { rerender } = render(<ProjectsBody />);
    const rowsWhenScrolled: number[] = [];
    vi.mocked(Element.prototype.scrollIntoView).mockClear().mockImplementation(() => rowsWhenScrolled.push(rowKeys().length));
    state.search = { browse: 1, section: "apps", q: "spike" };
    rerender(<ProjectsBody />);
    expect(rowsWhenScrolled).toEqual([1]);
    vi.mocked(Element.prototype.scrollIntoView).mockReset();
  });

  it("does not pull the page away from the search box while the person types", () => {
    state.search = { browse: 1, section: "apps" };
    render(<ProjectsBody />);
    vi.mocked(Element.prototype.scrollIntoView).mockClear();
    search("s");
    expect(scrolledTo()).toEqual([]);
  });

  it("is dropped by a click that closes the fold, so the same link applies again", () => {
    state.search = { browse: 1, section: "apps" };
    const { rerender } = render(<ProjectsBody />);
    toggleApps();
    expect(appsOpen()).toBe("false");
    const [{ search: rewrite }] = state.navigate.mock.lastCall as [{ search: (prev: Record<string, unknown>) => Record<string, unknown> }];
    state.search = rewrite(state.search);
    expect(state.search).toEqual({ browse: 1 });
    rerender(<ProjectsBody />);
    state.search = { browse: 1, section: "apps" };
    rerender(<ProjectsBody />);
    expect(appsOpen()).toBe("true");
  });
});
