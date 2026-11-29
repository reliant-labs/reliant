// Copyright (c) 2026 Reliant Labs

/**
 * Analytics, Events & metrics and Site insights across several projects: the
 * console's aggregate pages for `analytics`, `events`, `site-insights` and
 * its legacy name `speed-insights` (Console/aggregate/registry.ts).
 *
 * Every figure is an ObservabilityService.QueryPanel read over ClickHouse,
 * with the single-project pages' own panels (the control plane's built-in
 * Product analytics dashboards, EventsMetricsPage's EVENTS_PANEL,
 * speedInsightsModel's summary panel), so a figure here means what it means
 * on one project's page, in the same environment (each project's prod, as the
 * console's default scope reads it):
 *
 *   combined     ONE read over every project in scope: QueryScope.project_ids
 *                (a chosen several) or unset (every project), narrowed to the
 *                union of their prod environments (ProjectsOverview
 *                useOverviewRedScope). The server computes it: distinct users
 *                are distinct across the projects, a percentile is over every
 *                sample.
 *   per project  ClickHouse rows carry no project, so a project's own figure
 *                is a read of its own (QueryScope.project_id), made only for
 *                the rows near the viewport.
 *
 * A panel that is one journey through one product, a funnel, is not combined
 * (landing page → sign-up across projects is a different question), nor is a
 * project's "needs attention": each stays on its project's page, which a hint
 * says. So do the custom metrics, and a site's routes and SEO and
 * accessibility audits.
 */

import { createContext, useContext, useMemo, type ReactNode } from "react";
import { Info } from "lucide-react";

import Card from "@/components/forge-ui/card";
import Link from "@/components/forge-ui/link";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import { useApps } from "@/hooks/apps-queries";
import { useDashboard } from "@/hooks/dashboard-queries";
import { useObservabilityOrg, usePanelQuery } from "@/hooks/observability-queries";
import { latestPathname } from "@/lib/chatRoute";
import { cn } from "@/lib/utils";
import type { ObsScope, Panel } from "@/services/controlPlane/observability/types";
import { RANGE_LABELS, type RangePreset } from "@/services/controlPlane/observability/window";

import { AggregatePage, ProjectBreakdown, type AggregateTotal, type BreakdownColumn, type ProjectAccess } from "../Console/aggregate/AggregatePage";
import { DrillDownHint } from "../Console/aggregate/DrillDownHint";
import type { AggregatePageProps } from "../Console/aggregate/registry";
import { ANALYTICS_TAB_LABELS, ANALYTICS_TABS, consolePageOf, consolePath, type AnalyticsTab, type ConsolePage } from "../Console/paths";
import { healthEnvOf, useOverviewRedScope, useOverviewRedScopeState } from "../Console/ProjectsOverview";
import type { SeveralApp } from "../Console/severalProjects";
import { builtinPageRef } from "../Observability/Dashboards/dashboardModel";
import { PanelBody } from "../Observability/Dashboards/PanelBody";
import { useNearViewport } from "../Observability/Dashboards/useNearViewport";
import { formatCount } from "../Observability/format";
import { ObsError } from "../Observability/ObsStates";
import { ANALYTICS_DASHBOARD_KEY } from "./AnalyticsPage";
import { BREAKDOWN_FIGURES, eventRows, eventsSummary, figureText, rangeOfSpec, splitDashboard } from "./analyticsAggregateModel";
import { EVENTS_PANEL } from "./EventsMetricsPage";
import { DEFAULT_DEVICE, DEFAULT_PERCENTILE, formatVital, realExperienceScore, speedPanel, VITAL_INFO, VITALS, vitalsRows } from "./speedInsightsModel";
import { SITE_SPEED_DEFAULT_RANGE, useSiteSpeedSummary } from "./useSiteSpeedSummary";

/** EventsMetricsPage's window for the product events. */
const EVENTS_RANGE: RangePreset = "7d";

const windowWords = (range: RangePreset) => RANGE_LABELS[range].toLowerCase();

// ── Scopes ──────────────────────────────────────────────────────────────────

/**
 * One project's observability scope, as its own page reads it by default: its
 * prod environment (else its first). Null until the org and its environments
 * are known, and for a project that is not deployed.
 */
function useProjectScope(project: SeveralApp): ObsScope | null {
  const { apps } = useApps();
  const org = useObservabilityOrg();
  const env = healthEnvOf(apps.find((summary) => summary.name === project.app));
  return useMemo(
    () => (org.orgId && project.deployed && env ? { orgId: org.orgId, projectId: project.app, envIds: [env.id], filters: [] } : null),
    [org.orgId, project.deployed, project.app, env]
  );
}

/** Use the same prod-or-first mapping for row eligibility and its reads. */
function useProjectAccess() {
  const { apps } = useApps();
  const org = useObservabilityOrg();
  return (project: SeveralApp): ProjectAccess =>
    org.orgId && project.deployed && healthEnvOf(apps.find((summary) => summary.name === project.app)) ? "ok" : "no-data";
}

/** The deployed projects' forge names, sorted: the namespaces a several-project speed panel reads. */
function deployedProjects(apps: readonly SeveralApp[]): string[] {
  return [...new Set(apps.filter((app) => app.deployed).map((app) => app.app))].sort();
}

// ── Shared parts ────────────────────────────────────────────────────────────

const SPAN: Record<number, string> = { 6: "md:col-span-3", 12: "md:col-span-6", 18: "md:col-span-9", 24: "md:col-span-12" };

/** A panel's grid span out of 24, as its dashboard lays it out; whole rows for anything else. */
const spanOf = (panel: Panel) => SPAN[panel.width ?? 24] ?? "md:col-span-12";

/** One panel, read once over every project in scope, drawn as its dashboard draws it. */
function CombinedPanel({ panel, scope, range, dashboardId }: { panel: Panel; scope: ObsScope; range: RangePreset; dashboardId?: string }) {
  const [ref, near] = useNearViewport();
  const query = usePanelQuery(scope, range, panel, [], [], { enabled: near, dashboardId });
  return (
    <div ref={ref} className={cn("min-w-0", spanOf(panel))} data-testid={`analytics-aggregate-panel-${panel.id}`}>
      <Card padding="none" className="h-full min-w-0 px-4 py-3">
        <h3 className="text-ui font-medium text-ink">{panel.title}</h3>
        <div className="mt-2 min-w-0">
          <PanelBody panel={panel} query={query} />
        </div>
      </Card>
    </div>
  );
}

function PanelGrid({ panels, scope, range, dashboardId, testId }: { panels: readonly Panel[]; scope: ObsScope; range: RangePreset; dashboardId?: string; testId: string }) {
  if (panels.length === 0) return null;
  return (
    <div className="grid grid-cols-1 gap-4 md:grid-cols-12" data-testid={testId}>
      {panels.map((panel) => (
        <CombinedPanel key={panel.id} panel={panel} scope={scope} range={range} dashboardId={dashboardId} />
      ))}
    </div>
  );
}

function Note({ children, testId }: { children: ReactNode; testId: string }) {
  return (
    <p className="flex items-center gap-2 text-meta text-ink-muted" data-testid={testId}>
      <Info className="size-3.5 shrink-0" aria-hidden="true" />
      <span className="min-w-0">{children}</span>
    </p>
  );
}

/** Nothing in scope is deployed: no environment holds telemetry to read. */
function NothingDeployed() {
  return (
    <p className="rounded-xl border border-dashed border-border px-4 py-5 text-ui text-ink-muted" data-testid="analytics-aggregate-undeployed">
      None of these projects is deployed yet, so there is no telemetry to read across them.
    </p>
  );
}

function ScopeUnavailable({ status }: { status: "loading" | "empty" | "limit" | "ready" }) {
  if (status === "empty") return <NothingDeployed />;
  if (status === "limit") {
    return (
      <Note testId="analytics-aggregate-scope-limit">
        A telemetry read supports at most 50 deployed projects and 50 environments. Narrow the project selection to read telemetry across them.
      </Note>
    );
  }
  return (
    <div aria-busy="true" aria-label="Loading" data-testid="analytics-aggregate-scope-loading">
      <SkeletonLoader variant="table-row" count={4} />
    </div>
  );
}

// ── Analytics ───────────────────────────────────────────────────────────────

/** The Analytics tabs, kept on the shell's several (the URL's `projects` rides along with every console link). */
function AnalyticsTabs({ current, apps }: { current: AnalyticsTab; apps: readonly SeveralApp[] }) {
  const focused = consolePageOf(latestPathname())?.project ?? apps[0]?.app;
  if (!focused) return null;
  return (
    <nav aria-label="Analytics" className="flex gap-1 overflow-x-auto border-b border-border" data-testid="analytics-aggregate-tabs">
      {ANALYTICS_TABS.map((tab) => (
        <Link
          key={tab}
          href={consolePath(focused, { kind: "analytics", tab })}
          aria-current={tab === current ? "page" : undefined}
          data-testid={`analytics-aggregate-tab-${tab}`}
          className={cn(
            "no-color -mb-px inline-flex h-9 shrink-0 items-center border-b-2 px-3 text-ui transition-colors",
            tab === current ? "border-primary font-medium text-ink" : "border-transparent text-ink-muted hover:text-ink"
          )}
        >
          {ANALYTICS_TAB_LABELS[tab]}
        </Link>
      ))}
    </nav>
  );
}

/** The aggregate Analytics page: a built-in Product analytics dashboard (or Events) over every project in scope. */
export function AnalyticsAggregatePage({ page, apps, mode }: AggregatePageProps) {
  const tab: AnalyticsTab = page.kind === "analytics" ? (page.tab ?? "overview") : "overview";
  const events = tab === "events";
  const eventsTotals = useEventsTotals(apps, mode, events);
  return (
    <AggregatePage
      title="Analytics"
      mode={mode}
      count={apps.length}
      coverage={events ? `in each project's prod environment, ${windowWords(EVENTS_RANGE)}` : "in each project's prod environment"}
      totals={events ? eventsTotals : undefined}
      hint={<DrillDownHint purpose={events ? "see its custom metrics" : "see its funnels"} projects={apps} page={page} />}
      testId="analytics-aggregate"
    >
      <AnalyticsTabs current={tab} apps={apps} />
      {events ? <EventsBody apps={apps} mode={mode} page={page} /> : <DashboardBody key={tab} dashKey={ANALYTICS_DASHBOARD_KEY[tab]} apps={apps} mode={mode} page={page} />}
    </AggregatePage>
  );
}

interface FigureContextValue {
  panels: readonly Panel[];
  range: RangePreset;
  dashboardId: string;
}

const FigureContext = createContext<FigureContextValue>({ panels: [], range: "7d", dashboardId: "" });

/** A project's headline figures, each its own read, made once the row is near the viewport. */
function FigureCells({ project }: { project: SeveralApp }) {
  const { panels, range, dashboardId } = useContext(FigureContext);
  const scope = useProjectScope(project);
  const [ref, near] = useNearViewport();
  return (
    <>
      {panels.map((panel, index) => (
        <FigureCell key={panel.id} cellRef={index === 0 ? ref : undefined} panel={panel} scope={scope} range={range} dashboardId={dashboardId} enabled={near} project={project.app} />
      ))}
    </>
  );
}

function FigureCell({
  panel,
  scope,
  range,
  dashboardId,
  enabled,
  project,
  cellRef,
}: {
  panel: Panel;
  scope: ObsScope | null;
  range: RangePreset;
  dashboardId: string;
  enabled: boolean;
  project: string;
  cellRef?: (element: Element | null) => void;
}) {
  const query = usePanelQuery(scope, range, panel, [], [], { enabled, dashboardId });
  return (
    <span ref={cellRef} className="text-right tabular-nums" data-testid={`analytics-aggregate-figure-${project}-${panel.id}`}>
      {query.isLoading ? <span className="text-ink-muted">…</span> : figureText(panel, query.data)}
    </span>
  );
}

/**
 * One built-in dashboard over every project in scope: its spec is the
 * standard built-in's (read for the first deployed project; every project's
 * built-in is the same spec), its figures and charts each one combined read,
 * and its headline figures again per project.
 */
function DashboardBody({ dashKey, apps, mode, page }: { dashKey: string; apps: readonly SeveralApp[]; mode: "many" | "all"; page: ConsolePage }) {
  const accessOfDeployed = useProjectAccess();
  const org = useObservabilityOrg();
  const specProject = deployedProjects(apps)[0] ?? apps[0]?.app;
  const dashRef = useMemo(() => (specProject ? builtinPageRef(dashKey, specProject) : null), [dashKey, specProject]);
  const doc = useDashboard(org.orgId ?? null, dashRef);
  const { scope, status } = useOverviewRedScopeState(apps, mode);
  const spec = doc.data?.spec;
  const split = useMemo(() => (spec ? splitDashboard(spec) : null), [spec]);
  const range = rangeOfSpec(spec?.defaultRange);
  const figures = useMemo<FigureContextValue>(() => ({ panels: split?.headline.slice(0, BREAKDOWN_FIGURES) ?? [], range, dashboardId: dashKey }), [split, range, dashKey]);
  const columns = useMemo<BreakdownColumn[]>(() => figures.panels.map((panel) => ({ header: panel.title, align: "end" })), [figures.panels]);

  if (!scope) return <ScopeUnavailable status={status} />;
  if (doc.error && !doc.data) return <ObsError error={doc.error} subject="this dashboard" onRetry={() => void doc.refetch()} />;
  if (!spec || !split) {
    return (
      <div aria-busy="true" aria-label="Loading" data-testid="analytics-aggregate-loading">
        <SkeletonLoader variant="table-row" count={4} />
      </div>
    );
  }
  return (
    <>
      <p className="text-meta text-ink-muted" data-testid="analytics-aggregate-window">
        Combined over every project in scope, {windowWords(range)}.
      </p>
      <PanelGrid panels={split.headline} scope={scope} range={range} dashboardId={dashKey} testId="analytics-aggregate-headline" />
      {figures.panels.length > 0 && (
        <FigureContext.Provider value={figures}>
          <ProjectBreakdown
            projects={apps}
            page={page}
            columns={columns}
            Cells={FigureCells}
            accessOf={accessOfDeployed}
            rowTestId={(project) => `analytics-aggregate-row-${project.key}`}
          />
        </FigureContext.Provider>
      )}
      {split.notCombined.length > 0 && (
        <Note testId="analytics-aggregate-not-combined">
          Not combined across projects: {split.notCombined.map((panel) => panel.title).join(", ")}. A funnel follows one journey through one product, so each project
          keeps its own.
        </Note>
      )}
      <PanelGrid panels={split.combined} scope={scope} range={range} dashboardId={dashKey} testId="analytics-aggregate-panels" />
    </>
  );
}

// ── Events & metrics ────────────────────────────────────────────────────────

/** The combined events read's totals strip: kinds and events over every project in scope. */
function useEventsTotals(apps: readonly SeveralApp[], mode: "many" | "all", enabled: boolean): readonly AggregateTotal[] | undefined {
  const scope = useOverviewRedScope(apps, mode);
  const events = usePanelQuery(enabled ? scope : null, EVENTS_RANGE, EVENTS_PANEL, []);
  return useMemo(() => {
    if (!events.data) return undefined;
    const summary = eventsSummary(events.data);
    return [
      { label: "Product events", value: `${summary.floor ? "≥ " : ""}${formatCount(summary.events)}` },
      { label: "Event kinds", value: formatCount(summary.kinds) },
    ];
  }, [events.data]);
}

/** A project's events, one read of the same panel, once its row is near the viewport. */
function EventsCells({ project }: { project: SeveralApp }) {
  const scope = useProjectScope(project);
  const [ref, near] = useNearViewport();
  const events = usePanelQuery(scope, EVENTS_RANGE, EVENTS_PANEL, [], [], { enabled: near });
  const summary = eventsSummary(events.data);
  const pending = events.isLoading || !events.data;
  return (
    <>
      <span ref={ref} className="text-right tabular-nums" data-testid={`events-aggregate-count-${project.app}`}>
        {pending ? "—" : `${summary.floor ? "≥ " : ""}${formatCount(summary.events)}`}
      </span>
      <span className="text-right tabular-nums">{pending ? "—" : formatCount(summary.kinds)}</span>
      <span className="min-w-0 truncate font-mono text-code text-ink-muted">{summary.top ?? "—"}</span>
    </>
  );
}

const EVENT_COLUMNS: readonly BreakdownColumn[] = [
  { header: "Product events", align: "end" },
  { header: "Event kinds", align: "end" },
  { header: "Busiest event", track: "minmax(0,1.6fr)" },
];

const TH = "h-9 px-3 text-left text-meta font-medium text-ink-muted whitespace-nowrap";
const TD = "h-11 px-3 text-ui tabular-nums whitespace-nowrap";

/** The product events over every project in scope (one read), then each project's. */
function EventsBody({ apps, mode, page }: { apps: readonly SeveralApp[]; mode: "many" | "all"; page: ConsolePage }) {
  const accessOfDeployed = useProjectAccess();
  const { scope, status } = useOverviewRedScopeState(apps, mode);
  const events = usePanelQuery(scope, EVENTS_RANGE, EVENTS_PANEL, []);
  const rows = useMemo(() => eventRows(events.data), [events.data]);
  if (!scope) return <ScopeUnavailable status={status} />;
  return (
    <>
      <section className="space-y-3" data-testid="events-aggregate-list">
        <h2 className="text-section text-ink">
          Product events <span className="ml-2 text-meta font-normal text-ink-muted">sent with track(), every project in scope combined</span>
        </h2>
        {events.isLoading ? (
          <div className="h-32 animate-pulse rounded-xl border border-border bg-surface motion-reduce:animate-none" />
        ) : events.error && !events.data ? (
          <ObsError error={events.error} subject="these projects' product events" onRetry={() => void events.refetch()} />
        ) : rows.length === 0 ? (
          <p className="rounded-xl border border-dashed border-border px-4 py-5 text-ui text-ink-muted" data-testid="events-aggregate-none">
            No product event in {windowWords(EVENTS_RANGE)} across these projects.
          </p>
        ) : (
          <div className="overflow-x-auto rounded-xl border border-border bg-surface">
            <table className="w-full border-collapse">
              <thead>
                <tr className="border-b border-border">
                  <th className={TH}>Event</th>
                  <th className={`${TH} text-right`}>Events</th>
                  <th className={`${TH} text-right`} title="Distinct users across every project in scope">
                    Users
                  </th>
                </tr>
              </thead>
              <tbody>
                {rows.map((row) => (
                  <tr key={row.event} className="border-b border-border-subtle last:border-b-0" data-testid={`events-aggregate-event-${row.event}`}>
                    <td className={`${TD} font-mono text-code text-ink`}>{row.event}</td>
                    <td className={`${TD} text-right`}>{row.events === null ? "—" : formatCount(row.events)}</td>
                    <td className={`${TD} text-right text-ink-muted`}>{row.users === null ? "—" : formatCount(row.users)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>
      <ProjectBreakdown projects={apps} page={page} columns={EVENT_COLUMNS} Cells={EventsCells} accessOf={accessOfDeployed} rowTestId={(project) => `events-aggregate-row-${project.key}`} />
    </>
  );
}

/** The aggregate Events & metrics page: the product events across every project in scope. */
export function EventsAggregatePage({ page, apps, mode }: AggregatePageProps) {
  const totals = useEventsTotals(apps, mode, true);
  return (
    <AggregatePage
      title="Events & metrics"
      mode={mode}
      count={apps.length}
      coverage={`in each project's prod environment, ${windowWords(EVENTS_RANGE)}`}
      totals={totals}
      hint={<DrillDownHint purpose="see its custom metrics" projects={apps} page={page} />}
      testId="events-aggregate"
    >
      <EventsBody apps={apps} mode={mode} page={page} />
    </AggregatePage>
  );
}

// ── Site insights ───────────────────────────────────────────────────────────

const SPEED_COLUMNS: readonly BreakdownColumn[] = [
  { header: "Score", align: "end" },
  ...(["lcp", "inp", "cls"] as const).map((vital): BreakdownColumn => ({ header: VITAL_INFO[vital].short, align: "end" })),
  { header: "Page loads", align: "end" },
];

/** A project's speed: the Speed view's own summary (useSiteSpeedSummary), once its row is near the viewport. */
function SpeedCells({ project }: { project: SeveralApp }) {
  const scope = useProjectScope(project);
  const [ref, near] = useNearViewport();
  const speed = useSiteSpeedSummary({ project: project.app, envId: scope?.envIds[0], services: [], enabled: near && !!scope });
  const vitals = speed.summary?.vitals;
  return (
    <>
      <span ref={ref} className="text-right font-medium tabular-nums" data-testid={`speed-aggregate-score-${project.app}`}>
        {speed.score ?? "—"}
      </span>
      {(["lcp", "inp", "cls"] as const).map((vital) => (
        <span key={vital} className="text-right tabular-nums">
          {vitals ? formatVital(vital, vitals[vital].value) : "—"}
        </span>
      ))}
      <span className="text-right tabular-nums text-ink-muted">{speed.summary ? formatCount(speed.views) : "—"}</span>
    </>
  );
}

/** The drill-down a speed row opens: the Speed view, the legacy page's own successor. */
const SPEED_PAGE: ConsolePage = { kind: "site-insights", view: "speed" };

/** The aggregate Site insights page: speed over every project in scope, then each project's. */
export function SiteInsightsAggregatePage({ page, apps, mode }: AggregatePageProps) {
  const accessOfDeployed = useProjectAccess();
  const range = SITE_SPEED_DEFAULT_RANGE;
  const { scope, status } = useOverviewRedScopeState(apps, mode);
  const projects = useMemo(() => scope?.projectIds ?? deployedProjects(apps), [scope, apps]);
  const panel = useMemo(() => speedPanel("summary", DEFAULT_DEVICE, DEFAULT_PERCENTILE, range, projects), [range, projects]);
  const summary = usePanelQuery(scope, range, panel, []);
  const row = vitalsRows(summary.data)[0];
  const totals = useMemo<AggregateTotal[] | undefined>(() => {
    if (!row) return undefined;
    const score = realExperienceScore(row.vitals);
    return [
      { label: "Real Experience Score", value: score === null ? "—" : String(score) },
      ...VITALS.map((vital) => ({ label: VITAL_INFO[vital].short, value: formatVital(vital, row.vitals[vital].value) })),
      { label: "Page loads", value: formatCount(row.views) },
    ];
  }, [row]);
  // The legacy kind's rows open its successor, Site insights › Speed.
  const rowPage = page.kind === "speed-insights" ? SPEED_PAGE : page;
  const audits = page.kind === "site-insights" && page.view !== undefined && page.view !== "speed";
  return (
    <AggregatePage
      title="Site insights"
      mode={mode}
      count={apps.length}
      coverage={`desktop at P75, in each project's prod environment, ${windowWords(range)}`}
      totals={totals}
      hint={<DrillDownHint purpose="see each page's speed, pick a site, and read its SEO and accessibility audits" projects={apps} page={rowPage} />}
      testId="site-insights-aggregate"
    >
      {audits && <Note testId="site-insights-aggregate-audits">SEO and accessibility are audits of one site: across several projects, this page shows their speed.</Note>}
      {!scope ? (
        <ScopeUnavailable status={status} />
      ) : summary.error && !summary.data ? (
        <ObsError error={summary.error} subject="these projects' web vitals" onRetry={() => void summary.refetch()} />
      ) : null}
      <ProjectBreakdown projects={apps} page={rowPage} columns={SPEED_COLUMNS} Cells={SpeedCells} accessOf={accessOfDeployed} rowTestId={(project) => `speed-aggregate-row-${project.key}`} />
    </AggregatePage>
  );
}
