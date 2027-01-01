// Copyright (c) 2026 Reliant Labs

/**
 * Analytics, Events & metrics and Site insights across several apps, BLENDED
 * (dev-docs/design/group-console.md): each the one-app page's layout with
 * every shown app in it.
 *
 * Every panel is ONE read over the group (analyticsBlendModel.ts
 * groupObsScope: QueryScope.project_ids = the shown apps under a chosen
 * several, env ids = their environments in the page's scope), with the
 * one-app page's own panels, so a figure here means what it means on one
 * app's page. Where the one-app page lists rows (events, routes, audited
 * pages) the blended page lists them across apps, each tagged with its app:
 * product events by their environment, web vitals by their app's telemetry
 * namespace (still one read); the custom metrics and the site audits, which
 * no group read answers, by a read per app (useFanOut).
 *
 * A funnel follows one journey through one product, so a dashboard's funnels
 * are not combined across apps: a note says so, and each app's page keeps its
 * own.
 */

import { createContext, useContext, useMemo, type ReactNode } from "react";
import { useNavigate, useParams, useSearch } from "@tanstack/react-router";
import { Info } from "lucide-react";

import Card from "@/components/forge-ui/card";
import Link from "@/components/forge-ui/link";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import Tag from "@/components/forge-ui/tag";
import { useDashboard } from "@/hooks/dashboard-queries";
import { useMetricCatalog, useObservabilityOrg, usePanelQuery } from "@/hooks/observability-queries";
import { cn } from "@/lib/utils";
import type { MetricCatalogEntry } from "@/services/controlPlane/observability/metricsTypes";
import type { ObsScope, Panel } from "@/services/controlPlane/observability/types";
import { RANGE_LABELS, RANGE_PRESETS, type RangePreset } from "@/services/controlPlane/observability/window";

import { AppTag, BlendHeader, blendTagged, GroupLink, mergeTagged, useBlendScope, useFanOut, type BlendedApp, type BlendedPageProps, type BlendScope } from "../Console/blend";
import { ANALYTICS_TAB_LABELS, ANALYTICS_TABS, consolePath, SITE_INSIGHTS_VIEW_LABELS, SITE_INSIGHTS_VIEWS, type AnalyticsTab, type ConsolePage, type SiteInsightsView } from "../Console/paths";
import type { SeveralApp } from "../Console/severalProjects";
import { builtinPageRef } from "../Observability/Dashboards/dashboardModel";
import { PanelBody } from "../Observability/Dashboards/PanelBody";
import { Segmented, VariableSelect } from "../Observability/Dashboards/parts";
import { formatCount } from "../Observability/format";
import { ObsError } from "../Observability/ObsStates";
import { customMetrics } from "../Services/servicesModel";
import {
  appEventRows,
  appObsScope,
  appsByEnvId,
  BREAKDOWN_FIGURES,
  EVENTS_BY_ENV_LIMIT,
  EVENTS_BY_ENV_PANEL,
  figureText,
  groupObsScope,
  OBS_SCOPE_MAX,
  rangeOfSpec,
  splitDashboard,
  type GroupScopeStatus,
} from "./analyticsBlendModel";
import { ANALYTICS_DASHBOARD_KEY } from "./AnalyticsPage";
import { auditTargetOf, categoryScore, formatDelta, pageScore, scoreDelta, type AuditCategory, type AuditPage, type SiteAudit } from "./siteAuditModel";
import { MissingFilesNote, ScoreCell } from "./siteAuditParts";
import { RoutesTable, ScoreCard, VitalCard, hasSamples } from "./SpeedInsightsPage";
import { chartMetricOf, DEFAULT_DEVICE, DEFAULT_PERCENTILE, deviceOf, PERCENTILES, percentileOf, speedPanel, VITALS, vitalsRows, type Device, type Percentile, type VitalsRow } from "./speedInsightsModel";
import { useAuditSites, useSiteAudit } from "./useSiteAudit";
import { SITE_SPEED_DEFAULT_RANGE } from "./useSiteSpeedSummary";

// ── Shared ──────────────────────────────────────────────────────────────────

/** The one-app Events page's window for the product events. */
const EVENTS_RANGE: RangePreset = "7d";

const windowWords = (range: RangePreset) => RANGE_LABELS[range].toLowerCase();

/** The group's observability scope (analyticsBlendModel.ts groupObsScope), memoised. */
function useGroupScope(scope: BlendScope): { scope: ObsScope | null; status: GroupScopeStatus } {
  const org = useObservabilityOrg();
  const { shown, mode, loading } = scope;
  return useMemo(() => groupObsScope(org.orgId, { shown, mode, loading }), [org.orgId, shown, mode, loading]);
}

/** `?range=` when the URL names one, else the page's own default. */
function useRangeOr(fallback: RangePreset): RangePreset {
  const search = useSearch({ strict: false }) as { range?: unknown };
  return (RANGE_PRESETS as readonly unknown[]).includes(search.range) ? (search.range as RangePreset) : fallback;
}

function RangeSelect({ range, scope, id }: { range: RangePreset; scope: BlendScope; id: string }) {
  return <VariableSelect id={id} label="time" value={range} options={RANGE_PRESETS.map((preset) => ({ value: preset, label: RANGE_LABELS[preset] }))} onChange={(value) => scope.setRange(value as RangePreset)} />;
}

/** The app whose console the page's links stay in: the URL's, else the first shown. */
function useFocusedApp(scope: BlendScope): string | undefined {
  const params = useParams({ strict: false }) as { project?: string };
  return params.project ?? scope.shown[0]?.app ?? scope.all[0]?.app;
}

function Note({ children, testId }: { children: ReactNode; testId: string }) {
  return (
    <p className="flex items-center gap-2 text-meta text-ink-muted" data-testid={testId}>
      <Info className="size-3.5 shrink-0" aria-hidden="true" />
      <span className="min-w-0">{children}</span>
    </p>
  );
}

/** Why there is no group read: loading, nothing in scope, past the read's limits. */
function ScopeState({ status }: { status: GroupScopeStatus }) {
  if (status === "empty") {
    return (
      <p className="rounded-xl border border-dashed border-border px-4 py-5 text-ui text-ink-muted" data-testid="analytics-blend-empty">
        No shown app has an environment in scope, so there is no telemetry to read.
      </p>
    );
  }
  if (status === "limit") {
    return <Note testId="analytics-blend-limit">{`A telemetry read covers at most ${OBS_SCOPE_MAX} apps and ${OBS_SCOPE_MAX} environments. Narrow the apps or pick one environment.`}</Note>;
  }
  return (
    <div aria-busy="true" aria-label="Loading" data-testid="analytics-blend-loading">
      <SkeletonLoader variant="table-row" count={4} />
    </div>
  );
}

/** The page's tabs: the same page across the group (GroupLink), another tab. */
function Tabs<T extends string>({ label, tabs, labels, current, hrefOf, testId }: { label: string; tabs: readonly T[]; labels: Record<T, string>; current: T; hrefOf: (tab: T) => string; testId: string }) {
  return (
    <nav aria-label={label} className="-mt-1 flex gap-1 overflow-x-auto border-b border-border" data-testid={testId}>
      {tabs.map((tab) => (
        <GroupLink
          key={tab}
          href={hrefOf(tab)}
          aria-current={tab === current ? "page" : undefined}
          data-testid={`${testId}-${tab}`}
          className={cn(
            "no-color -mb-px inline-flex h-9 shrink-0 items-center border-b-2 px-3 text-ui transition-colors",
            tab === current ? "border-primary font-medium text-ink" : "border-transparent text-ink-muted hover:text-ink"
          )}
        >
          {labels[tab]}
        </GroupLink>
      ))}
    </nav>
  );
}

const SPAN: Record<number, string> = { 6: "md:col-span-3", 12: "md:col-span-6", 18: "md:col-span-9", 24: "md:col-span-12" };
const spanOf = (panel: Panel) => SPAN[panel.width ?? 24] ?? "md:col-span-12";

/** One panel, read once over the group, drawn as its dashboard draws it. */
function GroupPanel({ panel, scope, range, dashboardId }: { panel: Panel; scope: ObsScope; range: RangePreset; dashboardId: string }) {
  const query = usePanelQuery(scope, range, panel, [], [], { dashboardId });
  return (
    <div className={cn("min-w-0", spanOf(panel))} data-testid={`analytics-blend-panel-${panel.id}`}>
      <Card padding="none" className="h-full min-w-0 px-4 py-3">
        <h3 className="text-ui font-medium text-ink">{panel.title}</h3>
        <div className="mt-2 min-w-0">
          <PanelBody panel={panel} query={query} />
        </div>
      </Card>
    </div>
  );
}

function PanelGrid({ panels, scope, range, dashboardId, testId }: { panels: readonly Panel[]; scope: ObsScope; range: RangePreset; dashboardId: string; testId: string }) {
  if (panels.length === 0) return null;
  return (
    <div className="grid grid-cols-1 gap-4 md:grid-cols-12" data-testid={testId}>
      {panels.map((panel) => (
        <GroupPanel key={panel.id} panel={panel} scope={scope} range={range} dashboardId={dashboardId} />
      ))}
    </div>
  );
}

// ── Analytics ───────────────────────────────────────────────────────────────

/** Analytics across several apps: a built-in Product analytics dashboard (or Events) over the group. */
export function AnalyticsBlendedPage(props: BlendedPageProps) {
  const scope = useBlendScope(props);
  const tab: AnalyticsTab = props.page.kind === "analytics" ? (props.page.tab ?? "overview") : "overview";
  const focused = useFocusedApp(scope);
  return (
    <div className="min-w-0 space-y-4" data-testid="analytics-blended">
      <BlendHeader title="Analytics" scope={scope} />
      {focused && (
        <Tabs label="Analytics" tabs={ANALYTICS_TABS} labels={ANALYTICS_TAB_LABELS} current={tab} hrefOf={(next) => consolePath(focused, { kind: "analytics", tab: next })} testId="analytics-tabs" />
      )}
      {scope.shown.length === 0 ? null : tab === "events" ? (
        <EventsBody scope={scope} page={props.page} />
      ) : (
        <DashboardBlend key={tab} dashKey={ANALYTICS_DASHBOARD_KEY[tab]} scope={scope} />
      )}
    </div>
  );
}

/**
 * One built-in dashboard over the group: its spec is the standard built-in's
 * (every app's is the same spec; read for the first shown app), its figures
 * and charts each one group read, its headline figures again per app.
 */
function DashboardBlend({ dashKey, scope }: { dashKey: string; scope: BlendScope }) {
  const org = useObservabilityOrg();
  const specApp = scope.shown[0]?.app;
  const dashRef = useMemo(() => (specApp ? builtinPageRef(dashKey, specApp) : null), [dashKey, specApp]);
  const doc = useDashboard(org.orgId ?? null, dashRef);
  const group = useGroupScope(scope);
  const spec = doc.data?.spec;
  const split = useMemo(() => (spec ? splitDashboard(spec) : null), [spec]);
  const range = useRangeOr(rangeOfSpec(spec?.defaultRange));

  if (!group.scope) return <ScopeState status={group.status} />;
  if (doc.error && !doc.data) return <ObsError error={doc.error} subject="this dashboard" onRetry={() => void doc.refetch()} />;
  if (!spec || !split) return <ScopeState status="loading" />;
  const figures = split.headline.slice(0, BREAKDOWN_FIGURES);
  return (
    <>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="text-meta text-ink-muted" data-testid="analytics-blend-window">
          Every shown app together, {windowWords(range)}.
        </p>
        <RangeSelect range={range} scope={scope} id="analytics-blend-range" />
      </div>
      <PanelGrid panels={split.headline} scope={group.scope} range={range} dashboardId={dashKey} testId="analytics-blend-headline" />
      {/* With one app, a row per app would repeat the headline. */}
      {figures.length > 0 && blendTagged(scope) && <FigureBreakdown panels={figures} scope={scope} range={range} dashboardId={dashKey} />}
      {split.notCombined.length > 0 && (
        <Note testId="analytics-blend-not-combined">
          Not combined across apps: {split.notCombined.map((panel) => panel.title).join(", ")}. A funnel follows one journey through one product, so each app&apos;s page keeps its own.
        </Note>
      )}
      <PanelGrid panels={split.combined} scope={group.scope} range={range} dashboardId={dashKey} testId="analytics-blend-panels" />
    </>
  );
}

const TH = "h-9 px-3 text-left text-meta font-medium text-ink-muted whitespace-nowrap";
const TD = "h-11 px-3 text-ui tabular-nums whitespace-nowrap";

/** The headline figures again per app: one row per shown app, its own read of each. */
function FigureBreakdown({ panels, scope, range, dashboardId }: { panels: readonly Panel[]; scope: BlendScope; range: RangePreset; dashboardId: string }) {
  return (
    <section className="space-y-2" data-testid="analytics-blend-by-app">
      <h2 className="text-section text-ink">By app</h2>
      <div className="overflow-x-auto rounded-xl border border-border bg-surface">
        <table className="w-full border-collapse">
          <thead>
            <tr className="border-b border-border">
              <th className={TH}>App</th>
              {panels.map((panel) => (
                <th key={panel.id} className={`${TH} text-right`}>
                  {panel.title}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {scope.shown.map((app) => (
              <FigureRow key={app.key} app={app} panels={panels} range={range} dashboardId={dashboardId} />
            ))}
          </tbody>
        </table>
      </div>
    </section>
  );
}

function FigureRow({ app, panels, range, dashboardId }: { app: BlendedApp; panels: readonly Panel[]; range: RangePreset; dashboardId: string }) {
  const org = useObservabilityOrg();
  const scope = useMemo(() => appObsScope(org.orgId, app), [org.orgId, app]);
  return (
    <tr className="border-b border-border-subtle last:border-b-0" data-testid={`analytics-blend-app-${app.app}`}>
      <td className={TD}>
        <AppTag app={app} href={consolePath(app.app, { kind: "analytics" })} />
      </td>
      {panels.map((panel) => (
        <FigureCell key={panel.id} panel={panel} scope={scope} range={range} dashboardId={dashboardId} />
      ))}
    </tr>
  );
}

function FigureCell({ panel, scope, range, dashboardId }: { panel: Panel; scope: ObsScope | null; range: RangePreset; dashboardId: string }) {
  const query = usePanelQuery(scope, range, panel, [], [], { dashboardId });
  return <td className={`${TD} text-right`}>{query.isLoading ? <span className="text-ink-muted">…</span> : figureText(panel, query.data)}</td>;
}

// ── Events & metrics ────────────────────────────────────────────────────────

/** Events & metrics across several apps: every app's product events in one list, and their custom metrics. */
export function EventsBlendedPage(props: BlendedPageProps) {
  const scope = useBlendScope(props);
  return (
    <div className="min-w-0 space-y-4" data-testid="events-blended">
      <BlendHeader title="Events & metrics" scope={scope} />
      {scope.shown.length === 0 ? null : <EventsBody scope={scope} page={props.page} />}
    </div>
  );
}

function ago(ms: number): string {
  const minutes = Math.max(0, Math.round((Date.now() - ms) / 60_000));
  if (minutes < 60) return `${minutes}m ago`;
  const hours = Math.round(minutes / 60);
  return hours < 48 ? `${hours}h ago` : `${Math.round(hours / 24)}d ago`;
}

interface AppMetrics {
  metrics: readonly MetricCatalogEntry[];
  loading: boolean;
}

const NO_METRICS: readonly MetricCatalogEntry[] = [];

/** One app's custom metrics (ListMetrics over its environments in scope): a probe's read, memoised. */
function useAppMetrics(app: SeveralApp): AppMetrics {
  const org = useObservabilityOrg();
  const scope = useMemo(() => appObsScope(org.orgId, app as BlendedApp), [org.orgId, app]);
  const catalog = useMetricCatalog(scope, "24h");
  const metrics = useMemo(() => (catalog.data ? customMetrics(catalog.data.metrics) : NO_METRICS), [catalog.data]);
  return useMemo(() => ({ metrics, loading: catalog.isLoading }), [metrics, catalog.isLoading]);
}

/**
 * The product events over the group in ONE read, by environment, so each
 * row names its app; then every app's custom metrics, merged and tagged.
 */
function EventsBody({ scope, page }: { scope: BlendScope; page: ConsolePage }) {
  const group = useGroupScope(scope);
  const events = usePanelQuery(group.scope, EVENTS_RANGE, EVENTS_BY_ENV_PANEL, []);
  const byEnvId = useMemo(() => appsByEnvId(scope.shown), [scope.shown]);
  const rows = useMemo(() => appEventRows(events.data, byEnvId), [events.data, byEnvId]);
  const truncated = (events.data?.rows.length ?? 0) >= EVENTS_BY_ENV_LIMIT || !!events.data?.truncated;
  const metricsFan = useFanOut(scope.shown, useAppMetrics, { page });
  const metrics = useMemo(() => mergeTagged(scope.shown, metricsFan.results, (result) => result.metrics, (a, b) => a.name.localeCompare(b.name)), [scope.shown, metricsFan.results]);
  const metricsLoading = metricsFan.pending > 0 || [...metricsFan.results.values()].some((result) => result.loading);
  const tagged = blendTagged(scope);

  return (
    <>
      {metricsFan.probes}
      <section className="space-y-3" data-testid="events-list">
        <h2 className="text-section text-ink">
          Product events <span className="ml-2 text-meta font-normal text-ink-muted">sent with track(), {windowWords(EVENTS_RANGE)}, by app</span>
        </h2>
        {!group.scope ? (
          <ScopeState status={group.status} />
        ) : events.isLoading ? (
          <div className="h-32 animate-pulse rounded-xl border border-border bg-surface motion-reduce:animate-none" />
        ) : events.error && !events.data ? (
          <ObsError error={events.error} subject="these apps' product events" onRetry={() => void events.refetch()} />
        ) : rows.length === 0 ? (
          <p className="rounded-xl border border-dashed border-border px-4 py-5 text-ui text-ink-muted" data-testid="events-none">
            No product event in the {windowWords(EVENTS_RANGE)} in these apps. Call <code className="font-mono text-code">track(&quot;signup&quot;)</code> in an app and each event appears here
            as <code className="font-mono text-code">product.signup</code>, tagged with its app.
          </p>
        ) : (
          <div className="overflow-x-auto rounded-xl border border-border bg-surface">
            <table className="w-full border-collapse">
              <thead>
                <tr className="border-b border-border">
                  {tagged && <th className={TH}>App</th>}
                  <th className={TH}>Event</th>
                  <th className={`${TH} text-right`}>Events</th>
                  <th className={`${TH} text-right`} title="Distinct users of the app, added across its environments in scope">
                    Users
                  </th>
                  <th className={`${TH} text-right`}>Last seen</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((row) => (
                  <tr key={`${row.app.app}|${row.event}`} className="border-b border-border-subtle last:border-b-0" data-testid={`event-row-${row.app.app}-${row.event}`}>
                    {tagged && (
                      <td className={TD}>
                        <AppTag app={row.app} href={consolePath(row.app.app, { kind: "events" })} />
                      </td>
                    )}
                    <td className={`${TD} font-mono text-code text-ink`}>{row.event}</td>
                    <td className={`${TD} text-right`}>{row.events === null ? "—" : formatCount(row.events)}</td>
                    <td className={`${TD} text-right text-ink-muted`}>{row.users === null ? "—" : formatCount(row.users)}</td>
                    <td className={`${TD} text-right text-ink-muted`}>{row.lastSeen ? ago(row.lastSeen * 1000) : "—"}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        {truncated && <Note testId="events-truncated">{`Showing the busiest ${EVENTS_BY_ENV_LIMIT} events: quieter ones are on each app's page.`}</Note>}
      </section>

      <section className="space-y-3 pt-4" data-testid="metrics-list">
        <h2 className="text-section text-ink">
          Custom metrics <span className="ml-2 text-meta font-normal text-ink-muted">your services&apos; own OpenTelemetry metrics, last 24 hours, by app</span>
        </h2>
        {metrics.length === 0 ? (
          metricsLoading ? (
            <div className="h-32 animate-pulse rounded-xl border border-border bg-surface motion-reduce:animate-none" />
          ) : (
            <p className="rounded-xl border border-dashed border-border px-4 py-5 text-ui text-ink-muted">No custom metric yet in these apps. Forge&apos;s built-in request and runtime metrics are under More tools › Metrics.</p>
          )
        ) : (
          <div className="overflow-x-auto rounded-xl border border-border bg-surface">
            <table className="w-full border-collapse">
              <thead>
                <tr className="border-b border-border">
                  {tagged && <th className={TH}>App</th>}
                  <th className={TH}>Metric</th>
                  <th className={TH}>Kind</th>
                  <th className={TH}>Services</th>
                  <th className={TH}>About</th>
                </tr>
              </thead>
              <tbody>
                {metrics.map(({ app, item: m }) => (
                  <tr key={`${app.app}|${m.name}`} className="border-b border-border-subtle last:border-b-0" data-testid={`metric-row-${app.app}-${m.name}`}>
                    {tagged && (
                      <td className={TD}>
                        <AppTag app={app} />
                      </td>
                    )}
                    <td className={`${TD} font-mono text-code text-ink`}>{m.name}</td>
                    <td className={`${TD} text-ink-muted`}>
                      {m.kind}
                      {m.unit ? ` · ${m.unit}` : ""}
                    </td>
                    <td className={TD}>
                      <span className="flex gap-1">
                        {m.services.slice(0, 3).map((s) => (
                          <Tag key={s}>{s}</Tag>
                        ))}
                      </span>
                    </td>
                    <td className={`${TD} max-w-80 truncate text-ink-muted`} title={m.description}>
                      {m.description || (m.declared ? "Declared in the telemetry schema" : "")}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>
    </>
  );
}

// ── Site insights ───────────────────────────────────────────────────────────

/** The view a Site insights page shows; the legacy Speed insights kind is its Speed view. */
function siteViewOf(page: ConsolePage): SiteInsightsView {
  return page.kind === "site-insights" ? (page.view ?? "speed") : "speed";
}

/** Site insights across several apps: Speed over the group, or each app's site audit. */
export function SiteInsightsBlendedPage(props: BlendedPageProps) {
  const scope = useBlendScope(props);
  const view = siteViewOf(props.page);
  const focused = useFocusedApp(scope);
  return (
    <div className="min-w-0 space-y-4" data-testid="site-insights-blended">
      {view === "speed" ? <SpeedBlend scope={scope} /> : <BlendHeader title="Site insights" scope={scope} />}
      {focused && (
        <Tabs
          label="Site insights"
          tabs={SITE_INSIGHTS_VIEWS}
          labels={SITE_INSIGHTS_VIEW_LABELS}
          current={view}
          hrefOf={(next) => consolePath(focused, { kind: "site-insights", view: next })}
          testId="site-insights-tabs"
        />
      )}
      {scope.shown.length === 0 ? null : view === "speed" ? <SpeedBody scope={scope} /> : <AuditBlend key={view} category={view} scope={scope} page={props.page} />}
    </div>
  );
}

interface SpeedSearch {
  pct?: string;
  device?: string;
  metric?: string;
}

/** The Speed view's choices, from the URL as the one-app view keeps them. */
function useSpeedChoices() {
  const search = useSearch({ strict: false }) as SpeedSearch;
  const navigate = useNavigate();
  const set = (patch: Partial<Record<keyof SpeedSearch, string | undefined>>) =>
    void navigate({ to: ".", search: (prev: Record<string, unknown>) => ({ ...prev, ...patch }), replace: true } as never);
  return { pct: percentileOf(search.pct), device: deviceOf(search.device), metric: chartMetricOf(search.metric), set };
}

/** The Speed header: the page's title, facts and the device, percentile and window controls. */
function SpeedBlend({ scope }: { scope: BlendScope }) {
  const { pct, device, set } = useSpeedChoices();
  const range = useRangeOr(SITE_SPEED_DEFAULT_RANGE);
  return (
    <BlendHeader
      title="Site insights"
      scope={scope}
      controls={
        <>
          <Segmented<Device>
            label="Device"
            testId="speed-insights-device"
            value={device}
            options={[
              { value: "desktop", label: "Desktop" },
              { value: "mobile", label: "Mobile" },
            ]}
            onChange={(next) => set({ device: next === DEFAULT_DEVICE ? undefined : next })}
          />
          <Segmented<Percentile>
            label="Percentile"
            testId="speed-insights-percentile"
            value={pct}
            options={PERCENTILES.map((p) => ({ value: p, label: p.toUpperCase() }))}
            onChange={(next) => set({ pct: next === DEFAULT_PERCENTILE ? undefined : next })}
          />
          <RangeSelect range={range} scope={scope} id="speed-insights-range" />
        </>
      }
    />
  );
}

/** The Speed view over the group: one score and its vitals, then every app's routes, worst first, tagged. */
function SpeedBody({ scope }: { scope: BlendScope }) {
  const { pct, device, metric, set } = useSpeedChoices();
  const range = useRangeOr(SITE_SPEED_DEFAULT_RANGE);
  const group = useGroupScope(scope);
  const names = useMemo(() => scope.shown.map((app) => app.app), [scope.shown]);
  const appByName = useMemo(() => new Map(scope.shown.map((app) => [app.app, app])), [scope.shown]);
  const summaryPanel = useMemo(() => speedPanel("summary", device, pct, range, names), [device, pct, range, names]);
  const seriesPanel = useMemo(() => speedPanel("series", device, pct, range, names), [device, pct, range, names]);
  const routesPanel = useMemo(() => speedPanel("routes-by-app", device, pct, range, names), [device, pct, range, names]);
  const summaryQuery = usePanelQuery(group.scope, range, summaryPanel, []);
  const series = usePanelQuery(group.scope, range, seriesPanel, []);
  const routes = usePanelQuery(group.scope, range, routesPanel, []);
  const summary: VitalsRow | undefined = vitalsRows(summaryQuery.data)[0];
  const routeRows = useMemo(() => vitalsRows(routes.data).filter((row) => appByName.has(row.app ?? "")), [routes.data, appByName]);
  const words = windowWords(range);

  if (!group.scope) return <ScopeState status={group.status} />;
  if (summaryQuery.isLoading) return <div className="h-64 animate-pulse rounded-xl border border-border bg-surface motion-reduce:animate-none" aria-label="Loading site speed" />;
  if (summaryQuery.error && !summaryQuery.data) return <ObsError error={summaryQuery.error} subject="these apps' web vitals" onRetry={() => void summaryQuery.refetch()} />;
  if (!summary || !hasSamples(summary)) {
    return (
      <p className="rounded-xl border border-dashed border-border px-4 py-5 text-ui text-ink-muted" data-testid="speed-insights-empty">
        No {device} visit to these apps&apos; sites was measured in the {words}. A forge frontend measures its web vitals with its telemetry: deploy one and open it.
      </p>
    );
  }
  return (
    <>
      <ScoreCard
        summary={summary}
        device={device}
        pct={pct}
        metric={metric}
        windowWords={words}
        series={vitalsRows(series.data)}
        seriesLoading={series.isLoading}
        onMetric={(next) => set({ metric: next === "score" ? undefined : next })}
      />
      <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-5" data-testid="speed-insights-vitals">
        {VITALS.map((vital) => (
          <VitalCard key={vital} vital={vital} summary={summary} pct={pct} selected={metric === vital} onSelect={() => set({ metric: metric === vital ? undefined : vital })} />
        ))}
      </div>
      <RoutesTable
        rows={routeRows}
        pct={pct}
        loading={routes.isLoading}
        failed={!!routes.error && !routes.data}
        appTag={
          blendTagged(scope)
            ? (row) => {
                const app = appByName.get(row.app ?? "");
                return app ? <AppTag app={app} href={consolePath(app.app, { kind: "site-insights" })} /> : null;
              }
            : undefined
        }
      />
    </>
  );
}

/** One app's site audit: its first hosted static site in the page's environment (as its own page opens on). */
export interface AppAudit {
  /** "site" when there is a site to audit; else why not (auditTargetOf). */
  targetKind: "site" | "no-site" | "not-static" | "not-in-env";
  frontend: string;
  envName: string;
  sitesLoading: boolean;
  audit: SiteAudit | undefined;
  auditLoading: boolean;
  error: unknown;
}

/** Pages worst first (siteAuditModel pagesWorstFirst's order): the lowest score, then unscored, then by route. */
function worstFirst(a: AuditPage, b: AuditPage, category: AuditCategory): number {
  const sa = pageScore(a, category);
  const sb = pageScore(b, category);
  if (sa === null || sb === null) return sa === null ? (sb === null ? a.route.localeCompare(b.route) : 1) : -1;
  return sa - sb || a.route.localeCompare(b.route);
}

/** The page's environment, for every app's audit probe. */
const AuditEnv = createContext<string>("prod");

function useAppAudit(app: SeveralApp): AppAudit {
  const env = useContext(AuditEnv);
  const { sites, loading: sitesLoading } = useAuditSites(app.app);
  const target = auditTargetOf({ project: app.app, site: undefined, env, sites });
  const site = target.kind === "site" ? target : null;
  // A stable target for the read: its fields, not a new object per render.
  const frontend = site?.frontend ?? (target.kind === "not-in-env" ? target.frontend : "");
  const envId = site?.envId ?? "";
  const envName = site?.envName ?? "";
  const readTarget = useMemo(() => (envId && frontend ? { envId, frontend } : null), [envId, frontend]);
  const query = useSiteAudit(readTarget);
  const error = query.error && !query.data ? query.error : null;
  return useMemo(
    () => ({ targetKind: target.kind, frontend, envName, sitesLoading, audit: query.data, auditLoading: query.isLoading && !!readTarget, error }),
    [target.kind, frontend, envName, sitesLoading, query.data, query.isLoading, readTarget, error]
  );
}

/**
 * SEO or Accessibility over the group: each app's site with its score (one
 * line per app), then every audited page across apps, worst first, tagged;
 * a page's findings open on its app's own view.
 */
function AuditBlend({ category, scope, page }: { category: AuditCategory; scope: BlendScope; page: ConsolePage }) {
  const fan = useFanOut(scope.shown, useAppAudit, { page });
  const entries = scope.shown.flatMap((app) => {
    const result = fan.results.get(app.app);
    return result ? [{ app, result }] : [];
  });
  const withSite = entries.filter(({ result }) => result.targetKind === "site");
  const noSite = entries.filter(({ result }) => !result.sitesLoading && result.targetKind !== "site");
  const pages = useMemo(
    () =>
      mergeTagged(
        scope.shown,
        fan.results,
        (result) => result.audit?.pages ?? [],
        (a: AuditPage, b: AuditPage) => worstFirst(a, b, category)
      ),
    [scope.shown, fan.results, category]
  );
  const loading = fan.pending > 0 || entries.some(({ result }) => result.sitesLoading || result.auditLoading);
  const viewPage = (app: SeveralApp) => consolePath(app.app, { kind: "site-insights", view: category });
  const label = SITE_INSIGHTS_VIEW_LABELS[category];
  const tagged = blendTagged(scope);

  return (
    <>
      <AuditEnv.Provider value={scope.env}>{fan.probes}</AuditEnv.Provider>
      {noSite.length > 0 && (
        <Note testId="site-audit-no-site">
          No hosted static site to audit in {scope.env === "all" ? "these environments" : scope.env}: {noSite.map(({ app }) => app.name).join(", ")}.
        </Note>
      )}
      {withSite.length === 0 ? (
        loading ? (
          <div className="h-64 animate-pulse rounded-xl border border-border bg-surface motion-reduce:animate-none" aria-label="Loading the site audits" />
        ) : null
      ) : (
        <>
          <section className="space-y-2" data-testid="site-audit-sites">
            <h2 className="text-section text-ink">
              Sites <span className="ml-2 text-meta font-normal text-ink-muted">{label} score of each app&apos;s site, from its newest audit</span>
            </h2>
            <div className="overflow-x-auto rounded-xl border border-border bg-surface">
              <table className="w-full border-collapse">
                <thead>
                  <tr className="border-b border-border">
                    {tagged && <th className={TH}>App</th>}
                    <th className={TH}>Site</th>
                    <th className={`${TH} text-right`}>Score</th>
                    <th className={`${TH} text-right`}>Since last release</th>
                    <th className={TH}>Release</th>
                    <th className={TH} />
                  </tr>
                </thead>
                <tbody>
                  {withSite.map(({ app, result }) => {
                    const score = categoryScore(result.audit?.audit ?? null, category);
                    const delta = scoreDelta(score, categoryScore(result.audit?.previous ?? null, category));
                    return (
                      <tr key={app.key} className="border-b border-border-subtle last:border-b-0" data-testid={`site-audit-site-${app.app}`}>
                        {tagged && (
                          <td className={TD}>
                            <AppTag app={app} />
                          </td>
                        )}
                        <td className={`${TD} text-ink`}>
                          {result.frontend} <span className="text-meta text-ink-muted">{result.envName}</span>{" "}
                          <MissingFilesNote audit={result.audit} />
                        </td>
                        <td className={`${TD} text-right`}>
                          {result.auditLoading ? <span className="text-ink-muted">…</span> : result.error ? <span className="text-meta text-ink-muted">unread</span> : <ScoreCell score={score} />}
                        </td>
                        <td className={`${TD} text-right text-ink-muted`}>{delta === null ? "—" : formatDelta(delta)}</td>
                        <td className={`${TD} font-mono text-meta text-ink-muted`}>{result.audit?.audit?.release || (result.audit && !result.audit.audit ? "first audit pending" : "—")}</td>
                        <td className={`${TD} text-right`}>
                          <Link href={viewPage(app)} className="no-color text-meta text-primary-ink hover:underline">
                            Open audit →
                          </Link>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          </section>
          {pages.length > 0 && (
            <section className="space-y-2" data-testid="site-audit-pages">
              <h2 className="text-section text-ink">
                Pages <span className="ml-2 text-meta font-normal text-ink-muted">every audited page across apps, worst {label} score first</span>
              </h2>
              <div className="overflow-x-auto rounded-xl border border-border bg-surface">
                <table className="w-full border-collapse">
                  <thead>
                    <tr className="border-b border-border">
                      {tagged && <th className={TH}>App</th>}
                      <th className={TH}>Route</th>
                      <th className={`${TH} text-right`}>Score</th>
                      <th className={`${TH} text-right`}>Status</th>
                    </tr>
                  </thead>
                  <tbody>
                    {pages.map(({ app, item }) => (
                      <tr key={`${app.app}|${item.route}`} className="border-b border-border-subtle last:border-b-0" data-testid={`site-audit-page-${app.app}-${item.route}`}>
                        {tagged && (
                          <td className={TD}>
                            <AppTag app={app} href={viewPage(app)} />
                          </td>
                        )}
                        <td className={`${TD} max-w-0 truncate font-mono text-code text-ink`}>{item.route || "/"}</td>
                        <td className={`${TD} whitespace-nowrap text-right`}>
                          <MissingFilesNote audit={fan.results.get(app.app)?.audit} route={item.route || "/"} /> <ScoreCell score={pageScore(item, category)} />
                        </td>
                        <td className={`${TD} text-right text-ink-muted`}>{item.status || "—"}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </section>
          )}
        </>
      )}
    </>
  );
}
