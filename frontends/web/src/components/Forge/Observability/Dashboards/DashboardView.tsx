// Copyright (c) 2025 Reliant Labs

/**
 * ONE DASHBOARD: its panels over the console's
 * scope, with the controls the mockup draws.
 *
 *   header       title (the hub's, when the dashboard is one of a hub's
 *                tabs; the project prefix dropped), star, and a small
 *                "generated · v1.8.3" — why it is read-only, where it runs and
 *                its panels are that word's tooltip, not a banner. A
 *                workspace dashboard adds one line: version, editor, scope.
 *                Actions — release: History, Save as copy; built-in: Save
 *                as copy (the platform defines it, so it has no history); workspace:
 *                History, Promote to code, Edit layout, Add panel, More
 *                (save a copy, archive).
 *   hub          a hub's tabs (Users · Product · Acquisition), or its picker
 *                when there are too many (sixteen services): each tab is its
 *                own dashboard and URL, opened with the page's time,
 *                comparison and refresh (dashboardHubs.ts).
 *   toolbar      ONE row: process, time, Compare (previous period or
 *                previous release), the dashboard's own filters in the
 *                console's words (ViewerControls.tsx), then View options
 *                (breakdown, markers, bands, sections, panels), auto-refresh,
 *                Share (a link carrying all of it), full screen. The
 *                environment is the console's own scope (the top bar); only
 *                full screen, which hides the top bar, offers it here.
 *   grid         four columns; each panel is its forge width in quarters.
 *                Line panels carry release markers (when the dashboard
 *                declares the `releases` annotation) and alert-firing bands;
 *                a series or a row opens the drill-down into Logs, Traces and
 *                the workload.
 *   editing      a workspace dashboard's layout is edited in place — drag a
 *                panel by its handle (or move it with the buttons), set its
 *                width in quarters, remove it — and saved as one new version;
 *                a panel is added or edited in the drawer (PanelDrawer).
 *                Every save is optimistic against the version on screen: a
 *                stale one is refused and says so.
 *
 * Opening a dashboard records the view (Recently viewed, per caller). An
 * older version (`?version=`) or a release dashboard as an earlier release
 * shipped it (`?release=`) opens read-only, with the way back — and, for a
 * workspace version, Restore.
 *
 * The component knows nothing about routing: the console page (and the
 * preview harness) hand it the scope, the URL state and the hrefs.
 */

import { useCallback, useEffect, useMemo, useState, type ComponentProps, type ReactNode } from "react";
import { hashKey, useQueryClient } from "@tanstack/react-query";
import { ConnectError, Code } from "@connectrpc/connect";
import { ArrowLeft, ArrowRight, ChevronDown, ChevronRight, GripVertical, History, LayoutDashboard, LayoutGrid, Lock, Maximize2, MoreHorizontal, Plus, RefreshCw, Share2, Trash2, X } from "lucide-react";

import Card from "@/components/forge-ui/card";
import ConfirmationDialog from "@/components/forge-ui/confirmation_dialog";
import EmptyState from "@/components/forge-ui/empty_state";
import Link from "@/components/forge-ui/link";
import Tabs from "@/components/forge-ui/tabs";
import Tag from "@/components/forge-ui/tag";
import Tooltip from "@/components/forge-ui/tooltip";
import {
  recordDashboardView,
  useDashboard,
  useDashboardVersions,
  useDashboardWriteOptions,
  useToggleDashboardStar,
} from "@/hooks/dashboard-queries";
import { useArchiveDashboard, usePromoteDashboardToCode, useRestoreDashboardVersion, useSaveAsCopy, useSaveDashboard } from "@/hooks/controlplane/dashboard-service-hooks_gen";
import { panelQueryKey, panelRead, useAlertHistory, useObservabilityOrg, usePanelQuery, useReleases, useServiceOverview } from "@/hooks/observability-queries";
import { useEscapeLayer } from "@/hooks/useEscapeLayer";
import {
  dashboardRefRequest,
  promotedDashboardOf,
  promoteDashboardToCodeRequest,
  restoreDashboardVersionRequest,
  saveAsCopyRequest,
  savedDashboardOf,
  saveDashboardRequest,
} from "@/services/controlPlane/observability/dashboardsApi";
import type { DashboardRef, DashboardSummary } from "@/services/controlPlane/observability/dashboardTypes";
import type { Dashboard, DashboardSection, ObsScope, Panel } from "@/services/controlPlane/observability/types";
import { bucketLabel, dashboardDefaultRange, RANGE_LABELS, RANGE_PRESETS, rangeForBucket, type RangePreset } from "@/services/controlPlane/observability/window";
import { RangeCapNote } from "../RangeCapNote";
import { cn } from "@/lib/utils";
import { refreshIntervalOf } from "@/services/controlPlane/observability/panelCost";
import { PanelCostBadge } from "./PanelCost";

import { ENV_ALL, PLATFORM_SCOPE_LABEL } from "../../Console/envScope";
import { ObsChartMarkersProvider, type ChartBand, type ChartMarker } from "../charts/UPlotChart";
import { deliveryScopeOf } from "../deliveryScope";
import { formatAgo } from "../format";
import type { ObsEnvironment } from "../obsPlace";
import { ObsAsOf, ObsError } from "../ObsStates";
import { useReleaseMarkers } from "../releaseMarkers";
import { DashboardHeader } from "./DashboardHeader";
import { ViewerFilters, ViewOptions } from "./ViewerControls";
import { displayTitle, drillTarget, isTabOf, type DashboardHub, type HubTab } from "./dashboardHubs";
import { OrganizationCostsView } from "./OrganizationCostsView";
import { OrganizationUsageView } from "./OrganizationUsageView";
import { OrganizationBillingView } from "./OrganizationBillingView";
import { LLMUsageView } from "./LLMUsageView";
import { useNearViewport } from "./useNearViewport";
import { drawsSqlFigures, panelGroups, sqlSubtitlePanel, sqlTrendPanel, subtitleOf, toggledHidden, visiblePanel, viewerQuery } from "./viewerModel";
import {
  alertBands,
  COMPARE_LABELS,
  GRID_SPANS,
  movePanel,
  removePanel,
  resizePanel,
  COMPARE_MODES,
  compareTarget,
  dashboardDefaultCompare,
  marksReleases,
  rangeMs,
  refreshMs,
  REFRESH_INTERVALS,
  SOURCE_LABELS,
  isStandardBuiltinRef,
  spanOf,
  type CompareMode,
  type CompareTarget,
  type DashboardSearch,
  type RefreshInterval,
} from "./dashboardModel";
import { AlertFromPanelDialog, CREATE_ALERT_LABEL } from "./AlertFromPanelDialog";
import { useAskReliant } from "../AskReliant/AskReliant";
import { PromoteDialog, SaveCopyDialog, envScopeOf, writeErrorMessage } from "./dialogs";
import { useUnmountSafeTimeout } from "@/hooks/useUnmountSafeTimeout";
import { toast } from "@/lib/toast-manager";
import { dashboardPivot, useExploreHref } from "../Metrics/pivots";
import { drillSearches, type ExploreHrefs } from "./drill";
import { duplicatePanel, starterPanel, upsertPanel } from "./panelBuilder";
import { PanelBody, type DrillTarget } from "./PanelBody";
import { panelRunsQuery } from "@/services/controlPlane/observability/panelKinds";
import { OrgEnvPicker } from "./OrgEnvPicker";
import { orgDashboardHrefs, orgExploreHref, orgQueryScope, orgScopeLabel, orgSelection } from "./orgScope";
import { PanelDrawer, type DrawerMode } from "./PanelDrawer";
import { PanelErrorBoundary } from "./PanelErrorBoundary";
import { BUTTON_PRIMARY, BUTTON_SECONDARY, BUTTON_SMALL, ICON_BUTTON, INK_LINK, Menu, PointMenu, Segmented, StarButton, VariableSelect, type MenuEntry } from "./parts";
import { useObsReadOnly } from "../obsReadOnly";
import { DataPanelBody, type PanelDataContext } from "./DataPanel";
import { AttentionPanel, type WatchedFigure } from "./AttentionPanel";
import { cardRead } from "./cardRead";

/** A panel card's element id: the anchor a drill link (panel.drill.panel) scrolls to. */
export const panelAnchor = (panelId: string) => `panel-${panelId}`;

/** The figures an attention panel watches — its list, else every figure that declares display.good. */
function watchedBy(spec: Dashboard, panel: Panel): Panel[] {
  const ids = panel.attention?.watch;
  const cards = ids?.length ? ids.flatMap((id) => spec.panels.filter((p) => p.id === id)) : spec.panels.filter((p) => p.kind !== "attention" && !!p.display?.good);
  return [...cards, ...(panel.attention?.figures ?? [])];
}
import { isDeliveryKind, type DeliveryPanelContext } from "./DeliveryPanels";
import { browseParams } from "./dataPanelModel";
import type { DataSearch } from "../../Data/dataUrl-model";

export interface DashboardHrefs extends ExploreHrefs {
  data?: (search: DataSearch) => string;
  list: string;
  /** A release's page; `extra` is its search (`{ tab: "health", in: "prod" }`). */
  release: (version: string, extra?: Record<string, unknown>) => string;
  trace: (traceId: string) => string;
  /** One browser session (a sessions panel's row). Absent: rows are not links. */
  session?: (sessionId: string) => string;
  dashboard: (ref: DashboardRef, search?: DashboardSearch) => string;
}

export interface DashboardViewProps {
  project: string;
  dashRef: DashboardRef;
  /** The console scope: an environment name or "all". */
  env: string;
  /** The project's recorded environments (id ↔ name). */
  environments: readonly ObsEnvironment[];
  /** Every environment of the org, named `project/env`: what a `scope: "org"` dashboard reads and offers. */
  orgEnvironments?: readonly ObsEnvironment[];
  orgEnvironmentsLoading?: boolean;
  orgEnvironmentsError?: Error | null;
  onRetryOrgEnvironments?: () => void;
  search: DashboardSearch;
  onSearch: (next: Partial<DashboardSearch>) => void;
  onEnvChange: (env: string) => void;
  hrefs: DashboardHrefs;
  navigateTo: (href: string) => void;
  /**
   * The hub this dashboard is a tab of (dashboardHubs.ts): the page is titled
   * by the hub, and its tabs (or picker) open the hub's other dashboards with
   * the same time, comparison and refresh.
   */
  hub?: DashboardHub | null;
}

const NO_MARKERS: readonly ChartMarker[] = [];

/** Release comparison on a platform dashboard: no environment, so no release. */
const PLATFORM_NO_RELEASE: CompareTarget = {
  mode: "unavailable",
  reason: "A platform dashboard belongs to no environment, so there is no release to compare with.",
};

const NO_ORG_ENVS: readonly ObsEnvironment[] = [];

export function DashboardView({ project, dashRef, env: consoleEnv, environments: projectEnvironments, orgEnvironments = NO_ORG_ENVS, orgEnvironmentsLoading = false, orgEnvironmentsError = null, onRetryOrgEnvironments, search, onSearch, onEnvChange, hrefs: consoleHrefs, navigateTo, hub = null }: DashboardViewProps) {
  const org = useObservabilityOrg();
  const orgId = org.orgId;
  const queryClient = useQueryClient();
  const refresh: RefreshInterval = search.refresh ?? "off";
  const consoleExplore = useExploreHref();

  const doc = useDashboard(orgId, dashRef, dashRef.kind === "builtin" ? undefined : search.version, dashRef.kind === "builtin" ? undefined : search.release);
  // An organization view is a typed view with no panels to run; a project's
  // standard built-in is a spec over its data, read like a release dashboard.
  const orgView = dashRef.kind === "builtin" && !isStandardBuiltinRef(dashRef);
  // The demo's reason first (obsReadOnly.tsx): there, nobody can, admin or not.
  const obsLock = useObsReadOnly();
  const readOnlyReason = obsLock.reason;
  // Whether this reader may change the dashboard: the server's answer, and never on the demo console.
  const docCanWrite = !!doc.data?.canWrite && !obsLock.readOnly;
  const spec = doc.data?.spec;
  const summary = doc.data?.summary;
  // The dashboard's own default when the URL names no range: a day-grained one
  // declares "7d" and so never opens on a window that holds a single bucket.
  const defaultRange = dashboardDefaultRange(spec?.defaultRange);
  const range: RangePreset = search.range ?? defaultRange;
  // Its own comparison when the URL names none: a dashboard of headline
  // figures declares "period", so each opens beside its change.
  const defaultCompare = dashboardDefaultCompare(spec?.defaultCompare);
  const compare: CompareMode = search.compare ?? defaultCompare;
  // Data reads never poll implicitly. Keep bound time stable through telemetry
  // polling/re-renders; changing the range creates a new structured question.
  const browseWindow = useMemo(() => {
    const endMs = Date.now();
    return { startMs: endMs - rangeMs(range), endMs };
  }, [range]);

  // A platform dashboard's signals belong to no environment: it reads them
  // platform-wide whatever environment the top bar names.
  const platform = spec?.scope === "platform";
  // An org dashboard reads every project's environments: it names no project,
  // lists the org's environments as project/env, and narrows by its own picker
  // (the top bar's control is the route project's).
  const orgScoped = spec?.scope === "org";
  const orgRosterBlocked = orgScoped && (orgEnvironmentsLoading || !!orgEnvironmentsError);
  const orgPick = useMemo(() => orgSelection(orgEnvironments, search.orgEnvs), [orgEnvironments, search.orgEnvs]);
  const env = orgScoped ? orgPick.env : consoleEnv;
  const environments = orgScoped ? orgEnvironments : projectEnvironments;
  const envId = orgScoped ? (orgPick.ids.length === 1 ? orgPick.ids[0] : null) : env === ENV_ALL ? null : (environments.find((candidate) => candidate.name === env)?.id ?? null);
  const unrecorded = !orgScoped && !platform && env !== ENV_ALL && !envId;
  const envLabel = platform ? PLATFORM_SCOPE_LABEL : orgScoped ? orgScopeLabel(orgPick) : env === ENV_ALL ? "All environments" : env;
  // Its drill-downs and explorers read the same org-wide scope: the org's
  // pages on the picked environments, not the route project's console.
  const hrefs = useMemo(() => (orgScoped ? orgDashboardHrefs(consoleHrefs, orgPick) : consoleHrefs), [orgScoped, consoleHrefs, orgPick]);
  const exploreLink = useMemo(() => (orgScoped ? orgExploreHref(orgPick) : consoleExplore), [orgScoped, orgPick, consoleExplore]);
  const scope = useMemo<ObsScope | null>(() => {
    if (!orgId || unrecorded || orgRosterBlocked || orgView) return null;
    if (platform) return { orgId, envIds: [], filters: [], platformScope: true };
    return orgScoped ? orgQueryScope(orgId, orgPick) : { orgId, projectId: project, envIds: envId ? [envId] : [], filters: [] };
  }, [orgId, project, envId, unrecorded, orgRosterBlocked, platform, orgScoped, orgPick, orgView]);

  // Recently viewed: once per dashboard opened, and quietly — a view that
  // could not be recorded changes nothing the reader can see.
  const refKey = `${dashRef.kind}/${dashRef.projectId}/${dashRef.key}`;
  useEffect(() => {
    if (!orgId) return;
    void recordDashboardView(queryClient, orgId, dashRef).catch(() => undefined);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [orgId, refKey]);

  const star = useToggleDashboardStar(orgId);
  const [starredHere, setStarredHere] = useState<boolean | null>(null);
  useEffect(() => setStarredHere(null), [summary?.starred]);
  const starred = starredHere ?? !!summary?.starred;

  // ── Markers, bands, comparison ──
  const marks = !!spec && !platform && marksReleases(spec) && search.releases !== false;
  const releases = useReleaseMarkers(scope, range, environments, marks);
  const delivery = useMemo(() => (scope ? deliveryScopeOf(scope, environments) : null), [scope, environments]);
  // A platform dashboard belongs to no environment: the environment the top
  // bar names (hidden for it) must not lend it that environment's alert bands
  // or its last release to compare with. Previous-period comparison stays.
  const promotions = useReleases(delivery, 30 * 86_400_000, { enabled: !!spec && !!envId && !platform && !orgRosterBlocked && !orgView });
  // Both wait for the document: until it loads, a platform dashboard is not yet known to be one.
  const history = useAlertHistory(orgView || !spec || platform || orgRosterBlocked ? null : orgId, range, envId ?? undefined);
  const scopeEnvIds = useMemo(
    () => (envId ? [envId] : orgScoped && orgPick.ids.length ? orgPick.ids : environments.map((candidate) => candidate.id)),
    [envId, environments, orgScoped, orgPick.ids]
  );
  const bands = useMemo(
    () => platform || search.alerts === false ? [] : alertBands(history.data ?? [], scopeEnvIds, Date.now(), search.service),
    [platform, history.data, scopeEnvIds, search.service, search.alerts]
  );
  const now = Date.now();
  const releaseCompare = platform ? PLATFORM_NO_RELEASE : compareTarget("release", range, promotions.data?.promotions ?? [], envId, now);
  const asked = platform && compare === "release" ? PLATFORM_NO_RELEASE : compareTarget(compare, range, promotions.data?.promotions ?? [], envId, now);
  // A default the scope cannot honour (a release comparison over every
  // environment) opens without one, quietly: the viewer asked for nothing.
  const target: CompareTarget = asked.mode === "unavailable" && search.compare === undefined ? { mode: "off" } : asked;

  // ── Drill-down ──
  const [drill, setDrill] = useState<{ target: DrillTarget; panel: Panel; at: { x: number; y: number } } | null>(null);
  const closeDrill = useCallback(() => setDrill(null), []);

  // ── Dialogs ──
  const [dialog, setDialog] = useState<"copy" | "promote" | "archive" | null>(null);
  const writeOptions = useDashboardWriteOptions(orgId);
  const copy = useSaveAsCopy(writeOptions);
  const copyRequest = (input: { title: string; scope: "scope" | "all" }) =>
    saveAsCopyRequest({
      orgId: orgId as string,
      from: dashRef,
      projectId: project,
      title: input.title,
      envScope: envScopeOf(input.scope, env, (name) => environments.find((candidate) => candidate.name === name)?.id),
    });
  const promote = usePromoteDashboardToCode(writeOptions);
  const promoteVersion = (version: number | undefined) => promote.mutate(promoteDashboardToCodeRequest(orgId as string, dashRef, version));
  const archive = useArchiveDashboard(writeOptions);
  const restore = useRestoreDashboardVersion(writeOptions);
  const save = useSaveDashboard(writeOptions);

  // ── Editing ──
  const [layout, setLayout] = useState<Dashboard | null>(null);
  const [drawer, setDrawer] = useState<{ mode: DrawerMode; panel: Panel } | null>(null);
  const [alertPanel, setAlertPanel] = useState<Panel | null>(null);
  const { ask: askReliant, dialog: askReliantDialog } = useAskReliant({ forgeProject: project, envChoices: environments.map((candidate) => candidate.name) });
  const [removing, setRemoving] = useState<Panel | null>(null);
  const [dragging, setDragging] = useState<string | null>(null);

  // ── Full screen ──
  const tv = !!search.tv;
  const exitTv = useCallback(() => onSearch({ tv: undefined }), [onSearch]);
  const tvLayer = useEscapeLayer(tv, exitTv);

  if (doc.isLoading || org.isLoading || (orgScoped && orgEnvironmentsLoading)) return <DashboardSkeleton />;
  if (orgScoped && orgEnvironmentsError) return <ObsError error={orgEnvironmentsError} subject="organization environments" onRetry={onRetryOrgEnvironments} />;
  if (!orgId && org.error) return <ObsError error={org.error} subject={project} onRetry={() => void org.refetch()} />;
  if (doc.error || !spec || !summary) {
    const missing = doc.error instanceof ConnectError && doc.error.code === Code.NotFound;
    return missing ? (
      <div className="space-y-6" data-testid="dashboard-missing">
        <EmptyState
          icon={<LayoutDashboard className="h-6 w-6" aria-hidden="true" />}
          title="This dashboard isn't here"
          description={
            dashRef.kind === "release"
              ? "No release running in this project's environments carries it. It may have been renamed or removed from the repo."
              : "It was archived, or the link names one that never existed."
          }
        />
        <Link href={hrefs.list} className={INK_LINK}>
          All dashboards
        </Link>
      </div>
    ) : (
      <ObsError error={doc.error} subject={project} onRetry={() => void doc.refetch()} retrying={doc.isFetching} />
    );
  }

  if (summary.viewKind === "organization-costs") return <OrganizationCostsView orgId={orgId!} />;
  if (summary.viewKind === "organization-usage") return <OrganizationUsageView orgId={orgId!} />;
  if (summary.viewKind === "organization-billing") return <OrganizationBillingView orgId={orgId!} />;
  if (summary.viewKind === "llm-usage") return <LLMUsageView orgId={orgId!} />;

  const currentVersion = summary.workspace?.version ?? 0;
  const viewingOld = !!search.version && search.version !== currentVersion;
  const editable = !summary.readOnly && docCanWrite && !search.version && !search.release;
  const writeVersion = (next: Dashboard, message: string, done?: () => void) =>
    save.mutate(
      saveDashboardRequest({ orgId: orgId as string, projectId: project, slug: dashRef.key, spec: next, baseVersion: currentVersion, message }),
      { onSuccess: () => done?.() }
    );
  const shown = layout ?? spec;
  const workspaceScope = summary.workspace?.envIds.length
    ? summary.workspace.envIds.map((id) => environments.find((candidate) => candidate.id === id)?.name ?? id).join(", ")
    : "all environments";
  const services = spec.filters.some((filter) => filter.field === "service.name") && search.service ? [search.service] : [];
  const refreshEvery = refreshMs(refresh);
  const processForPanel = (panel: Panel) => viewerQuery(spec, panel, search).services[0];
  const exploreHref = (panel: Panel): string | null =>
    // The range this dashboard is showing, explicit or its own default: the
    // explorer link omits only the explorer's default, so a "7d" dashboard
    // opens Explore on seven days, not one hour.
    exploreLink?.(dashboardPivot(viewerQuery(spec, panel, search).panel, { service: processForPanel(panel), compare }), { range }) ?? null;
  const links = {
    traceHref: hrefs.trace,
    sessionHref: hrefs.session,
    searchHref: (panel: Panel) => {
      const { logs, traces } = drillSearches(viewerQuery(spec, panel, search).panel, {}, { range, service: processForPanel(panel) });
      return panel.signal === "logs" ? hrefs.logs(logs) : hrefs.traces(traces);
    },
  };

  // panel.drill: where a panel's detail lives, a dashboard of the same project,
  // opened on the range and comparison this one shows (its defaults included,
  // so a 30-day figure drills to 30 days, not to the target's own default)
  // and at the named panel.
  const drillHrefOf = (panel: Panel): string | null =>
    panel.drill ? hrefs.dashboard(drillTarget(dashRef, panel.drill.dashboard, hub), { range, compare, refresh: search.refresh }) + (panel.drill.panel ? `#${panelAnchor(panel.drill.panel)}` : "") : null;
  const card = (panel: Panel, index: number) => (
          // One panel's bad definition stops at its own cell (PanelErrorBoundary).
          <PanelErrorBoundary
            key={panel.id}
            panel={panel}
            onRemove={layout ? () => setLayout(removePanel(layout, panel.id)) : editable ? () => setRemoving(panel) : undefined}
          >
          {() => (
          <DashboardPanelCard
            panel={panel}
            dashboardId={spec.id}
            queryPanel={viewerQuery(spec, panel, search).panel}
            drillHrefOf={drillHrefOf}
            watched={
              panel.kind === "attention"
                ? watchedBy(spec, panel).map((p) => {
                    // Read as its card reads it: the same panel and services, so the same data and cache entry.
                    const q = viewerQuery(spec, p, search);
                    return { panel: q.panel, services: q.services };
                  })
                : undefined
            }
            layout={
              layout
                ? {
                    index,
                    count: layout.panels.length,
                    dragging: dragging === panel.id,
                    onMove: (to) => setLayout(movePanel(layout, panel.id, to)),
                    onResize: (span) => setLayout(resizePanel(layout, panel.id, span)),
                    onRemove: () => setLayout(removePanel(layout, panel.id)),
                    onDragStart: () => setDragging(panel.id),
                    onDragEnd: () => setDragging(null),
                    onDropOn: () => {
                      if (dragging && dragging !== panel.id) setLayout(movePanel(layout, dragging, index));
                      setDragging(null);
                    },
                  }
                : undefined
            }
            menu={[
              ...(editable && !layout
                ? [
                    { label: "Edit panel", onSelect: () => setDrawer({ mode: "edit" as const, panel }), testId: `dashboard-panel-edit-${panel.id}` },
                    { label: "Duplicate", onSelect: () => writeVersion(duplicatePanel(spec, panel.id), `Duplicated ${panel.title}`), testId: `dashboard-panel-duplicate-${panel.id}` },
                  ]
                : []),
              ...(!editable ? [{ label: "View spec", onSelect: () => setDrawer({ mode: "view" as const, panel }), testId: `dashboard-panel-view-${panel.id}` }] : []),
              ...(exploreHref(panel)
                ? [{ label: "Explore in Metrics", detail: "this query, editable", href: exploreHref(panel)!, testId: `dashboard-panel-explore-${panel.id}` }]
                : []),
              // A delivery panel (release health, promotions, DORA) reads the release ledger, not telemetry:
              // there are no spans to explore and no query to alert on.
              ...(isDeliveryKind(panel.kind)
                ? []
                : [
                    { label: panel.signal === "logs" ? "Explore in Logs" : "Explore in Traces", detail: "with this panel's service", href: links.searchHref(panel) },
                    { label: CREATE_ALERT_LABEL, detail: "as KCL", onSelect: () => setAlertPanel(panel), separated: true, testId: `dashboard-panel-alert-${panel.id}` },
                  ]),
              {
                label: "Ask Reliant",
                detail: "in a new chat",
                onSelect: () => void askReliant({ kind: "panel", panel, dashboard: summary.title, window: panel.minStep ? rangeForBucket(range, panel.minStep).range : range, env: env === ENV_ALL ? null : env }),
                testId: `dashboard-panel-ask-${panel.id}`,
              },
              ...(editable && !layout
                ? [{ label: "Remove panel", onSelect: () => setRemoving(panel), separated: true, testId: `dashboard-panel-remove-${panel.id}` }]
                : []),
            ]}
            scope={scope}
            dataContext={!platform && !orgScoped && envId && hrefs.data && scope ? {
              env: { id: envId, name: env }, href: hrefs.data,
              params: browseParams(spec, search, browseWindow),
            } : undefined}
            delivery={{ scope: platform || orgScoped ? null : delivery, environments, range, releaseHref: hrefs.release }}
            range={range}
            services={viewerQuery(spec, panel, search).services}
            refreshEvery={refreshEvery}
            target={target}
            bands={bands}
            links={{ ...links, onDrill: (drillTarget, at) => setDrill({ target: drillTarget, panel: viewerQuery(spec, panel, search).panel, at }) }}
          />
          )}
          </PanelErrorBoundary>
  );

  // Viewing a dashboard with sections draws each under its heading (forge
  // dashspec Section); editing the layout moves panels in their saved order,
  // so it lays them out flat.
  const sectioned = !layout && !!shown.sections?.length;
  const grid = (
    <ObsChartMarkersProvider markers={marks ? releases.markers : NO_MARKERS}>
      <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-4" data-testid="dashboard-grid" data-editing={layout ? "true" : undefined}>
        {sectioned
          ? panelGroups(shown, search).flatMap((group) => [
              ...(group.section
                ? [
                    <SectionHeading
                      key={`section:${group.section.id}`}
                      section={group.section}
                      hidden={group.hidden}
                      onToggle={() => onSearch({ hiddenSections: toggledHidden(search.hiddenSections, group.section!.id) })}
                    />,
                  ]
                : []),
              ...group.panels.map((panel, index) => card(panel, index)),
            ])
          : shown.panels.filter((panel) => !!layout || visiblePanel(panel, search)).map((panel, index) => card(panel, index))}
      </div>
      {!layout && shown.panels.every((panel) => !visiblePanel(panel, search)) && (
        <p className="rounded-lg border border-dashed border-border bg-surface-sunken p-4 text-sm text-ink-muted" role="status">
          All metrics are hidden in this view. Use Metrics to show them again; the saved dashboard is unchanged.
        </p>
      )}
    </ObsChartMarkersProvider>
  );

  const variables = (
    <VariablesBar
      scope={scope}
      env={env}
      environments={environments}
      range={range}
      defaultRange={defaultRange}
      service={search.service}
      hasProcessFilter={spec.filters.some((filter) => filter.field === "service.name")}
      compare={target.mode === "off" ? "off" : compare}
      defaultCompare={defaultCompare}
      target={target}
      releaseCompare={releaseCompare}
      refresh={refresh}
      onEnvChange={onEnvChange}
      onSearch={onSearch}
      tv={tv}
      orgPicker={orgScoped ? <OrgEnvPicker environments={orgEnvironments} selection={orgPick} onChange={(names) => onSearch({ orgEnvs: names.length ? names : undefined })} /> : undefined}
      filters={<ViewerFilters dashboard={spec} scope={scope} range={range} search={search} onSearch={onSearch} oneEnv={!orgScoped && !platform && env !== ENV_ALL} />}
      viewOptions={layout ? undefined : <ViewOptions dashboard={spec} search={search} onSearch={onSearch} />}
    />
  );
  // A hub's tabs carry what the reader set for the page, not this dashboard's own variables.
  const hubHref = (ref: DashboardRef) => hrefs.dashboard(ref, { range: search.range, compare: search.compare, refresh: search.refresh });
  const activeTab = hub?.tabs.find((tab) => isTabOf(tab, dashRef));
  const title = hub && hub.tabs.length > 1 ? hub.title : displayTitle(summary.title, project);

  if (tv) {
    return (
      <div
        {...tvLayer}
        className="fixed inset-0 z-[55] overflow-y-auto bg-surface-muted px-6 pb-10 pt-4"
        role="region"
        aria-label={`${summary.title}, full screen`}
        data-testid="dashboard-tv"
      >
        <div className="mb-4 flex items-center justify-between gap-4">
          <div className="min-w-0">
            <h1 className="truncate text-xl font-semibold tracking-tight text-ink">{summary.title}</h1>
            <p className="text-sm text-ink-muted">
              {envLabel} · {RANGE_LABELS[range].toLowerCase()}
              {refreshEvery ? ` · refreshes every ${refresh}` : ""}
            </p>
          </div>
          <button type="button" className={BUTTON_SECONDARY} onClick={exitTv} data-testid="dashboard-tv-exit">
            <X className="h-3.5 w-3.5" aria-hidden="true" />
            Exit full screen
          </button>
        </div>
        {grid}
      </div>
    );
  }

  return (
    <div className="space-y-4" data-testid="dashboard-view" data-kind={dashRef.kind}>
      <DashboardHeader
        testId="dashboard-header"
        title={title}
        titleAccessory={
          <>
            <StarButton
              starred={starred}
              title={summary.title}
              onToggle={() => {
                setStarredHere(!starred);
                star.mutate({ ref: dashRef, starred: !starred }, { onError: () => setStarredHere(null) });
              }}
              testId="dashboard-star"
            />
            <SourceMeta summary={summary} standard={isStandardBuiltinRef(dashRef)} panels={spec.panels.length} environments={environments} hrefs={hrefs} />
            {viewingOld && <Tag tone="warning">v{search.version}</Tag>}
          </>
        }
        meta={summary.workspace ? <WorkspaceMeta summary={summary} environments={environments} /> : undefined}
        actions={
          <>
            {dashRef.kind !== "builtin" && <HistoryMenu orgId={orgId} dashRef={dashRef} summary={summary} hrefs={hrefs} search={search} />}
            {summary.readOnly ? (
              <button
                type="button"
                className={BUTTON_SECONDARY}
                onClick={() => setDialog("copy")}
                disabled={!docCanWrite}
                title={docCanWrite ? readOnlyNote(summary) : readOnlyReason ?? "Only organization admins can create dashboards."}
                data-testid="dashboard-save-copy"
              >
                Save as copy
              </button>
            ) : (
              <>
                <button
                  type="button"
                  className={BUTTON_SECONDARY}
                  onClick={() => {
                    setDialog("promote");
                    promoteVersion(search.version);
                  }}
                  disabled={!docCanWrite}
                  title={docCanWrite ? undefined : readOnlyReason ?? "Only organization admins can promote dashboards."}
                  data-testid="dashboard-promote-open"
                >
                  Promote to code
                </button>
                {editable && (
                  <>
                    <button type="button" className={BUTTON_SECONDARY} onClick={() => setLayout(spec)} disabled={!!layout} data-testid="dashboard-edit-layout">
                      <LayoutGrid className="h-3.5 w-3.5" aria-hidden="true" />
                      Edit layout
                    </button>
                    <button
                      type="button"
                      className={BUTTON_PRIMARY}
                      onClick={() => setDrawer({ mode: "add", panel: starterPanel(spec) })}
                      disabled={!!layout}
                      data-testid="dashboard-add-panel"
                    >
                      <Plus className="h-3.5 w-3.5" aria-hidden="true" />
                      Add panel
                    </button>
                  </>
                )}
                <Menu
                  label="More actions"
                  trigger={<MoreHorizontal className="h-4 w-4" aria-hidden="true" />}
                  triggerClassName={cn(ICON_BUTTON, "h-8 w-8 border border-border bg-surface")}
                  testId="dashboard-more"
                  entries={[
                    { label: "Save as copy", onSelect: () => setDialog("copy"), disabled: !docCanWrite, testId: "dashboard-more-copy" },
                    {
                      label: "Archive dashboard",
                      detail: "versions are kept",
                      onSelect: () => setDialog("archive"),
                      disabled: !docCanWrite,
                      separated: true,
                      testId: "dashboard-more-archive",
                    },
                  ]}
                />
              </>
            )}
          </>
        }
      />

      {hub && hub.tabs.length > 1 && <HubTabs hub={hub} active={activeTab} href={hubHref} navigateTo={navigateTo} />}

      {viewingOld && (
        <div className="flex flex-wrap items-center gap-3 rounded-lg border border-border bg-surface px-3 py-2 text-sm" role="status" data-testid="dashboard-old-version">
          <span className="text-ink-muted">
            You are looking at <span className="font-medium text-ink">v{search.version}</span>. The current version is v{currentVersion}.
          </span>
          {docCanWrite && (
            <button
              type="button"
              className={BUTTON_SMALL}
              disabled={restore.isPending}
              onClick={() =>
                restore.mutate(
                  restoreDashboardVersionRequest(orgId as string, dashRef, search.version!, currentVersion),
                  { onSuccess: () => onSearch({ version: undefined }) }
                )
              }
              data-testid="dashboard-restore"
            >
              {restore.isPending ? "Restoring…" : `Restore v${search.version} as v${currentVersion + 1}`}
            </button>
          )}
          <Link href={hrefs.dashboard(dashRef, { ...search, version: undefined })} className={INK_LINK}>
            Back to the current version
          </Link>
          {!!restore.error && <span className="w-full text-xs text-danger-ink">{writeErrorMessage(restore.error)}</span>}
        </div>
      )}

      {search.release && (
        <div className="flex flex-wrap items-center gap-3 rounded-lg border border-border bg-surface px-3 py-2 text-sm" role="status" data-testid="dashboard-old-release">
          <span className="text-ink-muted">
            As it shipped in <span className="font-medium text-ink">{search.release}</span>.
          </span>
          <Link href={hrefs.dashboard(dashRef, { ...search, release: undefined })} className={INK_LINK}>
            Back to the current release
          </Link>
        </div>
      )}

      {variables}

      {layout && (
        <div className="flex flex-wrap items-center gap-3 rounded-lg border border-border bg-surface px-3 py-2 text-sm" role="status" data-testid="dashboard-layout-bar">
          <LayoutGrid className="h-4 w-4 text-ink-muted" aria-hidden="true" />
          <span className="flex-1 text-ink-muted">
            Editing the layout for {workspaceScope}: drag a panel by its handle (or use its arrows) to move it, and set its width from one to four columns.
          </span>
          {!!save.error && <span className="w-full text-xs text-danger-ink">{writeErrorMessage(save.error)}</span>}
          <button
            type="button"
            className={BUTTON_SECONDARY}
            onClick={() => {
              save.reset();
              setLayout(null);
            }}
          >
            Cancel
          </button>
          <button
            type="button"
            className={BUTTON_PRIMARY}
            disabled={save.isPending || layout.panels.length === 0}
            title={layout.panels.length === 0 ? "A dashboard keeps at least one panel." : undefined}
            onClick={() => writeVersion(layout, "Layout", () => setLayout(null))}
            data-testid="dashboard-layout-save"
          >
            {save.isPending ? "Saving…" : `Save layout v${currentVersion} → v${currentVersion + 1}`}
          </button>
        </div>
      )}
      {!layout && !drawer && !!save.error && (
        <p role="alert" className="rounded-lg border border-border bg-surface px-3 py-2 text-sm text-danger-ink" data-testid="dashboard-save-error">
          {writeErrorMessage(save.error)}
        </p>
      )}

      {unrecorded ? (
        <p className="rounded-lg border border-dashed border-border bg-surface px-4 py-5 text-sm text-ink-muted" data-testid="dashboard-unrecorded-env">
          Reliant has no record of <span className="font-medium text-ink">{env}</span>, so no telemetry is filed under it. Pick another environment.
        </p>
      ) : (
        grid
      )}

      {drill && (
        <DrillMenu drill={drill} range={range} service={processForPanel(drill.panel)} hrefs={hrefs} env={env} onClose={closeDrill} />
      )}

      {drawer && (
        <PanelDrawer
          mode={drawer.mode}
          panel={drawer.panel}
          dashboardTitle={summary.title}
          scope={scope}
          range={range}
          services={services}
          environments={environments}
          env={env}
          scopeLabel={`${platform ? PLATFORM_SCOPE_LABEL : orgScoped ? envLabel : env === ENV_ALL ? "all environments" : env}${search.service ? ` · ${search.service}` : ""}`}
          version={currentVersion}
          envScope={workspaceScope}
          saving={save.isPending}
          error={
            save.error ? (
              <p role="alert" className="text-xs text-danger-ink" data-testid="panel-drawer-error">
                {writeErrorMessage(save.error)}
              </p>
            ) : null
          }
          onCancel={() => {
            save.reset();
            setDrawer(null);
          }}
          onSave={(panel) =>
            writeVersion(upsertPanel(spec, panel), `${drawer.mode === "add" ? "Added" : "Edited"} ${panel.title}`, () => setDrawer(null))
          }
        />
      )}
      {askReliantDialog}
      {alertPanel && (
        <AlertFromPanelDialog panel={alertPanel} dashboardTitle={summary.title} environments={environments} env={env} services={services} onClose={() => setAlertPanel(null)} />
      )}
      <ConfirmationDialog
        open={!!removing}
        title={`Remove ${removing?.title ?? "this panel"}?`}
        description={`Saves v${currentVersion + 1} without it. v${currentVersion} keeps it, and History can restore it.`}
        confirmLabel="Remove panel"
        loading={save.isPending}
        onCancel={() => setRemoving(null)}
        onConfirm={() => removing && writeVersion(removePanel(spec, removing.id), `Removed ${removing.title}`, () => setRemoving(null))}
      />

      {dialog === "copy" && (
        <SaveCopyDialog
          sourceTitle={summary.title}
          what={!summary.readOnly ? "dashboard" : summary.source === "repo" ? "repo dashboard" : summary.source === "builtin" ? "built-in dashboard" : "generated dashboard"}
          env={env}
          pending={copy.isPending}
          error={copy.error}
          onCancel={() => {
            copy.reset();
            setDialog(null);
          }}
          onSave={(input) =>
            copy.mutate(copyRequest(input), {
              onSuccess: (res) => {
                setDialog(null);
                navigateTo(hrefs.dashboard(savedDashboardOf(res, "the copy").summary.ref, { ...search, version: undefined, release: undefined }));
              },
            })
          }
        />
      )}
      {dialog === "promote" && (
        <PromoteDialog
          title={summary.title}
          result={promote.data && promotedDashboardOf(promote.data)}
          pending={promote.isPending}
          error={promote.error}
          onRetry={() => promoteVersion(search.version)}
          onClose={() => {
            promote.reset();
            setDialog(null);
          }}
        />
      )}
      <ConfirmationDialog
        open={dialog === "archive"}
        title={`Archive ${summary.title}?`}
        description="It leaves the Dashboards list and frees its name. Its versions are kept, and a dashboard promoted to code is not affected."
        confirmLabel="Archive dashboard"
        loading={archive.isPending}
        onCancel={() => setDialog(null)}
        onConfirm={() =>
          archive.mutate(dashboardRefRequest(orgId as string, dashRef), {
            onSuccess: () => {
              setDialog(null);
              navigateTo(hrefs.list);
            },
          })
        }
      />
    </div>
  );
}

// ── Header pieces ───────────────────────────────────────────────────────────

/** Why a read-only dashboard cannot be changed here, and how to change it. */
function readOnlyNote(summary: DashboardSummary): string {
  if (summary.source === "repo") return `Declared in your repo${summary.release?.filePath ? ` at ${summary.release.filePath}` : ""}: edit it there, or save a copy to change it here.`;
  if (summary.source === "builtin") return "Built in for every project, over this project's data: save a copy to change it.";
  return "Generated by forge from your services on every release: save a copy to change it.";
}

/**
 * Where the dashboard came from, said small beside its title: "generated ·
 * v1.8.3" (the release a link). Why it is read-only, where it runs and how
 * many panels it has are the tooltip (the word's accessible description),
 * not a banner over the page.
 */
function SourceMeta({
  summary,
  standard,
  panels,
  environments,
  hrefs,
}: {
  summary: DashboardSummary;
  standard: boolean;
  panels: number;
  environments: readonly ObsEnvironment[];
  hrefs: DashboardHrefs;
}) {
  const nameOf = (id: string) => environments.find((candidate) => candidate.id === id)?.name ?? id;
  const version = summary.release?.releaseVersion;
  const where = summary.release?.envIds.length ? `Running in ${summary.release.envIds.map(nameOf).join(", ")}. ` : "";
  const about = (
    <>
      {summary.readOnly && <span data-testid="dashboard-readonly-note">{readOnlyNote(summary)} </span>}
      {where}
      {panels === 1 ? "1 panel" : `${panels} panels`}.
    </>
  );
  return (
    <span className="inline-flex items-center gap-1.5 text-sm text-ink-muted" data-testid="dashboard-source">
      <Tooltip content={about} tooltipClassName="max-w-xs">
        <span className="inline-flex items-center gap-1">
          {summary.readOnly && <Lock className="h-3 w-3" aria-hidden="true" />}
          {summary.source === "builtin" && standard ? "built-in" : SOURCE_LABELS[summary.source]}
        </span>
      </Tooltip>
      {summary.release && (
        <>
          <span aria-hidden="true">·</span>
          <span>
            <span className="sr-only">Shipped in </span>
            {version ? (
              <Link href={hrefs.release(version)} className={INK_LINK}>
                {version}
              </Link>
            ) : (
              "a release"
            )}
          </span>
        </>
      )}
    </span>
  );
}

/** A workspace dashboard's line: its version, who last edited it, and the environments it is for. */
function WorkspaceMeta({ summary, environments }: { summary: DashboardSummary; environments: readonly ObsEnvironment[] }) {
  const nameOf = (id: string) => environments.find((candidate) => candidate.id === id)?.name ?? id;
  const parts: ReactNode[] = [];
  if (summary.workspace) {
    const editor = summary.workspace.updatedBy ?? summary.workspace.createdBy;
    parts.push(
      <span key="version">
        v{summary.workspace.version}
        {summary.workspace.updatedAtMs ? ` · edited ${formatAgo(summary.workspace.updatedAtMs)}` : ""}
        {editor ? ` by ${editor.name || editor.email}` : ""}
      </span>
    );
    parts.push(
      <Tag key="scope" title="The environments this dashboard is about">
        {summary.workspace.envIds.length ? summary.workspace.envIds.map(nameOf).join(", ") : "all environments"}
      </Tag>
    );
  }
  return <>{parts}</>;
}

/**
 * A hub's tabs: each opens the hub's next dashboard, at its own URL, with the
 * page's time, comparison and refresh. Too many for a row (a project with
 * sixteen services) and it is a picker instead.
 */
function HubTabs({ hub, active, href, navigateTo }: { hub: DashboardHub; active: HubTab | undefined; href: (ref: DashboardRef) => string; navigateTo: (href: string) => void }) {
  const idOf = (tab: HubTab) => `${tab.ref.kind}/${tab.ref.key}`;
  const open = (id: string) => {
    const tab = hub.tabs.find((candidate) => idOf(candidate) === id);
    if (tab) navigateTo(href(tab.ref));
  };
  if (hub.picker) {
    return (
      <div className="flex flex-wrap items-center gap-2 border-b border-border pb-3" data-testid="dashboard-hub-picker">
        <VariableSelect
          id="dashboard-hub-tab"
          label={hub.id === "services" ? "Service" : "Dashboard"}
          value={active ? idOf(active) : ""}
          options={hub.tabs.map((tab) => ({ value: idOf(tab), label: tab.label }))}
          onChange={open}
        />
        <span className="text-xs text-ink-muted">{hub.tabs.length} dashboards</span>
      </div>
    );
  }
  return (
    <div className="-mt-1 overflow-x-auto" data-testid="dashboard-hub-tabs">
      <Tabs ariaLabel={hub.title} tabs={hub.tabs.map((tab) => ({ id: idOf(tab), label: tab.label }))} activeTab={active ? idOf(active) : ""} onChange={open} />
    </div>
  );
}

function HistoryMenu({
  orgId,
  dashRef,
  summary,
  hrefs,
  search,
}: {
  orgId: string | null;
  dashRef: DashboardRef;
  summary: DashboardSummary;
  hrefs: DashboardHrefs;
  search: DashboardSearch;
}) {
  const versions = useDashboardVersions(orgId, dashRef, true);
  const release = dashRef.kind === "release";
  const entries: MenuEntry[] = versions.isLoading
    ? [{ label: "Loading…", disabled: true }]
    : versions.error
      ? [{ label: "History could not be read", disabled: true }]
      : (versions.data ?? []).slice(0, 20).map((v) => {
          const who = v.author ? v.author.name || v.author.email : "";
          const when = v.createdAtMs ? formatAgo(v.createdAtMs) : "";
          const detail = [who, when].filter(Boolean).join(" · ");
          return release
            ? {
                label: v.releaseVersion || "a release",
                detail,
                checked: (search.release ?? "") === (v.current ? "" : v.releaseVersion),
                href: hrefs.dashboard(dashRef, { ...search, release: v.current ? undefined : v.releaseVersion }),
              }
            : {
                label: `v${v.version}${v.current ? " · current" : ""}${v.message ? ` — ${v.message}` : ""}`,
                detail,
                checked: (search.version ?? summary.workspace?.version) === v.version,
                href: hrefs.dashboard(dashRef, { ...search, version: v.current ? undefined : v.version }),
              };
        });
  if (!versions.isLoading && !versions.error && entries.length === 0) entries.push({ label: "No history yet", disabled: true });
  return (
    <Menu
      label="History"
      heading={release ? "Changes come from releases" : "Versions"}
      trigger={
        <>
          <History className="h-3.5 w-3.5" aria-hidden="true" />
          History
        </>
      }
      entries={entries}
      testId="dashboard-history"
    />
  );
}

// ── Variables bar ───────────────────────────────────────────────────────────

/** The toolbar's buttons stand beside its selects: the same 32px height. */
const TOOLBAR_BUTTON = cn(BUTTON_SMALL, "h-8 text-sm");

function VariablesBar({
  scope,
  env,
  environments,
  range,
  defaultRange,
  service,
  hasProcessFilter,
  compare,
  defaultCompare,
  target,
  releaseCompare,
  refresh,
  onEnvChange,
  onSearch,
  tv,
  orgPicker,
  filters,
  viewOptions,
}: {
  /** The dashboard's own filters (ViewerFilters), after the time and comparison. */
  filters?: ReactNode;
  /** The View options popover, beside refresh and share. Absent while the layout is edited. */
  viewOptions?: ReactNode;
  scope: ObsScope | null;
  env: string;
  environments: readonly ObsEnvironment[];
  range: RangePreset;
  defaultRange: RangePreset;
  service: string | undefined;
  hasProcessFilter: boolean;
  compare: CompareMode;
  /** The dashboard's own comparison: choosing it clears the URL's. */
  defaultCompare: CompareMode;
  target: CompareTarget;
  releaseCompare: CompareTarget;
  refresh: RefreshInterval;
  onEnvChange: (env: string) => void;
  onSearch: (next: Partial<DashboardSearch>) => void;
  tv: boolean;
  /** An org dashboard's own environment picker; it replaces the console's one. */
  orgPicker?: ReactNode;
}) {
  const overview = useServiceOverview(scope, range);
  const names = useMemo(() => {
    // Operator-sourced processes stay: the scope is the project's environments, so
    // they are the project's own (homeModel.serviceRows says why).
    const known = (overview.data?.services ?? []).map((s) => s.name);
    if (service && !known.includes(service)) known.unshift(service);
    return [...new Set(known)];
  }, [overview.data, service]);
  const [copied, setCopied] = useState(false);
  const later = useUnmountSafeTimeout();

  const share = () => {
    const url = new URL(window.location.href);
    url.searchParams.delete("tv");
    // The browser refuses the write when the document is not focused or the
    // permission is denied (NotAllowedError). Say so instead of leaving an
    // unhandled rejection: prod 1c42e505.
    navigator.clipboard?.writeText(url.toString()).then(
      () => {
        setCopied(true);
        later(() => setCopied(false), 2000);
      },
      () => toast.warning("Couldn't copy the link: the browser refused clipboard access. Copy it from the address bar."),
    );
  };

  return (
    // One row: what the panels read (environment, service, time, comparison,
    // the dashboard's filters), then how the page behaves (view options,
    // refresh, share, full screen). It wraps on a narrow screen.
    <div className="flex flex-wrap items-center gap-2" data-testid="dashboard-variables">
      {/* The console's top bar is the one environment selector. Full screen
          hides the top bar, so only there does the dashboard offer its own. */}
      {orgPicker}
      {tv && !orgPicker && (
        <VariableSelect
          id="dashboard-var-env"
          label="Environment"
          value={env}
          options={[...environments.map((candidate) => ({ value: candidate.name, label: candidate.name })), { value: ENV_ALL, label: "All" }]}
          onChange={onEnvChange}
        />
      )}
      {hasProcessFilter && <VariableSelect
        id="dashboard-var-service"
        // The deployed process (service.name): "Service" is the hub's picker of dashboards.
        label="Process"
        value={service ?? ""}
        options={[{ value: "", label: "All" }, ...names.map((name) => ({ value: name, label: name }))]}
        onChange={(value) => onSearch({ service: value || undefined })}
      />}
      <VariableSelect
        id="dashboard-var-range"
        label="Time"
        value={range}
        options={RANGE_PRESETS.map((preset) => ({ value: preset, label: RANGE_LABELS[preset] }))}
        onChange={(value) => onSearch({ range: value === defaultRange ? undefined : (value as RangePreset) })}
      />
      <Segmented
        label="Compare"
        value={compare}
        options={COMPARE_MODES.map((mode) => ({ value: mode, label: COMPARE_LABELS[mode] }))}
        onChange={(mode) => onSearch({ compare: mode === defaultCompare ? undefined : mode })}
        disabledReason={releaseCompare.mode === "unavailable" ? { release: releaseCompare.reason } : undefined}
        testId="dashboard-compare"
      />
      {target.mode === "unavailable" && (
        <span className="text-xs text-ink-muted" role="status" data-testid="dashboard-compare-unavailable">
          {target.reason}
        </span>
      )}
      {target.mode === "release" && (
        <span className="text-xs text-ink-muted" data-testid="dashboard-compare-release">
          dashed: the {formatSpan(rangeMs(range))} before {target.promotion.version || "the release"} reached {target.promotion.envName}
        </span>
      )}
      {filters}
      <span className="flex-1" />
      {viewOptions}
      <Menu
        label="Auto-refresh"
        trigger={
          <>
            <RefreshCw className="h-3 w-3" aria-hidden="true" />
            {refresh === "off" ? "Off" : refresh}
          </>
        }
        triggerClassName={TOOLBAR_BUTTON}
        heading="Auto-refresh"
        entries={REFRESH_INTERVALS.map((interval) => ({
          label: interval === "off" ? "Off" : `Every ${interval}`,
          checked: refresh === interval,
          onSelect: () => onSearch({ refresh: interval === "off" ? undefined : interval }),
        }))}
        testId="dashboard-refresh"
      />
      {!tv && (
        <>
          <button type="button" className={TOOLBAR_BUTTON} onClick={share} title="Copy a link with the env, service, time, compare and refresh" data-testid="dashboard-share">
            <Share2 className="h-3 w-3" aria-hidden="true" />
            {copied ? "Link copied" : "Share"}
          </button>
          <button
            type="button"
            className={TOOLBAR_BUTTON}
            onClick={() => onSearch({ tv: true })}
            aria-label="Full screen"
            title="Full screen, for a wall display"
            data-testid="dashboard-tv-open"
          >
            <Maximize2 className="h-3 w-3" aria-hidden="true" />
          </button>
        </>
      )}
    </div>
  );
}

function formatSpan(ms: number): string {
  const minutes = ms / 60_000;
  if (minutes < 60) return `${minutes} minutes`;
  if (minutes < 1440) return minutes === 60 ? "hour" : `${minutes / 60} hours`;
  return minutes === 1440 ? "day" : `${minutes / 1440} days`;
}

// ── Panels ──────────────────────────────────────────────────────────────────

/** A section's heading across the grid: its title, its description, and the toggle that hides or shows its panels. */
function SectionHeading({ section, hidden, onToggle }: { section: DashboardSection; hidden: boolean; onToggle: () => void }) {
  const Chevron = hidden ? ChevronRight : ChevronDown;
  return (
    <div className="col-span-full flex items-end justify-between gap-3 border-b border-border pb-1.5 pt-2 first:pt-0" data-testid={`dashboard-section-${section.id}`} data-hidden={hidden ? "true" : undefined}>
      <div className="min-w-0">
        <h2 className="text-base font-semibold tracking-tight text-ink">{section.title}</h2>
        {section.description && <p className="text-xs text-ink-muted">{section.description}</p>}
      </div>
      <button
        type="button"
        className={cn(BUTTON_SMALL, "shrink-0")}
        onClick={onToggle}
        aria-expanded={!hidden}
        aria-label={`${hidden ? "Show" : "Hide"} ${section.title}`}
        data-testid={`dashboard-section-toggle-${section.id}`}
      >
        <Chevron className="h-3 w-3" aria-hidden="true" />
        {hidden ? "Show" : "Hide"}
      </button>
    </div>
  );
}

interface PanelLayoutControls {
  index: number;
  count: number;
  dragging: boolean;
  onMove: (to: number) => void;
  onResize: (span: number) => void;
  onRemove: () => void;
  onDragStart: () => void;
  onDragEnd: () => void;
  onDropOn: () => void;
}

function DashboardPanelCard({
  panel,
  dashboardId,
  queryPanel,
  scope,
  dataContext,
  delivery,
  range: rangeOfCard,
  services,
  refreshEvery,
  target,
  bands,
  links,
  menu,
  layout,
  drillHrefOf,
  watched,
}: {
  panel: Panel;
  /** Names the panel's reads in control-plane's query_log (Forge-Panel). */
  dashboardId: string;
  queryPanel: Panel;
  /** Where a panel's detail lives (panel.drill). */
  drillHrefOf?: (panel: Panel) => string | null;
  /** An attention panel's watched figures, as their cards query them. */
  watched?: WatchedFigure[];
  scope: ObsScope | null;
  dataContext?: PanelDataContext;
  /** What a delivery-kind panel (release_health, promotions, delivery) reads. */
  delivery?: DeliveryPanelContext;
  range: RangePreset;
  services: string[];
  refreshEvery: number | false;
  target: CompareTarget;
  bands: readonly ChartBand[];
  links: ComponentProps<typeof PanelBody>["links"];
  menu: MenuEntry[];
  /** Set while the layout is edited: the panel's handle, arrows, width and remove. */
  layout?: PanelLayoutControls;
}) {
  // A panel that buckets by a fixed span (minStep: "1d") cannot be drawn from a
  // window shorter than that span: it would return one bucket. Widen it to the
  // smallest range holding two, and say so under the title; the other panels
  // stay on the dashboard's range.
  // Needs attention reads its watched figures through cardRead too, so a
  // figure there and its own card ask the same thing.
  const read = cardRead(rangeOfCard, queryPanel, target);
  const range = read.range;
  // A panel reads only once it is near the viewport: twenty panels do not all queue at mount.
  const [bodyRef, near] = useNearViewport();
  const rawQuery = usePanelQuery(scope, range, queryPanel, services, [], { refetchInterval: refreshEvery, enabled: near, dashboardId });
  // A panel whose last read was slow or heavy is refreshed on demand (its badge, or the dashboard's Refresh), not on a timer:
  // usePanelQuery stops its own polling, and its companion reads (comparison, sparkline, subtitle) stop with it.
  const cost = rawQuery.data?.cost;
  const companionEvery = refreshIntervalOf(cost, refreshEvery);
  // Not yet near is "not loaded yet", not "no data".
  const query = near || !panelRunsQuery(queryPanel.kind) ? rawQuery : { ...rawQuery, isLoading: true };
  // A sql panel compares only the figures it draws: its statement's windows
  // (cohorts, rolling days) need not shift with the range the way a series'
  // buckets do, so its charts are not overlaid. It asks once the figures came.
  const comparable =
    (panel.kind === "line" || panel.kind === "number" || (panel.kind === "sql" && drawsSqlFigures(queryPanel, rawQuery.data))) &&
    (target.mode === "period" || target.mode === "release");
  const compareQuery = usePanelQuery(scope, range, queryPanel, services, [], {
    offset: read.compare?.offset,
    refetchInterval: companionEvery,
    enabled: comparable && near,
    dashboardId,
  });
  // A sql figure's sparkline: its trendSql, over the same window.
  const trendPanel = useMemo(() => sqlTrendPanel(queryPanel), [queryPanel]);
  // A bar list's trend is a sparkline per row.
  const trendEnabled = !!trendPanel && near && (drawsSqlFigures(queryPanel, rawQuery.data) || queryPanel.display?.style === "barlist");
  const trendQuery = usePanelQuery(scope, range, trendPanel ?? queryPanel, services, [], {
    refetchInterval: companionEvery,
    enabled: trendEnabled,
    // Labelled like the figure's own read (Forge-Panel: <dashboard>/<panel>.trend), so query_log names the sparkline's statement too.
    dashboardId,
  });
  // A sql panel's subtitle ("since 14 Nov"): its subtitleSql's first cell, over the same window.
  const subtitlePanel = useMemo(() => sqlSubtitlePanel(queryPanel), [queryPanel]);
  const subtitleQuery = usePanelQuery(scope, range, subtitlePanel ?? queryPanel, services, [], {
    refetchInterval: companionEvery,
    enabled: !!subtitlePanel && near,
    // Forge-Panel: <dashboard>/<panel>.subtitle in query_log.
    dashboardId,
  });
  const subtitle = subtitlePanel ? subtitleOf(subtitleQuery.data) : null;
  // Disabled observers may expose the primary read's cached data. Refresh only
  // enabled reads, once per cache key, without restarting an in-flight request.
  const refreshCard = () => {
    if (!scope || !near || !panelRunsQuery(queryPanel.kind)) return;
    const seen = new Set<string>();
    const reads = [
      { query: rawQuery, panel: queryPanel, enabled: true, offset: undefined },
      { query: compareQuery, panel: queryPanel, enabled: comparable, offset: read.compare?.offset },
      { query: trendQuery, panel: trendPanel ?? queryPanel, enabled: trendEnabled, offset: undefined },
      { query: subtitleQuery, panel: subtitlePanel ?? queryPanel, enabled: !!subtitlePanel, offset: undefined },
    ];
    for (const entry of reads) {
      if (!entry.enabled) continue;
      const key = hashKey(panelQueryKey(scope, range, entry.panel, services, [], entry.offset, dashboardId));
      if (seen.has(key)) continue;
      seen.add(key);
      void entry.query.refetch({ cancelRefetch: false });
    }
  };
  const span = spanOf(panel);
  // The chart shifts the comparison by what the read went back by (cardRead), not the dashboard's range.
  const offsetSec = read.compare ? Math.round(read.compare.shiftMs / 1000) : 0;
  const drillHref = drillHrefOf?.(panel) ?? null;
  // Opened from another dashboard's drill link to this panel: bring it into
  // view once it is laid out (the router's own hash scroll runs before the
  // dashboard has loaded).
  useEffect(() => {
    const anchor = panelAnchor(panel.id);
    if (window.location.hash === `#${anchor}`) document.getElementById(anchor)?.scrollIntoView({ block: "start" });
  }, [panel.id]);
  return (
    <Card
      padding="none"
      className={cn(
        "relative min-w-0 md:[grid-column:span_var(--span-md)/span_var(--span-md)] xl:[grid-column:span_var(--span)/span_var(--span)]",
        layout && "border-dashed",
        layout?.dragging && "opacity-50"
      )}
      style={{ ["--span" as string]: String(span), ["--span-md" as string]: String(Math.min(span, 2)) }}
      id={panelAnchor(panel.id)}
      data-testid={`dashboard-panel-${panel.id}`}
      data-kind={panel.kind}
      draggable={!!layout}
      onDragStart={layout ? (event) => {
        event.dataTransfer.effectAllowed = "move";
        event.dataTransfer.setData("text/plain", panel.id);
        layout.onDragStart();
      } : undefined}
      onDragEnd={layout?.onDragEnd}
      onDragOver={layout ? (event) => event.preventDefault() : undefined}
      onDrop={layout ? (event) => {
        event.preventDefault();
        layout.onDropOn();
      } : undefined}
    >
      <div className="flex items-start justify-between gap-2 px-4 pt-3">
        <div className="flex min-w-0 items-start gap-1.5">
          {layout && (
            <span className="mt-0.5 cursor-grab text-ink-muted active:cursor-grabbing" title="Drag to move" aria-hidden="true">
              <GripVertical className="h-4 w-4" />
            </span>
          )}
          <div className="min-w-0">
            <h2 className="truncate text-sm font-medium text-ink">{panel.title || panel.id}</h2>
            {subtitle && (
              <p className="truncate text-xs text-ink-muted" data-testid={`dashboard-panel-subtitle-${panel.id}`}>
                {subtitle}
              </p>
            )}
            {query.data && <ObsAsOf updatedAt={query.dataUpdatedAt} className="mt-0.5" />}
            <PanelCostBadge
              cost={cost}
              title={panel.title || panel.id}
              onRefresh={refreshCard}
              refreshing={rawQuery.isFetching}
              testId={`dashboard-panel-cost-${panel.id}`}
            />
            {panel.description && <p className="truncate text-xs text-ink-muted" title={panel.description}>{panel.description}</p>}
            {panelRunsQuery(queryPanel.kind) && (
              <RangeCapNote range={range} read={panelRead(queryPanel)} subject={queryPanel.signal === "logs" ? "Logs are" : "Traces are"} testId={`dashboard-panel-capped-${panel.id}`} />
            )}
            {read.widened && (
              <p className="truncate text-xs text-warning-ink" data-testid={`dashboard-panel-widened-${panel.id}`} title={`This panel groups by a ${bucketLabel(queryPanel.minStep)} bucket, so it shows ${RANGE_LABELS[range].toLowerCase()} instead of ${RANGE_LABELS[rangeOfCard].toLowerCase()}.`}>
                Window smaller than this panel&apos;s {bucketLabel(queryPanel.minStep)} bucket: showing {RANGE_LABELS[range].toLowerCase()}
              </p>
            )}
          </div>
        </div>
        {drillHref && !layout && (
          <Link
            href={drillHref}
            className="no-color ml-auto mt-0.5 inline-flex shrink-0 items-center gap-0.5 whitespace-nowrap text-xs text-ink-muted hover:text-ink"
            data-testid={`dashboard-panel-drill-${panel.id}`}
          >
            {panel.drill?.label ?? "Details"}
            <ArrowRight className="h-3 w-3" aria-hidden="true" />
          </Link>
        )}
        {layout ? (
          <div className="flex shrink-0 items-center gap-0.5" data-testid={`dashboard-panel-layout-${panel.id}`}>
            <button type="button" className={ICON_BUTTON} aria-label={`Move ${panel.title} earlier`} disabled={layout.index === 0} onClick={() => layout.onMove(layout.index - 1)}>
              <ArrowLeft className="h-3.5 w-3.5" aria-hidden="true" />
            </button>
            <button type="button" className={ICON_BUTTON} aria-label={`Move ${panel.title} later`} disabled={layout.index === layout.count - 1} onClick={() => layout.onMove(layout.index + 1)}>
              <ArrowRight className="h-3.5 w-3.5" aria-hidden="true" />
            </button>
            <button
              type="button"
              className={cn(BUTTON_SMALL, "h-7 px-2 tabular-nums")}
              aria-label={`Width of ${panel.title}: ${span} of ${GRID_SPANS} columns. Change it.`}
              title="Width: one to four columns"
              onClick={() => layout.onResize((span % GRID_SPANS) + 1)}
              data-testid={`dashboard-panel-resize-${panel.id}`}
            >
              {span}/{GRID_SPANS}
            </button>
            <button type="button" className={ICON_BUTTON} aria-label={`Remove ${panel.title}`} onClick={layout.onRemove} data-testid={`dashboard-panel-layout-remove-${panel.id}`}>
              <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
            </button>
          </div>
        ) : (
          <Menu
            label={`Panel actions for ${panel.title || panel.id}`}
            trigger={<MoreHorizontal className="h-4 w-4" aria-hidden="true" />}
            triggerClassName={ICON_BUTTON}
            entries={menu}
            testId={`dashboard-panel-menu-${panel.id}`}
          />
        )}
      </div>
      <div ref={bodyRef} className="px-4 pb-4 pt-2">
        {panel.kind === "attention" ? (
          <AttentionPanel
            panel={panel}
            watched={watched ?? []}
            scope={scope}
            dashboardId={dashboardId}
            enabled={near}
            drillHref={(p) => drillHrefOf?.(p) ?? null}
            compare={
              target.mode === "release" || target.mode === "period"
                ? {
                    label: target.mode === "release" ? target.label : "previous period",
                    // Each figure as its own card reads it: its widened range and its comparison.
                    readOf: (p) => cardRead(rangeOfCard, p, target),
                  }
                : null
            }
          />
        ) : (
        <DataPanelBody
          context={near ? dataContext : undefined}
          delivery={near ? delivery : undefined}
          panel={queryPanel}
          query={query}
          compare={comparable && offsetSec ? { query: compareQuery, label: target.mode === "release" ? target.label : "previous period", offsetSec } : undefined}
          trend={trendPanel ? trendQuery : undefined}
          bands={panel.kind === "line" ? bands : undefined}
          links={links}
        />
        )}
      </div>
    </Card>
  );
}

function DrillMenu({
  drill,
  range,
  service,
  hrefs,
  env,
  onClose,
}: {
  drill: { target: DrillTarget; panel: Panel; at: { x: number; y: number } };
  range: RangePreset;
  service: string | undefined;
  hrefs: DashboardHrefs;
  env: string;
  onClose: () => void;
}) {
  const searches = drillSearches(drill.panel, drill.target.group, { range, service });
  const entries: MenuEntry[] = [
    { label: "View logs", detail: "filtered to this series", href: hrefs.logs(searches.logs), testId: "drill-logs" },
    { label: "View traces", detail: "filtered to this series", href: hrefs.traces(searches.traces), testId: "drill-traces" },
  ];
  // "" when no single workload is meant (an org dashboard over several environments).
  const workload = searches.service ? hrefs.workload(searches.service) : "";
  if (searches.service && workload) entries.push({ label: "Open workload", detail: searches.service, href: workload, testId: "drill-workload" });
  return (
    <PointMenu
      at={drill.at}
      heading={
        <span className="block truncate">
          {drill.target.label} · {env === ENV_ALL ? "all environments" : env}
        </span>
      }
      entries={entries}
      onClose={onClose}
      testId="dashboard-drill"
    />
  );
}

function DashboardSkeleton() {
  return (
    <div className="space-y-4" aria-busy="true" aria-label="Loading the dashboard" data-testid="dashboard-loading">
      <div className="space-y-2">
        <div className="h-7 w-64 animate-pulse rounded bg-ink/5 motion-reduce:animate-none" />
        <div className="h-4 w-96 animate-pulse rounded bg-ink/5 motion-reduce:animate-none" />
      </div>
      <div className="h-11 animate-pulse rounded-lg border border-border bg-surface motion-reduce:animate-none" />
      <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-4">
        {[1, 1, 1, 1, 3, 1, 2, 2].map((span, index) => (
          <div
            key={index}
            className="h-36 animate-pulse rounded-lg border border-border bg-surface motion-reduce:animate-none xl:[grid-column:span_var(--span)/span_var(--span)]"
            style={{ ["--span" as string]: String(span) }}
          />
        ))}
      </div>
    </div>
  );
}
