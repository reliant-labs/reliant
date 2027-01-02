// Copyright (c) 2025 Reliant Labs

/**
 * Projects (`/o/<org>/projects`): the org's projects and its apps, one list
 * (control-plane docs/design/unified-shell-and-projects.md §8.3, R4).
 *
 *   Your projects          name, repos, the machines it is on, its apps as
 *                          chips with live state, last activity
 *   Shared with the org    teammates' projects shared with you (read-only)
 *   Apps without a project org apps none of those projects contain, folded:
 *                          each with its environments, its source remote and
 *                          "Get the code"
 *
 * Filters All / With apps / Sites / Code only (with counts), a search, and
 * the order every project surface uses: pinned first, then recent activity
 * (services/projects/catalog.ts). Pin and hide are the person's own, per org,
 * in the `sidebar.projects` setting the sidebar reads too; a hidden row stays
 * reachable here behind "Show hidden". Hide says "for me": people read a bare
 * Hide as taking the project away from everyone. Each of the person's own
 * projects of an org says whether it is private or shared with the org, and
 * that state opens the share dialog (ShareProjectDialog). The data is one request,
 * `ListProjectsWithApps`, through useProjectCatalog; the link between a
 * project's code and an org app is the server's, never re-derived here.
 *
 * App-only rows are not projects, and project sharing doesn't limit who in the
 * org reads them (deploy:read does): their section says so.
 *
 * App-only rows sit under one fold, "Apps without a project (N)", the ones
 * with a live environment first. It starts closed, and starts open when the
 * page was asked for apps (a search, typed or `?q=`, the With apps or Sites
 * filter, or a claim of one of them), or when there is no project at all; a
 * click opens or closes it whatever the start. `?section=apps` (the scope
 * switcher's row of them) opens it and scrolls to it. An org owner or admin can select its apps with nothing deployed, and
 * only those, at once, to delete through BulkDeleteDialog. Apps scheduled for
 * deletion are not listed at all, except to an owner or admin, under a folded
 * "Recently deleted" with each one's purge date and a link to its Cancel
 * deletion. The same section lists first the deleted projects the server lets
 * the person restore, whatever their role, each with Restore
 * (ProjectsFolds.tsx); what came back is said in a notice above it.
 *
 * A row opens the project's page (projectPath), or for an app-only row the
 * app's console (appPath). One responsive page: no `/m` twin (§10.5). A
 * repository that became two of the person's own projects (one remote_key)
 * offers "Merge into …" in each of their row menus (MergeProjectsDialog).
 *
 * Each row has a checkbox, and Select all takes the rows the filter and
 * search list now. A selection can be hidden in one write, or deleted
 * (BulkDeleteDialog): your own projects, and app-only apps for an org owner
 * or admin. A row Delete leaves out says why, and can still be hidden. While
 * anything is selected the bar that acts on it stays in sight.
 *
 * In the one shell (U6) this is the nav's Projects entry. With several
 * projects chosen it is their Home, the summary rows alone (ProjectsOverview),
 * and this list is one click away at `?browse=1`. A person who cannot run a
 * chat yet lands here (the daemonless home), so the way to set chats up leads
 * the page: the header's primary action is Connect a machine, while Add project
 * remains available for starting without a repo; an empty list leads with
 * deploying an app, which also needs no machine. The filters keep U6's first Projects page's values
 * (`?show=apps|sites`), which the retired /apps and /sites redirect to; `?q=`
 * opens the list already searched.
 *
 * A finished claim lands on `?show=apps&claimed=<app>` (with `pausedSite`
 * and `kept` when the claimer chose between two free sites): the page says
 * the app is theirs, what to do next and which site is paused
 * (Apps/ClaimedBanner.tsx), highlights the app's row once, and drops the
 * params.
 *
 * A person with no project or app yet gets the welcome first
 * (Onboarding/WelcomePanel.tsx). It stands in for the set-up and tour cards,
 * the empty list and the header's actions until they dismiss it.
 */

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Link, useNavigate, useSearch } from "@tanstack/react-router";
import { Activity, AppWindow, Cloud, Download, Eye, EyeOff, FolderGit2, FolderPlus, GitMerge, Laptop, Lock, MessageSquare, MoreHorizontal, Pin, PinOff, Plus, Settings2, Trash2, Users } from "lucide-react";

import { userMessage } from "@reliantlabs/forge-web-runtime";

import AlertBanner from "@/components/forge-ui/alert_banner";
import Button from "@/components/forge-ui/button";
import DropdownMenu, { type MenuItem } from "@/components/forge-ui/dropdown_menu";
import { FilterBar, FilterChip, FilterSearch } from "@/components/forge-ui/filter_bar";
import PageHeader, { type PageHeaderAction } from "@/components/forge-ui/page_header";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import Tooltip from "@/components/forge-ui/tooltip";
import { isCloudDaemon } from "@/components/Projects/picker/format";
import { useProjectCatalog } from "@/hooks/project-catalog-queries";
import { useActiveOrg } from "@/hooks/useOrgs";
import { useDeletedProjects } from "@/hooks/project-queries";
import { useSidebarProjectPrefs } from "@/hooks/sidebar-project-queries";
import { useDaemonStatus } from "@/hooks/useDaemonStatus";
import { useDaemonList } from "@/hooks/useOnboardingQueries";
import { appPath, projectChatsPath, projectPath, projectsPath } from "@/lib/paths";
import { formatAbsoluteTime, formatRelativeTime } from "@/lib/relativeTime";
import { cn } from "@/lib/utils";
import {
  CATALOG_FILTERS,
  filterCounts,
  listCatalog,
  isUndeployedAppRow,
  listScheduled,
  rowApps,
  type AppChipModel,
  type AppOnlyCatalogRow,
  type CatalogFilter,
  type HostedAppsState,
  type ListedRow,
  type ProjectCatalogRow,
} from "@/services/projects/catalog";
import { bulkSelectionOf, deleteBlockOf, type BulkTarget } from "@/services/projects/bulkDelete";
import { mergeTargetLabel, mergeTargets } from "@/services/projects/projectMerge";
import { appSourceRemote, appTally, appTallyLabel, cloneUrlOf, projectsPageSections, visibleRows, type ProjectsSection } from "@/services/projects/projectsPage";
import { deletedProjectsMatching, type RestoreReport } from "@/services/projects/restore";
import { openAddProject } from "@/store/addProjectDialogStore";

import { ClaimedBanner, useClaimedApp, WaitingOnBillingBesideClaim } from "../Apps/ClaimedBanner";
import { useStartBuildingApp } from "../Apps/startBuilding";
import { WaitingOnBillingCard } from "../Apps/WaitingOnBillingCard";
import { orgPath } from "../Forge/Console/paths";
import { useOrgAuthority, type OrgAuthority } from "../Forge/orgAuthority";
import { ProjectsOverview } from "../Forge/Console/ProjectsOverview";
import { GroupShareWarning } from "../Layout/scope/GroupShareWarning";
import { AreaShell } from "../Layout/AreaShell";
import { useShellSeveral } from "../Layout/sidebar/shellProject";
import { ForgeFirstRun } from "../ForgeShell/ForgeFirstRun";
import { chatSetupNeeded, chatSetupPath } from "../OnboardingFlow/onboardingGatePolicy";
import { SetUpChatsCard } from "../OnboardingFlow/SetUpChatsCard";
import { useChatSetup } from "../OnboardingFlow/useChatSetup";
import { TourOfferCard } from "../Onboarding/TourOffer";
import { useAnnounceWelcome } from "../Onboarding/welcomeOnScreen";
import { useOnboardingChecklistStore } from "@/store/onboardingChecklistStore";
import { WelcomePanel } from "../Onboarding/WelcomePanel";
import { hasMadeSomething, nothingMadeYet, useWelcome } from "../Onboarding/welcomeState";
import { ProjectShareStateButton, useShareProjectDialog } from "../Sharing/ProjectShareState";
import { canShareProject } from "../Sharing/shareTargets";
import { AppChip } from "./AppChip";
import { scrollToAppsSection } from "./appsSection";
import { BulkDeleteDialog } from "./BulkDeleteDialog";
import { MergeProjectsDialog } from "./MergeProjectsDialog";
import { RecentlyDeletedSection, SectionFoldHeading } from "./ProjectsFolds";
import { ProjectRowSummary } from "./ProjectRowSummary";
import { ADD_PROJECT_LABEL, CHECK_MACHINE_LABEL, CLONE_REPOSITORY_LABEL, CONNECT_MACHINE_LABEL, NEW_PROJECT_LABEL, NO_CHECKOUT_PROJECT_COPY, NO_CHECKOUT_PROJECT_LABEL, OPEN_FOLDER_LABEL, PROJECT_MACHINE_NOT_READY_COPY, PROJECT_NEEDS_MACHINE_COPY } from "./projectCopy";

export function ProjectsPage() {
  // The Home is a dashboard, as wide as the console's Overview; the list keeps the reading width.
  const home = useProjectsHome();
  return (
    <AreaShell areaPath={projectsPath()} areaLabel="Projects" areaNoun="projects" learn="overview" full={home}>
      <ProjectsBody />
    </AreaShell>
  );
}

/**
 * Whether the page is the Home of several projects (ProjectsOverview) rather
 * than the list: several projects in the shell, and no `?browse=`, `?show=` or
 * `?q=` asking for the list. A filter or a search in the URL (the retired
 * /apps and /sites pages' redirects, a claim's landing) is a list the person
 * asked for.
 */
function useProjectsHome(): boolean {
  const { show, browse, q } = useSearch({ strict: false }) as { show?: unknown; browse?: unknown; q?: unknown };
  const { mode: several } = useShellSeveral();
  return !!several && browse === undefined && q === undefined && filterOfShow(show) === "all";
}

/** "Get the code" for an app: clone its recorded source when a cloud machine can, else the Add project choices. */
export function useGetTheCode(): (app: AppChipModel) => void {
  const { daemons } = useDaemonStatus();
  const canClone = daemons.some((daemon) => isCloudDaemon(daemon.daemonType));
  return (app) => {
    const remote = appSourceRemote(app);
    // A remote that is not a canonical host/owner/repo pre-fills nothing.
    const repoUrl = remote ? cloneUrlOf(remote) : null;
    openAddProject(repoUrl && canClone ? "clone" : undefined, repoUrl ? { repoUrl } : undefined);
  };
}

/**
 * The filter in the URL (`?show=apps|sites|code`), so a refresh, Back and a
 * shared link keep it. `apps` and `sites` are the values U6's first Projects
 * page used, kept so its links still open the same view.
 */
const SHOW_OF: Record<CatalogFilter, string | undefined> = { all: undefined, with_apps: "apps", sites: "sites", code_only: "code" };

export function filterOfShow(show: unknown): CatalogFilter {
  if (show === "apps") return "with_apps";
  if (show === "sites") return "sites";
  if (show === "code") return "code_only";
  return "all";
}

export function ProjectsBody() {
  const { catalog, isLoading, error, refetch } = useProjectCatalog();
  const { prefs, writable, setPinned, setHidden, setHiddenMany } = useSidebarProjectPrefs();
  const authority = useOrgAuthority();
  const { show, q, section: asked } = useSearch({ strict: false }) as { show?: unknown; q?: string; section?: "apps" };
  // Several projects in the shell: this page is their Home, the summary rows alone (U6b).
  const home = useProjectsHome();
  const navigate = useNavigate();
  const [filter, setFilterState] = useState<CatalogFilter>(() => filterOfShow(show));
  // Once the search, filter or apps fold is changed here, a link's `?q=` or `?section=` no longer
  // describes the page: drop them, so the same link applies again, and keep the list (`browse`).
  const fromLink = q !== undefined || asked !== undefined;
  const unlinked = (prev: Record<string, unknown>) => (fromLink ? { ...prev, q: undefined, section: undefined, browse: 1 } : prev);
  // Folds the person has clicked open or closed; the rest are as foldOpen starts them.
  const [folds, setFolds] = useState<Record<string, boolean>>({});
  const setFilter = (next: CatalogFilter) => {
    setFilterState(next);
    // Asking for apps opens their fold again, though a click closed it.
    if (next === "with_apps" || next === "sites") setFolds(({ apps, ...rest }) => (apps ? { apps, ...rest } : rest));
    void navigate({
      to: ".",
      search: (prev: Record<string, unknown>) => ({ ...unlinked(prev), show: SHOW_OF[next] }),
      replace: true,
    } as never);
  };
  const [query, setQueryState] = useState(() => q ?? "");
  // A link to a search or to the apps followed while the page is open: show it, as that URL says.
  const link = useRef({ q, asked });
  useEffect(() => {
    const changed = q !== link.current.q || asked !== link.current.asked;
    link.current = { q, asked };
    // Both gone is the person's own change (unlinked), not a link: keep what they have.
    if (!changed || (q === undefined && asked === undefined)) return;
    setQueryState(q ?? "");
    setFilterState(filterOfShow(show));
    setFolds({});
  }, [q, asked, show]);
  const setQuery = (next: string) => {
    setQueryState(next);
    if (fromLink) void navigate({ to: ".", search: unlinked, replace: true } as never);
  };
  const [showHidden, setShowHidden] = useState(false);
  const getTheCode = useGetTheCode();
  const share = useShareProjectDialog();
  // A finished claim lands here (`?show=apps&claimed=…`, components/Claim/useClaimFlow.ts).
  const appNames = useMemo(() => (catalog ? catalog.rows.flatMap((row) => rowApps(row).map((app) => app.name)) : []), [catalog]);
  const claimed = useClaimedApp(appNames, isLoading || !catalog);
  // A person who cannot run a chat yet lands here (the daemonless home, U6).
  const setup = useChatSetup();
  // Chats cannot run, but there is a machine (it failed, or never connected): say check it, not connect one.
  const machineCount = useDaemonList().data?.length ?? 0;
  const hasMachine = setup === "connect-machine" && machineCount > 0;
  const startBuilding = useStartBuildingApp();
  // The first-run welcome. A claim that just landed is not a first run, even before its app is listed.
  const chatted = useOnboardingChecklistStore((s) => (s.isInitialized ? s.completedItems.has("start-chat") : undefined));
  const welcome = useWelcome(
    !!catalog && nothingMadeYet(catalog, chatted) && !claimed.name,
    !!catalog && hasMadeSomething(catalog, chatted),
  );
  const welcomeState = welcome.state === "show" && setup === "checking" ? "pending" : welcome.state;
  const welcomed = welcomeState === "show";
  // The cards the welcome replaces wait until it is known not to show, so they never flash first.
  const leadCards = welcomeState === "hidden" && !(isLoading && !catalog);
  // The Setup Guide waits as its pill while the welcome has, or may take, the page.
  useAnnounceWelcome(welcomeState !== "hidden" || (isLoading && !catalog));

  const listed = useMemo(
    () => (catalog ? listCatalog(catalog, prefs, { filter, query, showHidden }) : []),
    [catalog, prefs, filter, query, showHidden],
  );
  const counts = useMemo(
    () => (catalog ? filterCounts(catalog, prefs, { query, showHidden }) : null),
    [catalog, prefs, query, showHidden],
  );
  const everything = useMemo(() => (catalog ? listCatalog(catalog, prefs, { showHidden: true }) : []), [catalog, prefs]);
  const hiddenCount = everything.filter((l) => l.hidden).length;
  const sections = useMemo(() => projectsPageSections(listed), [listed]);
  // Folded sections: closed until opened; a search opens them as it starts. The apps fold also
  // starts open when the page was asked for apps: closed, it would look like an empty page.
  const searching = query.trim() !== "";
  useEffect(() => {
    if (searching) setFolds({});
  }, [searching]);
  const claimedInApps =
    !!claimed.name && sections.some((section) => section.id === "apps" && section.rows.some(({ row }) => rowApps(row).some((app) => app.name === claimed.name)));
  // With no project at all (the whole loaded catalog, not what the filter left), a closed fold
  // would leave the page looking empty. An org once seen so stays so for this visit: its fold
  // never snaps shut when a project arrives. A close by hand outlives the resets above.
  const noProjects = !!catalog && !catalog.rows.some((row) => row.kind === "project");
  const [bareOrg, setBareOrg] = useState<string | null>(null);
  useEffect(() => {
    if (noProjects) setBareOrg(catalog.orgId);
  }, [noProjects, catalog]);
  const [closedByHand, setClosedByHand] = useState(false);
  const openForNoProjects = !closedByHand && (noProjects || (!!catalog && catalog.orgId === bareOrg));
  const appsAskedFor = asked === "apps" || filter === "with_apps" || filter === "sites" || claimedInApps || openForNoProjects;
  const foldOpen = useCallback((id: string) => folds[id] ?? (searching || (id === "apps" && appsAskedFor)), [folds, searching, appsAskedFor]);
  const toggleFold = (id: string) => {
    setFolds((prev) => ({ ...prev, [id]: !foldOpen(id) }));
    if (id !== "apps") return;
    setClosedByHand(foldOpen(id));
    if (asked) void navigate({ to: ".", search: unlinked, replace: true } as never);
  };
  // The apps fold sits under every project: a link to it brings it into sight, once the page
  // shows what that link says (its search, the fold open): before that the rows would move.
  const showApps = asked === "apps" && query === (q ?? "") && sections.some((section) => section.id === "apps") && foldOpen("apps");
  useEffect(() => {
    if (showApps) scrollToAppsSection();
  }, [showApps]);
  const visible = useMemo(() => visibleRows(sections, foldOpen), [sections, foldOpen]);
  // Only an org owner or admin may cancel a deletion (control-plane roleDeleteApp).
  const scheduled = useMemo(() => (catalog && authority === "admin" ? listScheduled(catalog, { filter, query }) : []), [catalog, authority, filter, query]);
  // Who may restore a project is the server's to say: what it lists is shown.
  const deleted = useDeletedProjects();
  const deletedProjects = useMemo(() => deletedProjectsMatching(deleted.projects, query), [deleted.projects, query]);
  const [restored, setRestored] = useState<RestoreReport | null>(null);
  // A search that only finds something in Recently deleted has not found nothing.
  const foundDeleted = query.trim() !== "" && deletedProjects.length + scheduled.length > 0;
  // One repository as two of the person's projects: each row offers "Merge into" the other.
  const merges = useMemo(() => mergeTargets(catalog), [catalog]);
  const [merging, setMerging] = useState<{ source: ProjectCatalogRow; target: ProjectCatalogRow } | null>(null);
  const onMerge = (source: ProjectCatalogRow, target: ProjectCatalogRow) => setMerging({ source, target });

  // Bulk selection: always a subset of the rows in sight now, so Hide and
  // Delete never act on a row the filter, search or a closed fold hides.
  const [selected, setSelected] = useState<ReadonlySet<string>>(() => new Set());
  useEffect(() => {
    const visibleKeys = new Set(visible.map((l) => l.row.key));
    setSelected((prev) => {
      const next = new Set([...prev].filter((key) => visibleKeys.has(key)));
      return next.size === prev.size ? prev : next;
    });
  }, [visible]);
  // A fold's select button, for an owner or admin. It takes only the apps with nothing
  // deployed: the next click is Delete, and the fold holds running apps too.
  const selectUndeployed = (section: ProjectsSection) => {
    const keys = section.rows.filter(({ row }) => isUndeployedAppRow(row)).map(({ row }) => row.key);
    return {
      count: keys.length,
      label: "not deployed",
      onSelect: () => {
        setFolds((prev) => ({ ...prev, [section.id]: true }));
        setSelected(new Set(keys));
      },
    };
  };
  const toggleSelected = useCallback((key: string, on: boolean) => {
    setSelected((prev) => {
      const next = new Set(prev);
      if (on) next.add(key);
      else next.delete(key);
      return next;
    });
  }, []);
  // The dialog's rows are fixed when it opens; it stays mounted after its
  // first open so a run's end still refreshes after it closes.
  const [deleteTargets, setDeleteTargets] = useState<BulkTarget[] | null>(null);
  const [deleting, setDeleting] = useState(false);
  const onDeleteFinished = useCallback((keys: string[]) => {
    setSelected((prev) => new Set([...prev].filter((key) => !keys.includes(key))));
  }, []);

  // The header counts the rows the list holds (hidden ones only with Show
  // hidden), by the fold's rule, so its "not deployed" and the fold's N agree.
  const inList = useMemo(() => (catalog ? listCatalog(catalog, prefs, { showHidden }) : []), [catalog, prefs, showHidden]);
  const projectTotal = inList.filter((l) => l.row.kind === "project").length;
  const appsLabel = catalog ? appTallyLabel(appTally(inList, catalog.hostedAppsState)) : "";
  const empty = !!catalog && catalog.rows.length === 0;
  const filtered = filter !== "all" || query.trim() !== "";

  // One action in the header (it must fit a phone beside the title); the
  // org's Observability and Build an app (the apps list's own action, U6) are
  // links in the meta line, not more buttons. With no machine connected, the
  // header's action is connecting one; Add project steps down to the meta line
  // and still offers starting without a repository.
  // While the machine list is still being read, neither leads: a primary that
  // flips a moment later is worse than none.
  const needsMachine = chatSetupNeeded(setup);
  const addProjectIcon = <Plus className="h-4 w-4" aria-hidden="true" />;
  const headerActions: PageHeaderAction[] = needsMachine
    ? [{ label: hasMachine ? CHECK_MACHINE_LABEL : CONNECT_MACHINE_LABEL, href: chatSetupPath(setup), variant: "primary", icon: <Laptop className="h-4 w-4" aria-hidden="true" /> }]
    : setup === "checking"
      ? []
      : [{ label: ADD_PROJECT_LABEL, onClick: () => openAddProject(), variant: "primary", icon: addProjectIcon }];
  // One filled button in view: the welcome, the claim card or the empty list's New project has it while it shows.
  const actions: PageHeaderAction[] = welcomeState !== "hidden"
    ? []
    : claimed.name || (empty && !needsMachine)
      ? headerActions.map((action) => ({ ...action, variant: "secondary" }))
      : headerActions;
  const addProjectLink = needsMachine ? (
    <button
      type="button"
      onClick={() => openAddProject()}
      className="inline-flex items-center gap-1 font-medium text-primary-ink hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
      data-testid="projects-add-project"
    >
      <Plus className="h-3.5 w-3.5" aria-hidden="true" />
      {ADD_PROJECT_LABEL}
    </button>
  ) : null;
  const observability = (
    <Link
      to={orgPath({ kind: "observability" })}
      className="no-color inline-flex items-center gap-1 font-medium text-primary-ink hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
    >
      <Activity className="h-3.5 w-3.5" aria-hidden="true" />
      Observability
    </Link>
  );
  const buildAnApp = (
    <button
      type="button"
      onClick={startBuilding}
      className="inline-flex items-center gap-1 font-medium text-primary-ink hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
      data-testid="projects-build-app"
    >
      <AppWindow className="h-3.5 w-3.5" aria-hidden="true" />
      Build an app
    </button>
  );

  // A filter in the URL shows the list whatever the shell's selection (useProjectsHome).
  if (home && welcomeState === "hidden") {
    return (
      <div className="forge-ui flex flex-col gap-5" data-testid="projects-page" data-mode="home">
        <WaitingOnBillingCard />
        <ProjectsOverview
          headerActions={actions.map((action) => (
            <Button key={action.label} variant={action.variant === "primary" ? "primary" : "secondary"} href={action.href} onClick={action.onClick} leftIcon={action.icon}>
              {action.label}
            </Button>
          ))}
          headerNavigation={
            <>
              <a
                href={`${projectsPath()}?browse=1`}
                onClick={(event) => {
                  if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return;
                  event.preventDefault();
                  void navigate({ href: `${projectsPath()}?browse=1` });
                }}
                className="no-color font-medium text-primary-ink hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                data-testid="projects-browse-all"
              >
                Browse all projects
              </a>
              {addProjectLink}
            </>
          }
        />
      </div>
    );
  }

  return (
    <div className="forge-ui flex flex-col gap-5" data-testid="projects-page">
      <PageHeader
        title="Projects"
        meta={
          <>
            {catalog && !empty ? (
              <span data-testid="projects-counts">
                {projectTotal} {projectTotal === 1 ? "project" : "projects"}
                {appsLabel && ` · ${appsLabel}`}
              </span>
            ) : (
              <span>Your code, the apps it deploys, and what your org shares with you.</span>
            )}
            {welcomeState === "hidden" && (
              <>
                {buildAnApp}
                {observability}
                {addProjectLink}
              </>
            )}
          </>
        }
        actions={actions}
        className="mb-0"
      />

      <GroupShareWarning />

      {welcomed && <WelcomePanel needsComputer={needsMachine} hasComputer={hasMachine} onBuild={startBuilding} onDismiss={welcome.dismiss} />}

      {/* A deploy held for billing leads the cards; a claim's card may already be saying it. */}
      {claimed.name ? <WaitingOnBillingBesideClaim name={claimed.name} paused={claimed.paused} /> : <WaitingOnBillingCard />}

      {claimed.name && (
        <ClaimedBanner
          name={claimed.name}
          listed={claimed.found}
          loading={isLoading || !catalog}
          paused={claimed.paused}
          computerHref={chatSetupNeeded(setup) ? chatSetupPath(setup) : undefined}
        />
      )}

      {leadCards && chatSetupNeeded(setup) && <SetUpChatsCard setup={setup} hasMachine={hasMachine} variant="page" onNavigate={(href) => void navigate({ href })} />}

      {leadCards && !claimed.name && <TourOfferCard />}

      {catalog && <HostedAppsBanner state={catalog.hostedAppsState} onRetry={refetch} />}

      {isLoading && !catalog ? (
        <LoadingList />
      ) : error && !catalog ? (
        <AlertBanner
          variant="error"
          title="Couldn’t load your projects"
          message={userMessage(error, "The server did not answer.")}
          action={{ label: "Try again", onClick: refetch }}
          data-testid="projects-error"
        />
      ) : empty ? (
        welcomed ? null : welcomeState === "pending" ? (
          <LoadingList />
        ) : claimed.name ? (
          <ClaimedAppPending name={claimed.name} onRetry={refetch} />
        ) : needsMachine ? (
          <NoProjectsNoMachine setup={setup} hasMachine={hasMachine} />
        ) : (
          <NoProjects />
        )
      ) : catalog ? (
        <>
          <FilterBar
            label="Filter projects"
            testId="projects-filters"
            trailing={
              hiddenCount > 0 ? (
                <FilterChip on={showHidden} count={hiddenCount} onClick={() => setShowHidden((on) => !on)} testId="projects-show-hidden">
                  Show hidden
                </FilterChip>
              ) : undefined
            }
          >
            <FilterSearch value={query} onChange={setQuery} placeholder="Search projects and apps" testId="projects-search" />
            <div role="group" aria-label="Show" className="flex flex-wrap items-center gap-2">
              {CATALOG_FILTERS.map((f) => (
                <FilterChip key={f.id} on={filter === f.id} count={counts?.[f.id]} onClick={() => setFilter(f.id)} testId={`projects-filter-${f.id}`}>
                  {f.label}
                </FilterChip>
              ))}
            </div>
          </FilterBar>

          {visible.length > 0 && (
            <BulkBar
              listed={visible}
              selected={selected}
              authority={authority}
              writable={writable}
              onSelectAll={(on) => setSelected(on ? new Set(visible.map((l) => l.row.key)) : new Set())}
              onHide={(keys, on) => setHiddenMany(keys, on)}
              onDelete={(targets) => {
                setDeleteTargets(targets);
                setDeleting(true);
              }}
            />
          )}

          {sections.length === 0 && !foundDeleted ? (
            <div className="flex flex-col items-center gap-3 rounded-xl border border-dashed border-border px-4 py-10 text-center" data-testid="projects-no-match">
              <p className="text-ui text-muted-foreground">
                {query.trim() ? `Nothing matches “${query.trim()}”` : "Nothing in this filter"}
                {filtered && filter !== "all" ? ` under ${CATALOG_FILTERS.find((f) => f.id === filter)?.label}.` : "."}
              </p>
              {filtered && (
                <Button
                  variant="secondary"
                  size="sm"
                  onClick={() => {
                    setFilter("all");
                    setQuery("");
                  }}
                >
                  Clear filters
                </Button>
              )}
            </div>
          ) : (
            sections.map((section) => (
              <ProjectsSectionList
                key={section.id}
                section={section}
                highlighted={claimed.found ? claimed.name : null}
                writable={writable}
                onPin={setPinned}
                onHide={setHidden}
                onGetTheCode={getTheCode}
                merges={merges}
                onMerge={onMerge}
                selected={selected}
                onSelect={toggleSelected}
                authority={authority}
                onShare={share.openShare}
                orgNameOf={share.orgName}
                fold={
                  section.folded
                    ? { open: foldOpen(section.id), onToggle: () => toggleFold(section.id), selectSome: authority === "admin" ? selectUndeployed(section) : undefined }
                    : undefined
                }
              />
            ))
          )}
        </>
      ) : null}
      {restored && <RestoredNotice report={restored} onDismiss={() => setRestored(null)} />}
      {catalog && deleted.failed && (
        <AlertBanner
          role="status"
          variant="warning"
          title="Couldn’t load your deleted projects"
          message="Any you deleted in the last days can still be restored once this list loads."
          action={{ label: "Try again", onClick: deleted.refetch }}
          data-testid="projects-deleted-error"
        />
      )}
      {catalog && (
        <RecentlyDeletedSection
          projects={deletedProjects}
          rows={scheduled}
          open={foldOpen("recently_deleted")}
          onToggle={() => toggleFold("recently_deleted")}
          onRestored={setRestored}
        />
      )}
      {share.dialog}
      {merging && <MergeProjectsDialog source={merging.source} target={merging.target} onClose={() => setMerging(null)} />}
      {deleteTargets && (
        <BulkDeleteDialog open={deleting} targets={deleteTargets} onClose={() => setDeleting(false)} onFinished={onDeleteFinished} />
      )}
    </div>
  );
}

/**
 * What a restore brought back, and what it did not. It takes focus: the row
 * and button it was asked from are gone.
 */
function RestoredNotice({ report, onDismiss }: { report: RestoreReport; onDismiss: () => void }) {
  const ref = useRef<HTMLDivElement>(null);
  useEffect(() => {
    ref.current?.focus();
  }, [report]);
  return (
    <AlertBanner
      ref={ref}
      tabIndex={-1}
      role="status"
      variant={report.complete ? "success" : "warning"}
      title={report.title}
      message={report.lines.map((line) => (
        <p key={line}>{line}</p>
      ))}
      dismissible
      onDismiss={onDismiss}
      data-testid="projects-restored"
    />
  );
}

/** Why app chips say less than usual: the org's apps could not be read. */
function HostedAppsBanner({ state, onRetry }: { state: HostedAppsState; onRetry: () => void }) {
  if (state === "no_access") {
    return (
      <AlertBanner
        role="status"
        variant="info"
        title="You can’t see this organization’s apps"
        message="Your projects are listed, but which of their apps are deployed needs deploy access in this org. Ask an org owner for it."
        data-testid="projects-apps-no-access"
      />
    );
  }
  if (state === "unavailable") {
    return (
      <AlertBanner
        role="status"
        variant="warning"
        title="App status is unavailable"
        message="Reliant couldn’t reach the control plane, so apps show without their deploy state and apps without a project are not listed."
        action={{ label: "Try again", onClick: onRetry }}
        data-testid="projects-apps-unavailable"
      />
    );
  }
  return null;
}

function LoadingList() {
  return (
    <div className="rounded-xl border border-border bg-card" data-testid="projects-loading" aria-busy="true">
      <SkeletonLoader variant="list-item" count={4} />
    </div>
  );
}

/** A claimed app the list does not hold yet: "No projects yet" would contradict the card above. */
function ClaimedAppPending({ name, onRetry }: { name: string; onRetry: () => void }) {
  return (
    <div className="flex flex-col items-center gap-3 rounded-xl border border-dashed border-border px-4 py-8 text-center" data-testid="projects-claim-pending">
      <p className="text-ui text-muted-foreground">{name} isn’t in this list yet.</p>
      <Button variant="secondary" size="sm" onClick={onRetry}>
        Check again
      </Button>
    </div>
  );
}

/** No project and no org app: start one, or bring code in. */
function NoProjects() {
  return (
    <div className="flex flex-col items-center gap-4 rounded-xl border border-dashed border-border px-6 py-14 text-center" data-testid="projects-empty">
      <span className="flex h-12 w-12 items-center justify-center rounded-full border border-border bg-background text-muted-foreground">
        <FolderGit2 className="h-6 w-6" aria-hidden="true" />
      </span>
      <div className="flex max-w-md flex-col gap-1">
        <h2 className="text-section text-foreground">No projects yet</h2>
        <p className="text-ui text-muted-foreground">
          A project is a codebase Reliant works in. Start a new project, or clone a repository or open a folder on one of your machines; the apps its code
          deploys show up beside it.
        </p>
      </div>
      <div className="flex flex-wrap justify-center gap-2">
        <Button variant="primary" size="sm" leftIcon={<Plus className="h-4 w-4" />} onClick={() => openAddProject("create")}>
          {NEW_PROJECT_LABEL}
        </Button>
        <Button variant="secondary" size="sm" leftIcon={<Download className="h-4 w-4" />} onClick={() => openAddProject("clone")}>
          {CLONE_REPOSITORY_LABEL}
        </Button>
        <Button variant="secondary" size="sm" leftIcon={<FolderPlus className="h-4 w-4" />} onClick={() => openAddProject("folder")}>
          {OPEN_FOLDER_LABEL}
        </Button>
      </div>
    </div>
  );
}

/**
 * No project, no org app, and no machine to bring code onto. What works right
 * now leads: deploying an app from the person's own computer needs no machine
 * here (ForgeFirstRun). Then the way to projects, which starts with
 * connecting a machine; Clone and Open stay, saying they need one (their
 * dialog offers the same step). Start without a repo needs no machine, and
 * that project stays chat-only.
 */
function NoProjectsNoMachine({ setup, hasMachine }: { setup: "onboard" | "connect-machine"; hasMachine: boolean }) {
  return (
    <div className="flex flex-col gap-4" data-testid="projects-empty" data-machine="none">
      <ForgeFirstRun testId="projects-deploy-first-app" />
      <section
        className="flex flex-col items-center gap-4 rounded-xl border border-dashed border-border px-6 py-10 text-center"
        aria-labelledby="projects-empty-title"
      >
        <span className="flex h-12 w-12 items-center justify-center rounded-full border border-border bg-background text-muted-foreground">
          <FolderGit2 className="h-6 w-6" aria-hidden="true" />
        </span>
        <div className="flex max-w-md flex-col gap-1">
          <h2 id="projects-empty-title" className="text-section text-foreground">
            No projects yet
          </h2>
          <p className="text-ui text-muted-foreground">{hasMachine ? PROJECT_MACHINE_NOT_READY_COPY : `A project's files live on a machine. ${PROJECT_NEEDS_MACHINE_COPY}`}</p>
        </div>
        <div className="flex flex-wrap justify-center gap-2">
          <Button variant="secondary" size="sm" href={chatSetupPath(setup)} leftIcon={<Laptop className="h-4 w-4" />} data-testid="projects-empty-connect-machine">
            {hasMachine ? CHECK_MACHINE_LABEL : CONNECT_MACHINE_LABEL}
          </Button>
          <Button variant="ghost" size="sm" leftIcon={<Download className="h-4 w-4" />} onClick={() => openAddProject("clone")} aria-describedby="projects-empty-needs-machine">
            {CLONE_REPOSITORY_LABEL}
          </Button>
          <Button variant="ghost" size="sm" leftIcon={<FolderPlus className="h-4 w-4" />} onClick={() => openAddProject("folder")} aria-describedby="projects-empty-needs-machine">
            {OPEN_FOLDER_LABEL}
          </Button>
          <Button variant="ghost" size="sm" leftIcon={<Cloud className="h-4 w-4" />} onClick={() => openAddProject("new")} title={NO_CHECKOUT_PROJECT_COPY} aria-describedby="projects-empty-chat-only" data-testid="projects-empty-no-checkout">
            {NO_CHECKOUT_PROJECT_LABEL}
          </Button>
        </div>
        <p id="projects-empty-needs-machine" className="text-meta text-muted-foreground">
          Cloning a repository or opening a folder needs a connected machine.
        </p>
        <p id="projects-empty-chat-only" className="text-meta text-muted-foreground">
          A project started without a repo needs none, and stays chat-only.
        </p>
      </section>
    </div>
  );
}

interface SectionListProps {
  section: ProjectsSection;
  /** The app a claim just made the person's own: its row is highlighted and scrolled into view. */
  highlighted: string | null;
  writable: boolean;
  onPin: (key: string, on: boolean) => void;
  onHide: (key: string, on: boolean) => void;
  onGetTheCode: (app: AppChipModel) => void;
  /** The projects each of the person's projects can be merged into (mergeTargets). */
  merges: ReadonlyMap<string, ProjectCatalogRow[]>;
  onMerge: (source: ProjectCatalogRow, target: ProjectCatalogRow) => void;
  /** The bulk selection, by row key. */
  selected: ReadonlySet<string>;
  onSelect: (key: string, on: boolean) => void;
  authority: OrgAuthority;
  onShare: (project: ProjectCatalogRow["project"]) => void;
  orgNameOf: (project: ProjectCatalogRow["project"]) => string;
  /** A folded section's disclosure (ProjectsFolds.tsx); absent, the section is always open. */
  fold?: { open: boolean; onToggle: () => void; selectSome?: { count: number; label: string; onSelect: () => void } };
}

function ProjectsSectionList({ section, highlighted, writable, onPin, onHide, onGetTheCode, merges, onMerge, selected, onSelect, authority, onShare, orgNameOf, fold }: SectionListProps) {
  const headingId = `projects-section-${section.id}`;
  const listId = `${headingId}-list`;
  const { active } = useActiveOrg();
  // The apps' section sits on a page called Projects: say what these rows are, and that sharing is not what limits them.
  const appsNote = section.id === "apps";
  return (
    <section aria-labelledby={headingId} className="flex flex-col gap-2" data-testid={headingId} data-open={fold ? String(fold.open) : undefined}>
      {fold ? (
        <SectionFoldHeading id={headingId} label={section.label} count={section.rows.length} open={fold.open} onToggle={fold.onToggle} controls={listId} selectSome={fold.selectSome} />
      ) : (
        <h2 id={headingId} className="flex items-baseline gap-2 px-1 text-ui font-medium text-muted-foreground">
          {section.label}
          <span className="text-meta tabular-nums">{section.rows.length}</span>
        </h2>
      )}
      {appsNote && (!fold || fold.open) && (
        <p className="px-1 text-meta text-muted-foreground" data-testid={`${headingId}-note`}>
          Not projects. Project sharing doesn’t limit who in {active?.name ?? "your organization"} sees these apps.
        </p>
      )}
      {(!fold || fold.open) && (
        <ul id={listId} className="divide-y divide-border-subtle overflow-hidden rounded-xl border border-border bg-card">
          {section.rows.map((entry) => (
            <CatalogRowItem
              key={entry.row.key}
              entry={entry}
              highlighted={!!highlighted && rowApps(entry.row).some((app) => app.name === highlighted)}
              writable={writable}
              onPin={onPin}
              onHide={onHide}
              onGetTheCode={onGetTheCode}
              mergeInto={merges.get(entry.row.key)}
              onMerge={onMerge}
              selection={{ selected: selected.has(entry.row.key), onSelect, deleteBlock: deleteBlockOf(entry.row, authority) }}
              onShare={onShare}
              orgNameOf={orgNameOf}
            />
          ))}
        </ul>
      )}
    </section>
  );
}

function activityText(ms: number): string {
  return ms > 0 ? formatRelativeTime(new Date(ms).toISOString()) : "";
}

interface RowProps {
  entry: ListedRow;
  highlighted?: boolean;
  writable: boolean;
  onPin: (key: string, on: boolean) => void;
  onHide: (key: string, on: boolean) => void;
  onGetTheCode: (app: AppChipModel) => void;
  /** The projects this row's project can be merged into; absent when it has no duplicate. */
  mergeInto?: ProjectCatalogRow[];
  onMerge: (source: ProjectCatalogRow, target: ProjectCatalogRow) => void;
  /** The row's bulk checkbox; absent, the row has none. */
  selection?: RowSelection;
  /** Open a project's share dialog; absent, the row offers none. */
  onShare?: (project: ProjectCatalogRow["project"]) => void;
  orgNameOf?: (project: ProjectCatalogRow["project"]) => string;
}

interface RowSelection {
  selected: boolean;
  onSelect: (key: string, on: boolean) => void;
  /** Why Delete leaves this row out (it can still be hidden); null when it can be deleted. */
  deleteBlock: string | null;
}

function CatalogRowItem({ entry, highlighted = false, writable, onPin, onHide, onGetTheCode, mergeInto, onMerge, selection, onShare, orgNameOf }: RowProps) {
  const { row, pinned, hidden } = entry;
  const href = row.kind === "project" ? projectPath(row.key) : appPath(row.name);
  const activity = activityText(row.activityAt);
  const ref = useRef<HTMLLIElement>(null);
  // A just-claimed app is brought into view once its row exists.
  useEffect(() => {
    if (highlighted) ref.current?.scrollIntoView?.({ block: "center", behavior: "smooth" });
  }, [highlighted]);
  return (
    <li
      ref={ref}
      className={cn(
        // The scroll margin: a control focused by keyboard must not scroll in under the sticky bulk bar.
        "group flex min-h-14 items-center gap-1 pr-2 hover:bg-foreground/5 [&_:is(a,button,input)]:scroll-mt-20",
        hidden && "opacity-60",
        highlighted && "bg-accent-surface",
        selection?.selected && "bg-foreground/5",
      )}
      data-testid="projects-row"
      data-row-key={row.key}
      data-hidden={hidden || undefined}
      data-highlighted={highlighted ? "true" : undefined}
      data-selected={selection?.selected ? "true" : undefined}
    >
      {selection && <RowCheckbox name={row.name} rowKey={row.key} selection={selection} />}
      <Link
        to={href}
        className={cn(
          "no-color flex min-w-0 flex-1 items-center gap-3 self-stretch rounded-md py-2.5 focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring",
          selection ? "pl-1" : "pl-4",
        )}
        aria-label={row.kind === "project" ? `Open ${row.name}` : `Open the ${row.name} app`}
      >
        <div className="flex min-w-0 flex-1 flex-col gap-1.5">
          {row.kind === "project" ? (
            <ProjectRowSummary row={row} pinned={pinned} maxChips={3} chipsClassName="max-sm:hidden" />
          ) : (
            <AppOnlyRowSummary row={row} pinned={pinned} />
          )}
          <NarrowChips apps={rowApps(row)} />
        </div>
        <span className="hidden w-24 shrink-0 text-right text-meta text-muted-foreground sm:block" title={row.activityAt > 0 ? formatAbsoluteTime(new Date(row.activityAt).toISOString()) : undefined}>
          {hidden ? "Hidden" : activity}
        </span>
      </Link>
      {row.kind === "app" && (
        <Button
          variant="ghost"
          size="sm"
          leftIcon={<Download className="h-4 w-4" />}
          onClick={() => onGetTheCode(row.app)}
          data-testid="projects-get-code"
          className="max-sm:hidden"
        >
          Get the code
        </Button>
      )}
      {row.kind === "project" && onShare && canShareProject(row.project) && (
        <ProjectShareStateButton
          project={row.project}
          orgName={orgNameOf?.(row.project) ?? "your organization"}
          onShare={onShare}
          className="max-w-48 shrink-0 max-sm:hidden"
          testId="projects-row-share-state"
        />
      )}
      <RowMenu entry={entry} writable={writable} onPin={onPin} onHide={onHide} onGetTheCode={onGetTheCode} mergeInto={mergeInto} onMerge={onMerge} onShare={onShare} orgNameOf={orgNameOf} />
    </li>
  );
}

/** A row's bulk checkbox. A row Delete leaves out says why, and is still selectable to hide. */
function RowCheckbox({ name, rowKey, selection }: { name: string; rowKey: string; selection: RowSelection }) {
  const box = (
    <label className="flex cursor-pointer items-center self-stretch pl-4 pr-2" data-testid="projects-row-select-target">
      <input
        type="checkbox"
        checked={selection.selected}
        onChange={(event) => selection.onSelect(rowKey, event.target.checked)}
        aria-label={`Select ${name}`}
        data-testid="projects-row-select"
        data-delete-blocked={selection.deleteBlock ? "true" : undefined}
        className="h-4 w-4 shrink-0 rounded border-border accent-primary"
      />
    </label>
  );
  if (!selection.deleteBlock) return box;
  return (
    <Tooltip content={`Hide only: ${selection.deleteBlock}`} side="right" triggerClassName="flex self-stretch">
      {box}
    </Tooltip>
  );
}

interface BulkBarProps {
  listed: ListedRow[];
  selected: ReadonlySet<string>;
  authority: OrgAuthority;
  writable: boolean;
  onSelectAll: (on: boolean) => void;
  onHide: (keys: string[], on: boolean) => void;
  onDelete: (targets: BulkTarget[]) => void;
}

/**
 * Select all of the rows listed now (the filter and search applied), and
 * what to do with the selection: Hide for me (the person's own
 * `sidebar.projects` hide, one write) and Delete (BulkDeleteDialog). Delete counts only the rows this
 * person can delete; the rest are named, and can still be hidden.
 */
function BulkBar({ listed, selected, authority, writable, onSelectAll, onHide, onDelete }: BulkBarProps) {
  const chosen = listed.filter((l) => selected.has(l.row.key));
  const all = chosen.length > 0 && chosen.length === listed.length;
  const some = chosen.length > 0 && !all;
  const selectAll = useRef<HTMLInputElement>(null);
  useEffect(() => {
    if (selectAll.current) selectAll.current.indeterminate = some;
  }, [some]);
  const { deletable, blocked } = bulkSelectionOf(chosen, authority);
  const toHide = chosen.filter((l) => !l.hidden).map((l) => l.row.key);
  // Every selected row is already hidden (Show hidden is on): the action is Unhide.
  const unhide = chosen.length > 0 && toHide.length === 0;
  const reasons = [...new Set(blocked.map((b) => b.reason))];
  return (
    <div
      role="toolbar"
      aria-label="Selected projects and apps"
      // With a selection it sticks to the top: a fold's select button ticks rows far below, and Delete must stay in sight.
      // Ring and shadow, not a border or padding: selecting must not move the rows.
      className={cn("flex min-h-9 flex-wrap items-center gap-2 px-4", chosen.length > 0 && "sticky top-0 z-20 rounded-lg bg-card shadow-md ring-1 ring-border")}
      data-testid="projects-bulk-bar"
    >
      {/* Always there, so a screen reader hears the count change. */}
      <span role="status" className="sr-only" data-testid="projects-selected-announcement">
        {chosen.length > 0 ? `${chosen.length} ${chosen.length === 1 ? "row" : "rows"} selected` : ""}
      </span>
      <label className="inline-flex cursor-pointer items-center gap-2 text-ui text-muted-foreground">
        <input
          ref={selectAll}
          type="checkbox"
          checked={all}
          onChange={(event) => onSelectAll(event.target.checked)}
          aria-label={`Select all ${listed.length} shown`}
          data-testid="projects-select-all"
          className="h-4 w-4 shrink-0 rounded border-border accent-primary"
        />
        <span data-testid="projects-selected-count">{chosen.length > 0 ? `${chosen.length} selected` : `Select all ${listed.length}`}</span>
      </label>
      {chosen.length > 0 && (
        <>
          <button
            type="button"
            onClick={() => onSelectAll(false)}
            className="rounded-md px-1 text-meta text-muted-foreground hover:text-foreground hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            data-testid="projects-select-clear"
          >
            Clear
          </button>
          <span className="flex-1" />
          {blocked.length > 0 && (
            <Tooltip content={reasons.join(" ")}>
              <span className="text-meta text-muted-foreground" data-testid="projects-bulk-blocked">
                {blocked.length} can only be hidden
              </span>
            </Tooltip>
          )}
          <Button
            variant="outline"
            size="sm"
            leftIcon={unhide ? <Eye className="h-4 w-4" /> : <EyeOff className="h-4 w-4" />}
            disabled={!writable}
            onClick={() => (unhide ? onHide(chosen.map((l) => l.row.key), false) : onHide(toHide, true))}
            data-testid="projects-bulk-hide"
          >
            {unhide ? `Unhide ${chosen.length} for me` : `Hide ${toHide.length} for me`}
          </Button>
          <Button
            variant="danger"
            size="sm"
            leftIcon={<Trash2 className="h-4 w-4" />}
            disabled={deletable.length === 0}
            title={deletable.length === 0 ? reasons.join(" ") : undefined}
            onClick={() => onDelete(deletable)}
            data-testid="projects-bulk-delete"
          >
            Delete {deletable.length}
          </Button>
        </>
      )}
    </div>
  );
}

/** An app-only row: the app, its environments and the repository it was cut from. */
function AppOnlyRowSummary({ row, pinned }: { row: AppOnlyCatalogRow; pinned: boolean }) {
  const remote = appSourceRemote(row.app);
  const envs = row.app.environments;
  return (
    <div className="flex min-w-0 flex-1 items-center gap-3" data-testid="project-row-summary" data-row-key={row.key}>
      <AppWindow aria-hidden className="h-4 w-4 shrink-0 text-muted-foreground" />
      <div className="flex min-w-0 flex-1 flex-col">
        <span className="flex min-w-0 items-center gap-1.5">
          <span className="truncate text-ui font-medium text-foreground">{row.name}</span>
          {pinned ? <Pin aria-label="Pinned" className="h-3 w-3 shrink-0 text-muted-foreground" /> : null}
        </span>
        <span className="flex min-w-0 items-center gap-1.5 text-meta text-muted-foreground">
          <span className="truncate">{remote ?? "No recorded source"}</span>
          <span aria-hidden>·</span>
          <span className="shrink-0">{envs.length > 0 ? envs.join(", ") : "No environments"}</span>
        </span>
      </div>
      <AppChip app={row.app} interactive={false} className="max-sm:hidden" />
    </div>
  );
}

/** At phone width the chips get their own line under the name, where they have room. */
function NarrowChips({ apps }: { apps: AppChipModel[] }) {
  if (apps.length === 0) return null;
  return (
    <span className="flex flex-wrap items-center gap-1 pl-7 sm:hidden" data-testid="projects-row-chips-narrow">
      {apps.map((app) => (
        <AppChip key={`${app.repoId ?? ""}/${app.subpath ?? ""}/${app.name}`} app={app} interactive={false} />
      ))}
    </span>
  );
}

function RowMenu({ entry, writable, onPin, onHide, onGetTheCode, mergeInto, onMerge, onShare, orgNameOf }: RowProps) {
  const { row, pinned, hidden } = entry;
  const items: MenuItem[] = [];
  if (row.kind === "project") {
    items.push({ label: "Open chats", href: projectChatsPath(row.key), icon: <MessageSquare className="h-3.5 w-3.5" /> });
    if (!row.shared) items.push({ label: "Project settings", href: projectPath(row.key, "settings"), icon: <Settings2 className="h-3.5 w-3.5" /> });
    if (onShare && canShareProject(row.project)) {
      const shared = row.project.visibility === "org";
      items.push({
        label: shared ? "Stop sharing…" : `Share with ${orgNameOf?.(row.project) ?? "your organization"}…`,
        onClick: () => onShare(row.project),
        icon: shared ? <Lock className="h-3.5 w-3.5" /> : <Users className="h-3.5 w-3.5" />,
        testId: "projects-row-share",
      });
    }
  } else {
    items.push({ label: "Open console", href: appPath(row.name), icon: <AppWindow className="h-3.5 w-3.5" /> });
    items.push({ label: "Get the code", onClick: () => onGetTheCode(row.app), icon: <Download className="h-3.5 w-3.5" /> });
  }
  const prefs: MenuItem[] = [
    {
      label: pinned ? "Unpin" : "Pin to top",
      onClick: () => onPin(row.key, !pinned),
      icon: pinned ? <PinOff className="h-3.5 w-3.5" /> : <Pin className="h-3.5 w-3.5" />,
      disabled: !writable || hidden,
      testId: "projects-row-pin",
    },
    {
      // "for me": a bare Hide reads as taking it away from everyone.
      label: hidden ? "Unhide for me" : "Hide for me",
      onClick: () => onHide(row.key, !hidden),
      icon: hidden ? <Eye className="h-3.5 w-3.5" /> : <EyeOff className="h-3.5 w-3.5" />,
      disabled: !writable,
      hint: hidden ? undefined : "From your list and sidebar only; nobody else's changes",
      testId: "projects-row-hide",
    },
  ];
  // Only the person's own projects have targets (mergeTargets), never a shared row.
  const merges: MenuItem[] =
    row.kind === "project" && mergeInto
      ? mergeInto.map((target) => ({
          label: mergeTargetLabel(row, target, mergeInto),
          onClick: () => onMerge(row, target),
          icon: <GitMerge className="h-3.5 w-3.5" />,
          testId: "projects-row-merge",
        }))
      : [];
  return (
    <DropdownMenu
      align="right"
      label={`${row.name} actions`}
      groups={merges.length > 0 ? [{ items }, { label: "Same repository", items: merges }, { items: prefs }] : [{ items }, { items: prefs }]}
      trigger={(props) => (
        <button
          type="button"
          {...props}
          aria-label={`More actions for ${row.name}`}
          data-testid="projects-row-menu"
          className="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-foreground/5 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          <MoreHorizontal className="h-4 w-4" aria-hidden="true" />
        </button>
      )}
    />
  );
}
