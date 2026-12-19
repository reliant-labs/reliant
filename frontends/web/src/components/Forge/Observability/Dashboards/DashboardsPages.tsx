// Copyright (c) 2025 Reliant Labs

/**
 * The Dashboards index and one dashboard as console routes:
 *
 *   /forge/p/:project/observability/dashboards
 *   /forge/p/:project/observability/dashboards/:kind/:key
 *
 * This file only adapts the console to the pages — the project and scope
 * from the console context, the recorded environments from its roster, the
 * URL's search state, and every href built by the console's own paths — so
 * DashboardsList and DashboardView know nothing about
 * routing, which is what lets the preview harness and the tests mount them on
 * fixtures.
 */

import { useCallback, useMemo, type ReactNode } from "react";
import { useNavigate, useParams, useSearch } from "@tanstack/react-router";

import Card from "@/components/forge-ui/card";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";

import { useOrgEnvironments } from "@/hooks/apps-queries";
import type { DashboardRef } from "@/services/controlPlane/observability/dashboardTypes";

import { useForgeConsole } from "../../Console/consoleContext";
import { ENV_ALL } from "../../Console/envScope";
import { NoEnvironmentsState } from "../../Console/NoEnvironmentsState";
import { CloudNotice } from "../../SourceNotices";
import { orgPlaceOf, type ObsEnvironment } from "../obsPlace";
import type { ObsSearch } from "../obsSearch";
import type { ObsTopic } from "../ObsStates";
import { useDeclaredEnvironments } from "../useDeclaredEnvironments";
import { builtinPageRef, compareParam, isDashboardPageKind, isStandardBuiltinRef, rangeParam, refreshParam, type DashboardSearch } from "./dashboardModel";
import { isDashboardGroup, type DashboardGroup } from "./dashboardGroups";
import { DashboardsList, type DashboardsSearch } from "./DashboardsList";
import { DashboardView, type DashboardHrefs } from "./DashboardView";
import type { DashboardHub } from "./dashboardHubs";
import { useDashboardHub } from "./useDashboardHub";
import { useSeveralApps, type SeveralApp } from "../../Console/severalProjects";
import { dashboardAppTag, orgDashboardHref } from "../../Org/OrgDashboards";

/** The roster's recorded environments, as the observability pages address them (control-plane id ↔ name). */
function useRecordedEnvs(): ObsEnvironment[] {
  const { roster } = useForgeConsole();
  const recorded = useMemo(
    () => roster.envs.flatMap((candidate) => (candidate.live ? [{ id: candidate.live.id, name: candidate.name }] : [])),
    [roster.envs]
  );
  // A panel can become an alert rule, and the dialog names the rules each
  // environment already declares.
  return useDeclaredEnvironments(recorded);
}

/** Every environment of the org as `project/env` (hooks/apps-queries.ts): what an org-scoped dashboard offers. */
function useOrgScopedEnvs() {
  const query = useOrgEnvironments();
  const environments = useMemo(() => orgPlaceOf(query.data?.envs ?? []).environments, [query.data]);
  const unavailable = query.data && query.data.availability !== "available";
  return {
    environments,
    loading: query.isLoading,
    error: query.error ?? (unavailable ? new Error(query.data?.detail || "Organization environments are unavailable") : !query.isLoading && !query.data ? new Error("Organization environments could not be read") : null),
    retry: () => void query.refetch(),
  };
}

/** Merge viewer state into the URL; dashboard controls keep browser history. */
function useSearchUpdater<T extends object>(replace = true) {
  const navigate = useNavigate();
  return useCallback(
    (next: Partial<T>) =>
      void navigate({
        to: ".",
        search: (prev: Record<string, unknown>) => ({ ...prev, ...next }),
        replace,
      }),
    [navigate, replace]
  );
}

/**
 * The list's filters in the URL. Its dashboard group is `?dashGroup=`:
 * `?group=` is the shell's project group (routeSchemas PROJECTS_CARRIED),
 * which the console carries through every page, this one included. A link
 * from before the rename names the dashboard group as `?group=<group>` (a
 * project group's id is a UUID, never one of DASHBOARD_GROUPS): it still
 * filters, and the first change of filter moves it to `dashGroup`.
 */
export function useListSearch(): { search: DashboardsSearch & { apps?: string[] }; onSearch: (next: Partial<DashboardsSearch>) => void } {
  const raw = useSearch({ strict: false }) as Omit<DashboardsSearch, "group"> & { dashGroup?: DashboardGroup; group?: unknown; apps?: string[] };
  const legacy = isDashboardGroup(raw.group) ? raw.group : undefined;
  const update = useSearchUpdater<Record<string, unknown>>();
  const onSearch = useCallback(
    (next: Partial<DashboardsSearch>) => {
      const { group, ...rest } = next;
      const dashGroup = "group" in next ? { dashGroup: group } : legacy ? { dashGroup: legacy } : {};
      update({ ...rest, ...dashGroup, ...(legacy ? { group: undefined } : {}) });
    },
    [update, legacy]
  );
  const search = { q: raw.q, group: raw.dashGroup ?? legacy, source: raw.source, owner: raw.owner, apps: raw.apps };
  return { search, onSearch };
}

type ConsoleHref = ReturnType<typeof useForgeConsole>["href"];

/**
 * A workload is one per environment: with every environment in scope and
 * none named, the Overview filtered to it lets the reader pick one.
 */
function workloadPath(href: ConsoleHref, where: string, name: string): string {
  return where === ENV_ALL ? href({ kind: "overview" }, { q: name }) : href({ kind: "workload", env: where, name });
}

/** Every href the observability pages link to, from the console's own paths (and carrying the scope). */
function useObservabilityHrefs(): DashboardHrefs {
  const { href, env } = useForgeConsole();
  return useMemo(
    () => ({
      data: (search) => href({ kind: "data" }, { ...search }),
      logs: (search: ObsSearch = {}) => href({ kind: "obs-view", view: "logs" }, { ...search }),
      traces: (search: ObsSearch = {}) => href({ kind: "obs-view", view: "traces" }, { ...search }),
      profiles: (search: ObsSearch = {}) => href({ kind: "obs-view", view: "profiles" }, { ...search }),
      alerts: href({ kind: "obs-view", view: "alerts" }),
      dashboards: href({ kind: "obs-view", view: "dashboards" }),
      list: href({ kind: "obs-view", view: "dashboards" }),
      releases: href({ kind: "releases" }),
      release: (version: string, extra?: Record<string, unknown>) => href({ kind: "release", version }, extra),
      trace: (traceId: string) => href({ kind: "obs-view", view: "traces" }, { trace: traceId, range: "7d" }),
      session: (sessionId: string) => href({ kind: "obs-view", view: "sessions" }, { session: sessionId }),
      workload: (name: string, envName?: string | null) => workloadPath(href, envName ?? env, name),
      dashboard: (ref: DashboardRef, search: DashboardSearch = {}) =>
        ref.kind === "template" ? href({ kind: "obs-view", view: "dashboards" }) : href({ kind: "dashboard", dashKind: ref.kind, key: ref.key }, { ...search }),
    }),
    [href, env]
  );
}

/**
 * What every one of these pages shows before its own body: the roster still
 * loading, or a project with no environment Reliant has recorded — there is
 * no telemetry to show and no environment to scope a dashboard to.
 */
function RosterGate({ testId, topic, children }: { testId: string; topic: ObsTopic; children: ReactNode }) {
  const { roster } = useForgeConsole();
  const environments = useRecordedEnvs();
  if (roster.isLoading || roster.resolvingName) {
    return (
      <Card padding="none" aria-label="Loading" aria-busy="true" data-testid={`${testId}-loading`}>
        <SkeletonLoader variant="table-row" count={4} />
      </Card>
    );
  }
  return (
    <div className="space-y-4" data-testid={testId}>
      <CloudNotice availability={roster.live.data?.availability} detail={roster.live.data?.detail} />
      {environments.length === 0 ? <NoEnvironmentsState topic={topic} /> : children}
    </div>
  );
}

function useNavigateTo() {
  const navigate = useNavigate();
  return useCallback((target: string) => void navigate({ href: target }), [navigate]);
}

export function DashboardsPage() {
  const several = useSeveralApps();
  if (several) return <DashboardsAcrossProjects several={several.apps} />;
  return <ProjectDashboardsPage />;
}

/**
 * Dashboards of several projects (U6c): the org-wide list (read-only; each
 * row opens in its app), narrowed to the shell's projects by default, plus
 * the organization's own views. The `apps` key is the URL's.
 */
function DashboardsAcrossProjects({ several }: { several: readonly SeveralApp[] }) {
  const apps = useMemo(() => several.map((candidate) => candidate.app), [several]);
  const appTag = useMemo(() => dashboardAppTag(several), [several]);
  const navigate = useNavigate();
  const { search, onSearch } = useListSearch();
  const navigateTo = useNavigateTo();
  const orgEnvironments = useOrgScopedEnvs();
  const selected = search.apps ?? apps;
  const appFilter = useMemo(
    () => ({
      selected,
      onChange: (next: string[]) => void navigate({ to: ".", search: (prev: Record<string, unknown>) => ({ ...prev, apps: next.length ? next : undefined }), replace: true } as never),
    }),
    [selected, navigate]
  );
  return (
    // The list draws the page's one header ("N dashboards across M apps").
    <div className="space-y-4" data-testid="console-dashboards" data-mode="several">
      <DashboardsList env="all" environments={orgEnvironments.environments} search={{ q: search.q, group: search.group, source: search.source, owner: search.owner }} onSearch={onSearch} hrefs={ORG_HREFS} navigateTo={navigateTo} appFilter={appFilter} appTag={appTag} />
    </div>
  );
}

const ORG_HREFS = { dashboard: orgDashboardHref };

function ProjectDashboardsPage() {
  const { forgeProject, env, roster } = useForgeConsole();
  const { search, onSearch } = useListSearch();
  const environments = useRecordedEnvs();
  const hrefs = useObservabilityHrefs();
  const navigateTo = useNavigateTo();
  const listHrefs = useMemo(() => ({ dashboard: hrefs.dashboard }), [hrefs]);
  return (
    // Not behind RosterGate: organization costs are a builtin dashboard that
    // needs no deployed environment, so the list stays reachable and the
    // getting-started guidance sits above it instead of replacing it — once the
    // roster has answered: while it loads, or when it failed, "no environments"
    // would be a claim nobody checked.
    <div className="space-y-4" data-testid="console-dashboards">
      <CloudNotice availability={roster.live.data?.availability} detail={roster.live.data?.detail} />
      {environments.length === 0 && !roster.isLoading && !roster.resolvingName && <NoEnvironmentsState topic="dashboards" />}
      <DashboardsList
        project={forgeProject}
        env={env}
        environments={environments}
        // An old `view` (the retired Overview tab) is read and ignored: every link lands on the list.
        search={{ q: search.q, group: search.group, source: search.source, owner: search.owner }}
        onSearch={onSearch}
        hrefs={listHrefs}
        navigateTo={navigateTo}
      />
    </div>
  );
}

export function DashboardPage() {
  const { forgeProject, env } = useForgeConsole();
  const { kind, key = "" } = useParams({ strict: false }) as { kind?: string; key?: string };
  const environments = useRecordedEnvs();
  const dashRef = useMemo<DashboardRef | null>(
    () => (!isDashboardPageKind(kind) ? null : kind === "builtin" ? builtinPageRef(key, forgeProject) : { kind, projectId: forgeProject, key }),
    [kind, forgeProject, key]
  );
  // The hub the dashboard is a tab of, from the index the nav already reads for this scope (one cache entry).
  const hub = useDashboardHub(forgeProject, env === ENV_ALL ? undefined : environments.find((candidate) => candidate.name === env)?.id, dashRef);
  if (!dashRef) return null;
  return <DashboardBody dashRef={dashRef} hub={hub} />;
}

/**
 * One dashboard in the console, by ref: the URL's viewer state, the scope and
 * every link. DashboardPage mounts it for `dashboards/$kind/$key`; the
 * Analytics page mounts it for each built-in tab (U6c) with no hub, its own
 * tabs standing in for the hub's.
 */
export function DashboardBody({ dashRef, hub = null }: { dashRef: DashboardRef; hub?: DashboardHub | null }) {
  const { forgeProject, env, setEnv } = useForgeConsole();
  const key = dashRef.key;
  const raw = useSearch({ strict: false }) as Record<string, unknown>;
  const onSearch = useSearchUpdater<DashboardSearch>(false);
  const environments = useRecordedEnvs();
  const orgEnvironments = useOrgScopedEnvs();
  const hrefs = useObservabilityHrefs();
  const navigateTo = useNavigateTo();
  const search: DashboardSearch = {
    range: rangeParam(raw.range),
    service: typeof raw.service === "string" ? raw.service : undefined,
    rpcService: typeof raw.rpcService === "string" ? raw.rpcService : undefined,
    rpcMethod: typeof raw.rpcMethod === "string" ? raw.rpcMethod : undefined,
    rpcProcedure: typeof raw.rpcProcedure === "string" ? raw.rpcProcedure : undefined,
    variables: raw.variables && typeof raw.variables === "object" && !Array.isArray(raw.variables) ? raw.variables as Record<string, string> : undefined,
    breakdown: typeof raw.breakdown === "string" ? raw.breakdown : undefined,
    hiddenSections: Array.isArray(raw.hiddenSections) ? raw.hiddenSections.filter((id): id is string => typeof id === "string") : undefined,
    hiddenPanels: Array.isArray(raw.hiddenPanels) ? raw.hiddenPanels.filter((id): id is string => typeof id === "string") : undefined,
    releases: typeof raw.releases === "boolean" ? raw.releases : undefined,
    alerts: typeof raw.alerts === "boolean" ? raw.alerts : undefined,
    compare: raw.compare === undefined ? undefined : compareParam(raw.compare),
    refresh: raw.refresh === undefined ? undefined : refreshParam(raw.refresh),
    tv: raw.tv === true || undefined,
    version: typeof raw.version === "number" ? raw.version : undefined,
    release: typeof raw.release === "string" ? raw.release : undefined,
    orgEnvs: Array.isArray(raw.orgEnvs) ? raw.orgEnvs.filter((name): name is string => typeof name === "string") : undefined,
  };
  // Organization accounting is discoverable without a deployed environment. A
  // project's standard built-ins read its environments, like any dashboard.
  if (dashRef.kind === "builtin" && !isStandardBuiltinRef(dashRef)) return <DashboardView key={`builtin/${key}`} project={forgeProject} dashRef={dashRef} env={env} environments={environments} orgEnvironments={orgEnvironments.environments} orgEnvironmentsLoading={orgEnvironments.loading} orgEnvironmentsError={orgEnvironments.error} onRetryOrgEnvironments={orgEnvironments.retry} search={search} onSearch={onSearch} onEnvChange={setEnv} hrefs={hrefs} navigateTo={navigateTo} />;
  return (
    <RosterGate testId="console-dashboard" topic="dashboards">
      <DashboardView
        // Another dashboard is another page: nothing (an open dialog, a drill menu) carries over.
        key={`${dashRef.kind}/${dashRef.key}`}
        project={forgeProject}
        dashRef={dashRef}
        env={env}
        environments={environments}
        orgEnvironments={orgEnvironments.environments} orgEnvironmentsLoading={orgEnvironments.loading} orgEnvironmentsError={orgEnvironments.error} onRetryOrgEnvironments={orgEnvironments.retry}
        search={search}
        onSearch={onSearch}
        onEnvChange={setEnv}
        hrefs={hrefs}
        navigateTo={navigateTo}
        hub={hub}
      />
    </RosterGate>
  );
}
