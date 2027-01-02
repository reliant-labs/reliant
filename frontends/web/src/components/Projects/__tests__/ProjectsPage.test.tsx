// Copyright (c) 2025 Reliant Labs

/**
 * The Projects page (design §8.3): three sections (the apps folded), the filter tabs with their
 * counts, search, pin and hide through the `sidebar.projects` setting, "Get
 * the code" for an app-only row, the hosted-apps banners, and the designed
 * loading, error and empty states. In the one shell (U6): the Home of several
 * projects (the summary, with `?browse=1` to this list), Build an app, and the
 * daemonless home's Set up chats card, and what a finished claim's landing
 * (`?claimed=…&pausedSite=…&kept=…`) says.
 */

import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";

import { ResourceVisibility } from "@/gen/reliant/v1/common_pb";
import { DaemonStatus } from "@/gen/reliant/v1/daemon_registry_pb";
import { HostedAppsState, ProjectAppLink, ProjectInstallState, ProjectSchema } from "@/gen/reliant/v1/project_pb";
import { catalogFromResponse, type ProjectCatalog, type WireHostedApp, type WireProjectWithApps } from "@/services/projects/catalog";

const state = vi.hoisted(() => ({
  catalog: undefined as ProjectCatalog | undefined,
  isLoading: false,
  error: null as Error | null,
  refetch: vi.fn(),
  pinned: new Set<string>(),
  hidden: new Set<string>(),
  setPinned: vi.fn(),
  setHidden: vi.fn(),
  openAddProject: vi.fn(),
  daemons: [] as { daemonType: string }[],
  /** The registry's machine list (useDaemonList): any row, whatever its status. */
  machineRows: [] as { status: number }[],
  search: {} as Record<string, unknown>,
  navigate: vi.fn(),
  setup: "ready" as string,
  several: null as "all" | "many" | null,
  startBuilding: vi.fn(),
  goToBilling: vi.fn(),
  user: null as { id: string } | null,
}));

vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  useNavigate: () => state.navigate,
  useSearch: () => state.search,
  useParams: () => ({}),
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
  useProjectCatalog: () => ({ catalog: state.catalog, isLoading: state.isLoading, error: state.error, refetch: state.refetch }),
}));
vi.mock("@/hooks/sidebar-project-queries", () => ({
  useSidebarProjectPrefs: () => ({
    prefs: { pinned: state.pinned, hidden: state.hidden, showAll: false },
    writable: true,
    loadFailed: false,
    retry: vi.fn(),
    setPinned: state.setPinned,
    setHidden: state.setHidden,
    setShowAll: vi.fn(),
  }),
}));
// Bulk selection's role check (ProjectsPage.bulk.test.tsx covers what it changes).
vi.mock("../../Forge/orgAuthority", () => ({ useOrgAuthority: () => "admin" }));
// Sharing goes through the control plane; the share dialog has its own tests (ShareDialog.test.tsx).
vi.mock("@/services/controlPlane/config", () => ({ hasControlPlane: true }));
vi.mock("../../Sharing/ShareDialog", () => ({
  ShareDialog: ({ target }: { target: { project: { id: string; visibility?: string } } }) => (
    <div data-testid="share-dialog" data-project={target.project.id} data-visibility={target.project.visibility ?? "private"} />
  ),
}));
// The org's name for a row's share state (useShareProjectDialog).
vi.mock("@/hooks/useOrgs", () => ({ useActiveOrg: () => ({ orgs: [{ id: "acme", name: "Acme" }], active: { id: "acme", name: "Acme" } }) }));
vi.mock("@/hooks/useDaemonStatus", () => ({ useDaemonStatus: () => ({ daemons: state.daemons }) }));
vi.mock("@/store/addProjectDialogStore", () => ({ openAddProject: state.openAddProject }));
vi.mock("../../Layout/AreaShell", () => ({ AreaShell: ({ children }: { children: ReactNode }) => <>{children}</> }));
vi.mock("../../OnboardingFlow/useChatSetup", () => ({ useChatSetup: () => state.setup }));
vi.mock("../../Apps/startBuilding", () => ({ useStartBuildingApp: () => state.startBuilding }));
vi.mock("@/hooks/useGoToBilling", () => ({ useGoToBilling: (from: string) => () => state.goToBilling(from) }));
// The first-visit tour offer: a signed-in person, no machine.
vi.mock("@/lib/auth/use-auth", () => ({ useAuthIdentity: () => state.user }));
vi.mock("@/hooks/useOnboardingQueries", () => ({ useDaemonList: () => ({ data: state.machineRows }) }));
// The Overview of several projects is the blended Overview (Workloads/blend, tested on its own):
// here a stand-in drawing the header slots this page hands it, as the blended page places them.
vi.mock("../../Forge/Console/ProjectsOverview", () => ({
  ProjectsOverview: ({ headerActions, headerNavigation }: { headerActions?: ReactNode; headerNavigation?: ReactNode }) => (
    <div data-testid="projects-overview">
      <div>
        <h1>Overview</h1>
        {headerActions}
      </div>
      {headerNavigation}
    </div>
  ),
}));
// The scope the page reads, isolated from this page test.
vi.mock("../../Forge/Console/severalProjects", () => ({ useShellSeveralApps: () => state.several ? { mode: state.several, apps: [] } : null }));
vi.mock("@/hooks/apps-queries", () => ({ useApps: () => ({ apps: [], loading: false }), useOrgEnvironments: () => ({ data: undefined }) }));
// The held-deploy card has its own tests (WaitingOnBillingCard.test.tsx); here, only where the page puts it.
vi.mock("../../Apps/WaitingOnBillingCard", () => ({ WaitingOnBillingCard: () => <div data-testid="waiting-on-billing" /> }));
vi.mock("@/hooks/organization-usage-queries", () => ({ useProjectCost: () => ({ data: undefined }) }));
vi.mock("@/hooks/observability-queries", () => ({ useObservabilityOrg: () => ({ orgId: null }), usePanelQuery: () => ({ data: undefined }) }));
vi.mock("@/hooks/test-queries", () => ({ useTestPortfolio: () => ({ data: undefined, capped: false }) }));
vi.mock("../../Layout/sidebar/shellProject", () => ({
  useShellSeveral: () => ({ mode: state.several, rows: [] }),
  useShellLastPick: (select: (store: { set: () => void }) => unknown) => select({ set: vi.fn() }),
}));
// The merge dialog has its own tests (MergeProjectsDialog.test.tsx); here, only which pair it opens on.
vi.mock("../MergeProjectsDialog", () => ({
  MergeProjectsDialog: ({ source, target, onClose }: { source: { key: string }; target: { key: string }; onClose: () => void }) => (
    <div data-testid="merge-dialog" data-source={source.key} data-target={target.key}>
      <button type="button" onClick={onClose}>
        Close merge
      </button>
    </div>
  ),
}));

import { ProjectsBody } from "../ProjectsPage";
import { memoryTourStorage, setTourStorage } from "../../Onboarding/tourShell";
import { useTourStore } from "@/store/tourStore";

function hosted(name: string, over: Partial<WireHostedApp> = {}): WireHostedApp {
  return { name, createdAt: "2026-01-01T00:00:00Z", environments: [], hasStaticSite: false, sources: [], warning: "", ...over };
}

function project(
  id: string,
  over: Partial<WireProjectWithApps> & { lastActive?: string; viewerAccess?: boolean; remoteKey?: string; orgId?: string; visibility?: ResourceVisibility } = {},
): WireProjectWithApps {
  return {
    project: create(ProjectSchema, {
      id,
      name: id,
      path: `/home/me/${id}`,
      lastActive: over.lastActive ?? "2026-01-01T00:00:00Z",
      createdAt: "2025-01-01T00:00:00Z",
      updatedAt: "2025-01-01T00:00:00Z",
      viewerAccess: over.viewerAccess ?? false,
      remoteKey: over.remoteKey,
      orgId: over.orgId,
      visibility: over.visibility,
    }),
    repos: over.repos ?? [],
    apps: over.apps ?? [],
    checkouts: over.checkouts ?? [],
  };
}

function catalog(hostedAppsState = HostedAppsState.OK): ProjectCatalog {
  return catalogFromResponse({
    orgId: "org-1",
    hostedAppsState,
    projects: [
      project("shop", {
        lastActive: "2026-03-01T00:00:00Z",
        repos: [{ id: "r1", name: "shop", relativePath: "", remote: "github.com/acme/shop" }],
        apps: [{ name: "shop", repoId: "r1", subpath: "", link: ProjectAppLink.SOURCE, hosted: hosted("shop", { lastDeployedAt: "2026-02-01T00:00:00Z", hasStaticSite: true, environments: ["prod"] }) }],
        checkouts: [{ daemonId: "d1", daemonName: "cloud-machine", installState: ProjectInstallState.INSTALLED }],
      }),
      project("notes", { lastActive: "2026-02-15T00:00:00Z" }),
      project("team-api", { viewerAccess: true }),
    ],
    unlinkedApps: [hosted("ledger", { environments: ["prod", "staging"], sources: [{ remote: "github.com/acme/ledger", subpath: "", commit: "abc", lastSeenAt: "" }] })],
  });
}

const openApps = () => fireEvent.click(screen.getByTestId("projects-section-apps-toggle"));

const sectionKeys = (id: string) =>
  within(screen.getByTestId(`projects-section-${id}`))
    .getAllByTestId("projects-row")
    .map((row) => row.getAttribute("data-row-key"));

beforeEach(() => {
  state.setup = "ready";
  state.several = null;
  state.startBuilding.mockReset();
  state.catalog = catalog();
  state.isLoading = false;
  state.error = null;
  state.pinned = new Set();
  state.hidden = new Set();
  state.daemons = [];
  state.machineRows = [];
  state.search = {};
  state.user = null;
  vi.clearAllMocks();
});

describe("the Projects page", () => {
  it("never says group: a folder is the word for a set of projects", () => {
    render(<ProjectsBody />);
    openApps();
    const labels = [...document.body.querySelectorAll("[aria-label],[title],[placeholder]")].flatMap((el) =>
      ["aria-label", "title", "placeholder"].map((name) => el.getAttribute(name) ?? ""),
    );
    // role="group" is markup, not words a person reads.
    expect([document.body.textContent, ...labels].join(" | ")).not.toMatch(/\bgroups?\b/i);
  });

  it("lists your projects, shared ones and apps without a project, each row opening its page", () => {
    render(<ProjectsBody />);
    openApps();
    expect(sectionKeys("yours")).toEqual(["shop", "notes"]);
    expect(sectionKeys("shared")).toEqual(["team-api"]);
    expect(sectionKeys("apps")).toEqual(["app:ledger"]);
    expect(screen.getByRole("link", { name: "Open shop" })).toHaveAttribute("href", "/projects/shop");
    expect(screen.getByRole("link", { name: "Open the ledger app" })).toHaveAttribute("href", "/forge/p/ledger");
    expect(screen.getByTestId("projects-counts")).toHaveTextContent("3 projects · 2 deployed apps");
    // The app-only row says where it runs and where its code is.
    const ledger = screen.getByRole("link", { name: "Open the ledger app" });
    expect(ledger).toHaveTextContent("github.com/acme/ledger");
    expect(ledger).toHaveTextContent("prod, staging");
  });

  it("filters by tab, with each tab's count", () => {
    render(<ProjectsBody />);
    const counts = Object.fromEntries(
      ["all", "with_apps", "sites", "code_only"].map((id) => [id, screen.getByTestId(`projects-filter-${id}`).textContent]),
    );
    expect(counts).toEqual({ all: "All4", with_apps: "With apps2", sites: "Sites1", code_only: "Code only2" });
    fireEvent.click(screen.getByTestId("projects-filter-sites"));
    expect(screen.getAllByTestId("projects-row").map((r) => r.getAttribute("data-row-key"))).toEqual(["shop"]);
    fireEvent.click(screen.getByTestId("projects-filter-code_only"));
    expect(screen.getAllByTestId("projects-row").map((r) => r.getAttribute("data-row-key"))).toEqual(["notes", "team-api"]);
  });

  it("keeps the filter in the URL, and opens on U6's ?show=apps|sites links", () => {
    state.search = { show: "sites" };
    render(<ProjectsBody />);
    expect(screen.getByTestId("projects-filter-sites")).toHaveAttribute("aria-pressed", "true");
    expect(screen.getAllByTestId("projects-row").map((r) => r.getAttribute("data-row-key"))).toEqual(["shop"]);
    fireEvent.click(screen.getByTestId("projects-filter-code_only"));
    const { search } = state.navigate.mock.calls.at(-1)![0] as { search: (prev: Record<string, unknown>) => Record<string, unknown> };
    expect(search({ show: "sites" })).toEqual({ show: "code" });
  });

  it("searches, and says so when nothing matches", () => {
    render(<ProjectsBody />);
    fireEvent.change(screen.getByTestId("projects-search"), { target: { value: "ledg" } });
    expect(screen.getAllByTestId("projects-row").map((r) => r.getAttribute("data-row-key"))).toEqual(["app:ledger"]);
    fireEvent.change(screen.getByTestId("projects-search"), { target: { value: "zzz" } });
    expect(screen.getByTestId("projects-no-match")).toHaveTextContent("Nothing matches “zzz”");
  });

  it("puts a pinned row first in its section and keeps hidden ones behind Show hidden", () => {
    state.pinned = new Set(["notes"]);
    state.hidden = new Set(["team-api"]);
    render(<ProjectsBody />);
    expect(sectionKeys("yours")).toEqual(["notes", "shop"]);
    expect(screen.queryByTestId("projects-section-shared")).toBeNull();
    fireEvent.click(screen.getByTestId("projects-show-hidden"));
    expect(sectionKeys("shared")).toEqual(["team-api"]);
  });

  it("pins and hides through the row menu", () => {
    render(<ProjectsBody />);
    openApps();
    const row = screen.getAllByTestId("projects-row").find((r) => r.getAttribute("data-row-key") === "app:ledger")!;
    fireEvent.click(within(row).getByTestId("projects-row-menu"));
    fireEvent.click(screen.getByTestId("projects-row-pin"));
    expect(state.setPinned).toHaveBeenCalledWith("app:ledger", true);
    fireEvent.click(within(row).getByTestId("projects-row-menu"));
    fireEvent.click(screen.getByTestId("projects-row-hide"));
    expect(state.setHidden).toHaveBeenCalledWith("app:ledger", true);
  });

  it("says whether each of your projects is private or shared, with Share on the row; a shared-with-you row offers nothing", () => {
    state.catalog = catalogFromResponse({
      orgId: "acme",
      hostedAppsState: HostedAppsState.OK,
      projects: [
        project("shop", { orgId: "acme" }),
        project("docs", { orgId: "acme", visibility: ResourceVisibility.ORG }),
        project("team-api", { orgId: "acme", viewerAccess: true, visibility: ResourceVisibility.ORG }),
      ],
      unlinkedApps: [],
    });
    render(<ProjectsBody />);
    const rowOf = (key: string) => screen.getAllByTestId("projects-row").find((r) => r.getAttribute("data-row-key") === key)!;
    const shop = within(rowOf("shop")).getByTestId("projects-row-share-state");
    expect(shop).toHaveTextContent("Private·Share");
    expect(within(rowOf("docs")).getByTestId("projects-row-share-state")).toHaveTextContent("Shared with Acme·Share");
    expect(within(rowOf("team-api")).queryByTestId("projects-row-share-state")).toBeNull();

    fireEvent.click(shop);
    expect(screen.getByTestId("share-dialog")).toHaveAttribute("data-project", "shop");
    // A shared project's row shares too: the same button, the same dialog.
    fireEvent.click(within(rowOf("docs")).getByRole("button", { name: /^Share docs/ }));
    expect(screen.getByTestId("share-dialog")).toHaveAttribute("data-project", "docs");

    // The row menu says it too, and a viewer's row menu has no share item.
    fireEvent.click(within(rowOf("docs")).getByTestId("projects-row-menu"));
    expect(screen.getByTestId("projects-row-share")).toHaveTextContent(/^Share…$/);
    fireEvent.click(within(rowOf("team-api")).getByTestId("projects-row-menu"));
    expect(screen.queryByTestId("projects-row-share")).toBeNull();
  });

  it("hides for you only, by its words", () => {
    render(<ProjectsBody />);
    const row = screen.getAllByTestId("projects-row").find((r) => r.getAttribute("data-row-key") === "shop")!;
    fireEvent.click(within(row).getByTestId("projects-row-menu"));
    expect(screen.getByTestId("projects-row-hide")).toHaveTextContent("Hide for me");
  });

  it("gets an app's code: the clone flow from its source when a cloud machine can clone, else the add-project choices", () => {
    state.daemons = [{ daemonType: "cloud" }];
    const { unmount } = render(<ProjectsBody />);
    openApps();
    fireEvent.click(screen.getByTestId("projects-get-code"));
    expect(state.openAddProject).toHaveBeenLastCalledWith("clone", { repoUrl: "https://github.com/acme/ledger" });
    unmount();
    state.daemons = [];
    render(<ProjectsBody />);
    openApps();
    fireEvent.click(screen.getByTestId("projects-get-code"));
    expect(state.openAddProject).toHaveBeenLastCalledWith(undefined, { repoUrl: "https://github.com/acme/ledger" });
  });

  it("says when the org's apps cannot be read", () => {
    state.catalog = catalog(HostedAppsState.NO_ACCESS);
    const { unmount } = render(<ProjectsBody />);
    expect(screen.getByTestId("projects-apps-no-access")).toBeInTheDocument();
    expect(screen.queryByTestId("projects-section-apps")).toBeNull();
    unmount();
    state.catalog = catalog(HostedAppsState.UNAVAILABLE);
    render(<ProjectsBody />);
    fireEvent.click(within(screen.getByTestId("projects-apps-unavailable")).getByRole("button", { name: "Try again" }));
    expect(state.refetch).toHaveBeenCalled();
  });

  it("has designed loading, error and empty states", () => {
    state.catalog = undefined;
    state.isLoading = true;
    const { rerender } = render(<ProjectsBody />);
    expect(screen.getByTestId("projects-loading")).toBeInTheDocument();
    state.isLoading = false;
    state.error = new Error("boom");
    rerender(<ProjectsBody />);
    expect(screen.getByTestId("projects-error")).toHaveTextContent("boom");
    // A ConnectError reads as its sentence, not "[permission_denied] …".
    state.error = new ConnectError("you are not a member of this organization", Code.PermissionDenied);
    rerender(<ProjectsBody />);
    expect(screen.getByTestId("projects-error")).toHaveTextContent("you are not a member of this organization");
    expect(screen.getByTestId("projects-error")).not.toHaveTextContent("[permission_denied]");
    state.error = null;
    state.catalog = catalogFromResponse({ orgId: "org-1", hostedAppsState: HostedAppsState.OK, projects: [], unlinkedApps: [] });
    rerender(<ProjectsBody />);
    fireEvent.click(within(screen.getByTestId("projects-empty")).getByRole("button", { name: "Clone a repository" }));
    expect(state.openAddProject).toHaveBeenCalledWith("clone");
  });

  it("links the org's Observability and adds a project from the header", () => {
    render(<ProjectsBody />);
    expect(screen.getByRole("link", { name: "Observability" })).toHaveAttribute("href", "/forge/observability");
    fireEvent.click(screen.getByRole("button", { name: "Add project" }));
    expect(state.openAddProject).toHaveBeenCalledWith();
  });
});

describe("merging two projects of one repository", () => {
  const rowOf = (key: string) => screen.getAllByTestId("projects-row").find((r) => r.getAttribute("data-row-key") === key)!;

  it("offers each of the person's duplicates a merge into the other, and opens the dialog on that pair", () => {
    state.catalog = catalogFromResponse({
      orgId: "org-1",
      hostedAppsState: HostedAppsState.OK,
      projects: [
        project("shop", { remoteKey: "github.com/acme/shop", checkouts: [{ daemonId: "d1", daemonName: "laptop", installState: ProjectInstallState.INSTALLED }] }),
        project("shop-2", { remoteKey: "github.com/acme/shop" }),
        project("notes", { remoteKey: "github.com/acme/notes" }),
        project("team-shop", { remoteKey: "github.com/acme/shop", viewerAccess: true }),
      ],
      unlinkedApps: [],
    });
    render(<ProjectsBody />);
    // One project of its repository, or a shared one: no merge.
    for (const key of ["notes", "team-shop"]) {
      fireEvent.click(within(rowOf(key)).getByTestId("projects-row-menu"));
      expect(screen.queryByTestId("projects-row-merge")).toBeNull();
      fireEvent.keyDown(document.activeElement ?? document.body, { key: "Escape" });
    }
    fireEvent.click(within(rowOf("shop-2")).getByTestId("projects-row-menu"));
    const merge = screen.getAllByTestId("projects-row-merge");
    expect(merge.map((item) => item.textContent)).toEqual(["Merge into shop…"]);
    fireEvent.click(merge[0]);
    const dialog = screen.getByTestId("merge-dialog");
    expect(dialog).toHaveAttribute("data-source", "shop-2");
    expect(dialog).toHaveAttribute("data-target", "shop");
    fireEvent.click(screen.getByRole("button", { name: "Close merge" }));
    expect(screen.queryByTestId("merge-dialog")).toBeNull();
  });
});

describe("ProjectsBody with several projects in the shell", () => {
  it.each(["all", "many"] as const)("offers Add project and browsing in the %s Overview header", (several) => {
    state.several = several;
    render(<ProjectsBody />);
    const overview = screen.getByTestId("projects-overview");
    const heading = within(overview).getByRole("heading", { name: "Overview" });
    const add = within(heading.parentElement!).getByRole("button", { name: "Add project" });
    fireEvent.click(add);
    expect(state.openAddProject).toHaveBeenCalledWith();
    const browse = within(overview).getByRole("link", { name: "Browse all projects" });
    expect(browse).toHaveAttribute("href", "/projects?browse=1");
    fireEvent.click(browse);
    expect(state.navigate).toHaveBeenCalledWith({ href: "/projects?browse=1" });
    expect(screen.queryByTestId("projects-row")).toBeNull();
  });

  it.each([["onboard", "/onboarding"], ["connect-machine", "/settings/machines"]])("keeps Connect a machine primary and Add project available for %s", (setup, href) => {
    state.several = "all";
    state.setup = setup;
    render(<ProjectsBody />);
    const overview = screen.getByTestId("projects-overview");
    expect(within(overview).getByRole("link", { name: "Connect a machine" })).toHaveAttribute("href", href);
    fireEvent.click(within(overview).getByRole("button", { name: "Add project" }));
    expect(state.openAddProject).toHaveBeenCalledWith();
  });

  it.each(["all", "many"] as const)("shows the list a filter names (the retired /apps and /sites), with %s projects", (several) => {
    state.several = several;
    for (const show of ["apps", "sites", "code"]) {
      state.search = { show };
      const view = render(<ProjectsBody />);
      expect(screen.getByTestId("projects-page")).not.toHaveAttribute("data-mode", "home");
      view.unmount();
    }
  });

  it("lists every project when asked to browse", () => {
    state.several = "all";
    state.search = { browse: 1 };
    render(<ProjectsBody />);
    expect(screen.getAllByTestId("projects-row").length).toBeGreaterThan(0);
  });
});

describe("ProjectsBody's held deploys", () => {
  const before = (first: Element, second: Element) => expect(first.compareDocumentPosition(second) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();

  it("leads the list's cards, under the header", () => {
    state.setup = "onboard";
    render(<ProjectsBody />);
    before(screen.getByRole("heading", { level: 1, name: "Projects" }), screen.getByTestId("waiting-on-billing"));
    before(screen.getByTestId("waiting-on-billing"), screen.getByTestId("set-up-chats-card"));
  });

  it("is above the Overview of several projects", () => {
    state.several = "all";
    render(<ProjectsBody />);
    before(screen.getByTestId("waiting-on-billing"), screen.getByTestId("projects-overview"));
  });
});

describe("ProjectsBody's Build an app", () => {
  it("starts building an app", () => {
    render(<ProjectsBody />);
    fireEvent.click(screen.getByRole("button", { name: "Build an app" }));
    expect(state.startBuilding).toHaveBeenCalledTimes(1);
  });
});

/**
 * The daemonless home (U6): a person who cannot run a chat yet lands here,
 * and the way to set chats up leads the page.
 */
describe("ProjectsBody's Set up chats card", () => {
  it.each([
    ["onboard", "/onboarding"],
    ["connect-machine", "/settings/machines"],
  ])("leads the page for %s, linking to %s", (setup, href) => {
    state.setup = setup;
    render(<ProjectsBody />);
    const card = screen.getByTestId("set-up-chats-card");
    expect(card).toHaveTextContent("Agents need a computer: it's where they read and change your code");
    const link = within(card).getByRole("link", { name: "Set up" });
    expect(link).toHaveAttribute("href", href);
    fireEvent.click(link);
    expect(state.navigate).toHaveBeenCalledWith({ href });
  });

  it("never asks a person who has a machine that cannot run chats to connect one", () => {
    state.setup = "connect-machine";
    state.machineRows = [{ status: DaemonStatus.FAILED }];
    render(<ProjectsBody />);
    const card = screen.getByTestId("set-up-chats-card");
    expect(card).toHaveTextContent("Yours can't run chats right now");
    expect(card).not.toHaveTextContent(/connect/i);
    expect(within(card).getByRole("link", { name: "Check machine" })).toHaveAttribute("href", "/settings/machines");
    expect(screen.queryByRole("link", { name: "Connect a machine" })).toBeNull();
    expect(screen.getByRole("link", { name: "Check your machine" })).toHaveAttribute("href", "/settings/machines");
  });

  it("an empty list says check the machine, not connect one, to a person who has one", () => {
    state.setup = "connect-machine";
    state.machineRows = [{ status: DaemonStatus.DISCONNECTED }];
    state.catalog = catalogFromResponse({ orgId: "org-1", hostedAppsState: HostedAppsState.OK, projects: [], unlinkedApps: [] });
    render(<ProjectsBody />);
    const empty = screen.getByTestId("projects-empty");
    expect(within(empty).getByRole("link", { name: "Check your machine" })).toHaveAttribute("href", "/settings/machines");
    expect(empty).toHaveTextContent("yours can't take one right now");
    expect(screen.queryByText(/Connect one/)).toBeNull();
  });

  it.each(["ready", "checking", "unknown"])("is not there for %s", (setup) => {
    state.setup = setup;
    render(<ProjectsBody />);
    expect(screen.queryByTestId("set-up-chats-card")).toBeNull();
  });
});

describe("ProjectsBody's tour offer (Onboarding/TourOffer.tsx)", () => {
  beforeEach(() => {
    setTourStorage(memoryTourStorage());
    useTourStore.getState().reset();
  });

  it("offers a fresh person with no machine the tour, forge selected, below Set up chats", async () => {
    state.setup = "onboard";
    state.user = { id: "u1" };
    await act(async () => {
      await useTourStore.getState().loadState();
    });
    render(<ProjectsBody />);
    const offer = screen.getByTestId("tour-offer");
    expect(offer).toHaveAttribute("data-preselect", "forge");
    expect(screen.getByTestId("set-up-chats-card").compareDocumentPosition(offer) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it("is not there while signed out", async () => {
    state.user = null;
    await act(async () => {
      await useTourStore.getState().loadState();
    });
    render(<ProjectsBody />);
    expect(screen.queryByTestId("tour-offer")).toBeNull();
  });
});

/**
 * With no machine, Add project cannot work (a project's code lives on a
 * machine): connecting one leads the header, and an empty list leads with
 * what works without one, deploying an app. A person with a machine sees the
 * page as before.
 */
describe("ProjectsBody with no machine connected", () => {
  const header = () => screen.getByRole("heading", { level: 1, name: "Projects" }).closest("div.flex")!.parentElement!;
  const emptyCatalog = () => catalogFromResponse({ orgId: "org-1", hostedAppsState: HostedAppsState.OK, projects: [], unlinkedApps: [] });

  it.each([
    ["onboard", "/onboarding"],
    ["connect-machine", "/settings/machines"],
  ])("leads the header with Connect a machine for %s (%s), and keeps Add project as a quieter link", (setup, href) => {
    state.setup = setup;
    render(<ProjectsBody />);
    const connect = within(header()).getByRole("link", { name: "Connect a machine" });
    expect(connect).toHaveAttribute("href", href);
    expect(connect.className).toContain("bg-accent");
    // Add project is no longer the header's filled action, but still one click away.
    const add = within(header()).getByRole("button", { name: "Add project" });
    expect(add).toHaveAttribute("data-testid", "projects-add-project");
    expect(add.className).not.toContain("bg-accent");
    fireEvent.click(add);
    expect(state.openAddProject).toHaveBeenCalledWith();
  });

  it("puts no primary in the header while the machine list is still being read", () => {
    state.setup = "checking";
    render(<ProjectsBody />);
    expect(within(header()).queryByRole("link", { name: "Connect a machine" })).toBeNull();
    expect(within(header()).queryByRole("button", { name: "Add project" })).toBeNull();
  });

  it.each(["ready", "unknown"])("keeps Add project as the header's primary for %s", (setup) => {
    state.setup = setup;
    render(<ProjectsBody />);
    expect(within(header()).getByRole("button", { name: "Add project" }).className).toContain("bg-accent");
    expect(screen.queryByRole("link", { name: "Connect a machine" })).toBeNull();
    expect(screen.queryByTestId("projects-add-project")).toBeNull();
  });

  it("leads an empty list with deploying an app, then connecting a machine; Clone and Open say they need one", () => {
    state.setup = "connect-machine";
    state.catalog = emptyCatalog();
    render(<ProjectsBody />);
    const empty = screen.getByTestId("projects-empty");
    expect(empty).toHaveAttribute("data-machine", "none");
    const deploy = within(empty).getByTestId("projects-deploy-first-app");
    const noProjects = within(empty).getByRole("heading", { name: "No projects yet" });
    // What works without a machine comes first.
    expect(deploy.compareDocumentPosition(noProjects) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(within(empty).getByRole("link", { name: "Connect a machine" })).toHaveAttribute("href", "/settings/machines");
    const clone = within(empty).getByRole("button", { name: "Clone a repository" });
    expect(clone).toHaveAccessibleDescription("Cloning a repository or opening a folder needs a connected machine.");
    expect(within(empty).getByRole("button", { name: "Open a folder" })).toHaveAccessibleDescription(/needs a connected machine/);
    fireEvent.click(clone);
    expect(state.openAddProject).toHaveBeenCalledWith("clone");
    // Needs no machine: a project that lives in Reliant only.
    fireEvent.click(within(empty).getByRole("button", { name: "Start without a repo" }));
    expect(state.openAddProject).toHaveBeenLastCalledWith("new");
  });

  it("shows the empty list as before to a person with a machine", () => {
    state.catalog = emptyCatalog();
    render(<ProjectsBody />);
    const empty = screen.getByTestId("projects-empty");
    expect(empty).not.toHaveAttribute("data-machine");
    expect(within(empty).queryByTestId("projects-deploy-first-app")).toBeNull();
    expect(within(empty).queryByRole("link", { name: "Connect a machine" })).toBeNull();
  });
});

describe("the landing of a finished claim (?claimed=)", () => {
  // jsdom has no layout, so no scrollIntoView; the claimed row scrolls itself into view.
  const scrollIntoView = vi.fn();
  beforeEach(() => {
    Element.prototype.scrollIntoView = scrollIntoView;
  });

  it("says the app is yours now, highlights its row, and drops the params but keeps the filter", async () => {
    state.search = { show: "apps", claimed: "shop" };
    render(<ProjectsBody />);
    expect(await screen.findByTestId("apps-claimed")).toHaveTextContent("shop is yours now");
    expect(screen.queryByTestId("apps-claimed-paused")).toBeNull();
    // Listed already, so nothing about it taking a moment.
    expect(screen.getByTestId("apps-claimed")).not.toHaveTextContent(/take a moment/);
    const rows = screen.getAllByTestId("projects-row");
    expect(rows.filter((row) => row.getAttribute("data-highlighted") === "true").map((row) => row.getAttribute("data-row-key"))).toEqual(["shop"]);
    expect(scrollIntoView).toHaveBeenCalled();
    expect(state.navigate).toHaveBeenCalledWith(expect.objectContaining({ to: ".", replace: true }));
    const call = state.navigate.mock.calls.find(([arg]) => typeof arg?.search === "function" && "claimed" in arg.search({}));
    expect(call).toBeDefined();
    const [{ search: next }] = call as [{ search: (prev: object) => object }];
    expect(next({ show: "apps", claimed: "shop", pausedSite: "blog", kept: "claimed" })).toEqual({
      show: "apps",
      claimed: undefined,
      pausedSite: undefined,
      kept: undefined,
    });
  });

  it("highlights an app with no code here by its own row", async () => {
    state.search = { show: "apps", claimed: "ledger" };
    render(<ProjectsBody />);
    await screen.findByTestId("apps-claimed");
    const highlighted = screen.getAllByTestId("projects-row").filter((row) => row.getAttribute("data-highlighted") === "true");
    expect(highlighted.map((row) => row.getAttribute("data-row-key"))).toEqual(["app:ledger"]);
  });

  it("says an app not listed yet can take a moment, and highlights nothing", async () => {
    state.search = { show: "apps", claimed: "fresh" };
    render(<ProjectsBody />);
    expect(await screen.findByTestId("apps-claimed")).toHaveTextContent(/fresh is yours now\. It can take a moment to appear/);
    expect(screen.getAllByTestId("projects-row").some((row) => row.hasAttribute("data-highlighted"))).toBe(false);
  });

  it.each([
    ["claimed", /you chose free hosting for the site you claimed/i],
    ["existing", /you kept free hosting where it was/i],
  ] as const)("names the paused free site and offers billing (kept %s)", async (kept, said) => {
    state.search = { show: "apps", claimed: "shop", pausedSite: "blog", kept };
    render(<ProjectsBody />);
    const note = await screen.findByTestId("apps-claimed-paused");
    expect(note).toHaveTextContent(said);
    expect(note).toHaveTextContent(/blog is paused/i);
    fireEvent.click(within(note).getByRole("button", { name: "Review billing" }));
    expect(state.goToBilling).toHaveBeenCalledWith("upgrade");
  });

  it("shows nothing without a claim", () => {
    render(<ProjectsBody />);
    expect(screen.queryByTestId("apps-claimed")).toBeNull();
    expect(screen.getAllByTestId("projects-row").some((row) => row.hasAttribute("data-highlighted"))).toBe(false);
  });
});
