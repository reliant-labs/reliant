// Copyright (c) 2026 Reliant Labs

/**
 * SERVICES (U6b round 3, prototype): everything the app runs, live —
 * /forge/p/:app/services and /forge/p/:app/services/:name.
 *
 *   list     one row per workload (Deployment, StatefulSet, CronJob, Job),
 *            the static site and the managed database: status, ready/desired,
 *            CPU and memory (each container's worst replica, summed), req/s,
 *            p95, error rate, and the release it runs.
 *   charts   `?view=charts` (ServiceCharts.tsx, U6e): each workload's
 *            charts. The view and the window are in the URL.
 *   detail   ServiceDetail.tsx: instances, charts, custom metrics, logs and
 *            traces, recent deploys. A database's row opens Data, the
 *            database's home (U6e); its old /services/<db> URL redirects there.
 *
 * Read from what the Overview already reads (ListWorkloads, GetServiceOverview,
 * GetStatus), so the two pages agree. The Overview keeps a compact strip of
 * the same rows and links here.
 */

import { useMemo, type ReactNode } from "react";
import { useNavigate, useParams, useSearch } from "@tanstack/react-router";

import Link from "@/components/forge-ui/link";
import Status from "@/components/forge-ui/status";
import Tabs from "@/components/forge-ui/tabs";
import Tag from "@/components/forge-ui/tag";
import { RANGE_LABELS, RANGE_PRESETS, type RangePreset } from "@/services/controlPlane/observability/window";
import { cn } from "@/lib/utils";

import { useForgeConsole } from "../Console/consoleContext";
import { Header, NothingDeployed, Page } from "../Console/consolePageFrame";
import { ENV_ALL } from "../Console/envScope";
import { PAGE_SUBTITLES } from "../Console/consoleCrumbs";
import { formatBytes, formatCores, formatDuration, formatPercent, formatRate } from "../Observability/format";
import { ObsAsOf, ObsError } from "../Observability/ObsStates";
import { VariableSelect } from "../Observability/Dashboards/parts";
import { shortVersion } from "../Releases/releaseModel";
import { OVERVIEW_RANGE } from "../Workloads/workloadModel";
import { ServiceCharts } from "./ServiceCharts";
import { ServiceDetail } from "./ServiceDetail";
import { jobFailurePhrase } from "../Workloads/plainHealth";
import { RunWhen } from "../Workloads/workloadParts";
import { runOfRow, type ServicesRow } from "./servicesModel";
import { useServicesData, type ServicesSearch } from "./useServicesData";
import { OneAppLinks } from "../Console/blend/oneApp";
import { useSeveralApps, type SeveralApp } from "../Console/severalProjects";
import { AppTag, BlendHeader, blendTagged, mergeTagged, useBlendScope, useFanOut } from "../Console/blend";
import { consolePath, withSearch } from "../Console/paths";
import { useAppLiveState } from "../LiveState/useAppLiveState";

export function ServicesPage() {
  const several = useSeveralApps();
  // Across several apps, blended: a service opens in its app alone (Console/blend/oneApp.tsx).
  if (several)
    return (
      <OneAppLinks>
        <ServicesAcrossProjects apps={several.apps} mode={several.mode} />
      </OneAppLinks>
    );
  return <ProjectServicesPage />;
}

/** The list's two views (U6e): the table, and every workload's charts. */
const SERVICES_VIEWS = [
  { id: "table", label: "Table" },
  { id: "charts", label: "Charts" },
];

function ProjectServicesPage() {
  const { forgeProject, href } = useForgeConsole();
  const search = useSearch({ strict: false }) as ServicesSearch;
  const navigate = useNavigate();
  const range = search.range ?? OVERVIEW_RANGE;
  const charts = search.view === "charts";
  const data = useServicesData(range);
  // The view and the window are the URL's, replaced in place: how the page looks, not a step Back retraces.
  const setSearch = (patch: Partial<ServicesSearch>) =>
    void navigate({ to: ".", search: (prev: Record<string, unknown>) => ({ ...prev, ...patch }), replace: true } as never);
  const { env, envs, envsLoading, listed, red, rows } = data;
  const all = env === ENV_ALL;
  if (!envsLoading && envs.length === 0) {
    return (
      <Page testId="console-services">
        <Header title="Services" subtitle={PAGE_SUBTITLES.services} />
        <NothingDeployed what="Services" about="Services lists every service, worker, job, site and database the app runs, with its status, instances, CPU, memory and requests." />
      </Page>
    );
  }
  const loading = envsLoading || listed.isLoading;
  const attention = rows.filter((row) => row.tone === "danger" || row.tone === "warning").length;
  return (
    <Page testId="console-services">
      <Header
        title="Services"
        subtitle={PAGE_SUBTITLES.services}
        meta={
          loading ? undefined : (
            <>
              <span data-testid="services-counts">
                {rows.length} running in {all ? "all environments" : env}
              </span>
              {attention > 0 && <Status tone="warning" label={`${attention} need${attention === 1 ? "s" : ""} attention`} />}
              {listed.data && <ObsAsOf updatedAt={listed.dataUpdatedAt} />}
            </>
          )
        }
      />
      <div className="flex flex-wrap items-center justify-between gap-3">
        <Tabs variant="pills" ariaLabel="Services view" tabs={SERVICES_VIEWS} activeTab={charts ? "charts" : "table"} onChange={(id) => setSearch({ view: id === "charts" ? "charts" : undefined })} />
        <VariableSelect
          id="services-range"
          label="time"
          value={range}
          options={RANGE_PRESETS.map((preset) => ({ value: preset, label: RANGE_LABELS[preset] }))}
          onChange={(value) => setSearch({ range: value === OVERVIEW_RANGE ? undefined : (value as RangePreset) })}
        />
      </div>
      {listed.error && !listed.data ? (
        <ObsError error={listed.error} subject={forgeProject} onRetry={() => void listed.refetch()} retrying={listed.isFetching} />
      ) : charts ? (
        <ServiceCharts live={data} loading={loading} range={range} />
      ) : (
        <ServicesTable
          rows={rows}
          loading={loading}
          redLoading={red.isLoading}
          showEnv={all}
          // A database's page is Data (U6e): its tables, status and backups.
          hrefOf={(row) => (row.type === "database" ? href({ kind: "data" }, { env: row.envName }) : href({ kind: "service", name: row.name }, all ? {} : { env: row.envName }))}
          releaseHref={(version) => href({ kind: "release", version })}
        />
      )}
      <p className="text-meta text-ink-muted">
        CPU and memory are each container&apos;s busiest instance, added up over the containers. Requests, p95 and errors are over the last {range}. A worker shows as a
        Deployment that serves no requests: the kind is Kubernetes&apos;, as the platform reports it.
      </p>
    </Page>
  );
}

const TH = "h-[var(--table-head-h,2.25rem)] px-3 text-left text-meta font-medium text-ink-muted whitespace-nowrap";
const TD = "h-[52px] px-3 align-middle text-ui tabular-nums whitespace-nowrap";

export function ServicesTable({
  rows,
  loading,
  redLoading,
  showEnv,
  hrefOf,
  releaseHref,
}: {
  rows: ServicesRow[];
  loading: boolean;
  redLoading: boolean;
  showEnv: boolean;
  hrefOf: (row: ServicesRow) => string;
  releaseHref: (version: string) => string;
}) {
  if (loading && rows.length === 0) {
    return <div className="h-48 animate-pulse rounded-xl border border-border bg-surface motion-reduce:animate-none" aria-label="Loading services" />;
  }
  if (rows.length === 0) {
    return <p className="rounded-xl border border-dashed border-border px-4 py-6 text-ui text-ink-muted">Nothing has reported in this scope yet. Workloads appear once Reliant sees their pods.</p>;
  }
  return (
    <div className="overflow-x-auto rounded-xl border border-border bg-surface" data-testid="services-table">
      <table className="w-full min-w-[60rem] border-collapse">
        <ServicesHead />
        <tbody>
          {rows.map((row) => (
            <ServiceRow key={row.key} row={row} redLoading={redLoading} showEnv={showEnv} href={hrefOf(row)} releaseHref={releaseHref} />
          ))}
        </tbody>
      </table>
    </div>
  );
}

/** The table's head; `app`: an App column first (several apps, blended). */
export function ServicesHead({ app = false }: { app?: boolean }) {
  return (
        <thead>
          <tr className="border-b border-border">
            {app && <th className={TH}>App</th>}
            <th className={TH}>Name</th>
            <th className={TH}>Status</th>
            <th className={cn(TH, "text-right")}>Ready</th>
            <th className={cn(TH, "text-right")} title="Each container's busiest instance, added up over the containers">
              CPU
            </th>
            <th className={cn(TH, "text-right")} title="Working set: each container's busiest instance, added up over the containers">
              Memory
            </th>
            <th className={cn(TH, "text-right")}>Req/s</th>
            <th className={cn(TH, "text-right")}>p95</th>
            <th className={cn(TH, "text-right")}>Errors</th>
            <th className={TH}>Release</th>
          </tr>
        </thead>
  );
}

/** Under a Job or CronJob's status: why its latest run failed, else when it ran. Nothing for anything else. */
function RunNote({ row }: { row: ServicesRow }) {
  const run = runOfRow(row);
  if (!run) return null;
  return (
    <span className={cn("block truncate text-meta", run.result === "failed" ? "text-danger-ink" : "text-ink-muted")} data-testid="services-run-note">
      {run.result === "failed" ? jobFailurePhrase(run.reason) : <RunWhen run={run} />}
    </span>
  );
}

/** One row of the Services table; `lead`: a first cell (the app's tag, on a page across several apps). */
export function ServiceRow({
  row,
  redLoading,
  showEnv,
  href,
  releaseHref,
  lead,
  testId,
}: {
  row: ServicesRow;
  redLoading: boolean;
  showEnv: boolean;
  href: string;
  releaseHref: (version: string) => string;
  lead?: ReactNode;
  testId?: string;
}) {
  const dash = <span className="text-ink-muted">—</span>;
  const figure = (value: ReactNode, pending: boolean) => (pending ? <span className="inline-block h-3 w-10 animate-pulse rounded bg-ink/5" /> : value);
  const health = row.type === "workload" ? row.health : undefined;
  return (
              <tr className="border-b border-border-subtle last:border-b-0 hover:bg-ink/5" data-testid={testId ?? `services-row-${row.name}`} data-type={row.type}>
                {lead !== undefined && <td className={TD}>{lead}</td>}
                <td className={cn(TD, "max-w-0 min-w-56")}>
                  <div className="flex min-w-0 items-center gap-2">
                    <Link href={href} className="no-color truncate font-medium text-ink hover:underline">
                      {row.name}
                    </Link>
                    <span className="shrink-0 text-meta text-ink-muted">{row.kindLabel}</span>
                    {showEnv && <Tag>{row.envName}</Tag>}
                  </div>
                  {row.type === "site" && row.url && (
                    <a href={row.url} target="_blank" rel="noreferrer" className="block truncate text-meta text-ink-muted hover:underline">
                      {row.url.replace(/^https?:\/\//, "")}
                    </a>
                  )}
                  {row.type === "workload" && row.workload.restartsInWindow > 0 && (
                    <span className="block truncate text-meta text-ink-muted" title={row.workload.healthReason || undefined}>
                      {row.workload.restartsInWindow} restarts in the window
                    </span>
                  )}
                </td>
                <td className={TD}>
                  {/* The live state's note for a status nobody reports yet (the managed database). */}
                  {"statusNote" in row && typeof row.statusNote === "string" ? <span className="text-ink-muted">{row.statusNote}</span> : <Status tone={row.tone} label={row.status} />}
                  <RunNote row={row} />
                </td>
                <td className={cn(TD, "text-right", row.type === "workload" && row.short && "text-warning-ink")}>{row.type === "workload" ? row.ready : dash}</td>
                <td className={cn(TD, "text-right")} title={row.type === "workload" ? perContainer(row, "cpu") : undefined}>
                  {row.type === "workload" && row.cpu !== null ? formatCores(row.cpu) : dash}
                  {row.type === "workload" && row.containers.length > 1 && <span className="block text-meta text-ink-muted">{row.containers.length} containers</span>}
                </td>
                <td className={cn(TD, "text-right")} title={row.type === "workload" ? perContainer(row, "memory") : undefined}>
                  {row.type === "workload" && row.memory !== null ? formatBytes(row.memory) : dash}
                </td>
                <td className={cn(TD, "text-right")}>{row.type === "workload" ? figure(health ? formatRate(health.requestRate) : dash, redLoading) : dash}</td>
                <td className={cn(TD, "text-right")}>{row.type === "workload" ? figure(health ? formatDuration(health.p95Ms) : dash, redLoading) : dash}</td>
                <td className={cn(TD, "text-right", health && health.errorRate >= 0.05 && "text-warning-ink")}>
                  {row.type === "workload" ? figure(health ? formatPercent(health.errorRate) : dash, redLoading) : dash}
                </td>
                <td className={TD}>
                  {row.release ? (
                    <Link href={releaseHref(row.release)} className="no-color text-ink-muted hover:text-ink hover:underline" title={row.release}>
                      {shortVersion(row.release)}
                    </Link>
                  ) : (
                    dash
                  )}
                </td>
              </tr>
  );
}

function perContainer(row: Extract<ServicesRow, { type: "workload" }>, what: "cpu" | "memory"): string {
  const parts = row.containers.map((c) => `${c.container}: ${c[what] === null ? "—" : what === "cpu" ? formatCores(c[what]!) : formatBytes(c[what]!)}`);
  return `Per container (busiest instance): ${parts.join(" · ")}`;
}

/** /services/:name. */
export function ServicePage() {
  const { name = "" } = useParams({ strict: false }) as { name?: string };
  const search = useSearch({ strict: false }) as ServicesSearch;
  return <ServiceDetail key={name} name={name} search={search} />;
}

// ── Several apps, blended (dev-docs/design/group-console.md) ────────────────

const TONE_RANK: Partial<Record<ServicesRow["tone"], number>> = { danger: 0, warning: 1 };

/** The rows needing attention first (danger, then warning); the rest keep their apps' order. */
export function attentionFirst(a: ServicesRow, b: ServicesRow): number {
  return (TONE_RANK[a.tone] ?? 2) - (TONE_RANK[b.tone] ?? 2);
}

interface AppServices {
  rows: ServicesRow[];
  loading: boolean;
  redLoading: boolean;
  /** The app reports no environment at all. */
  empty: boolean;
}

/** One app's Services rows in `env` over `range`: its live state (useAppLiveState), as the one-app table reads it. */
function useAppServices(app: string, env: string, range: RangePreset): AppServices {
  const live = useAppLiveState(app, env, range);
  const loading = live.envsLoading || (live.listed.isLoading && !live.listed.data);
  const redLoading = live.red.isLoading;
  const empty = !live.envsLoading && live.envs.length === 0;
  return useMemo(() => ({ rows: live.rows, loading, redLoading, empty }), [live.rows, loading, redLoading, empty]);
}

/**
 * Services across the shell's apps, blended: one table of every shown app's
 * rows in the chosen environment (strict: an app without it is named in the
 * notes), each tagged with its app, the rows needing attention first, over
 * the shared window (`?range=`), narrowed by `?only=`.
 */
export function ServicesAcrossProjects({ apps, mode }: { apps: readonly SeveralApp[]; mode: "many" | "all" }) {
  const scope = useBlendScope({ apps, mode });
  const { env, range } = scope;
  const all = env === ENV_ALL;
  const useOne = (app: SeveralApp) => useAppServices(app.app, env, range);
  const fan = useFanOut(scope.shown, useOne, { page: { kind: "services" } });
  const rows = mergeTagged(scope.shown, fan.results, (result) => result.rows, attentionFirst);
  const attention = rows.filter(({ item }) => item.tone === "danger" || item.tone === "warning").length;
  const loading = scope.loading || (fan.pending > 0 && rows.length === 0);
  const silent = scope.shown.filter((candidate) => {
    const result = fan.results.get(candidate.app);
    return result !== undefined && !result.loading && result.rows.length === 0;
  });
  const redLoading = [...fan.results.values()].some((result) => result.redLoading);
  const tagged = blendTagged(scope);
  return (
    <Page testId="console-services">
      {fan.probes}
      <BlendHeader
        title="Services"
        scope={scope}
        meta={
          loading ? undefined : (
            <>
              <span className="text-ui text-ink-muted" data-testid="services-counts">
                {rows.length} running
              </span>
              {attention > 0 && <Status tone="warning" label={`${attention} need${attention === 1 ? "s" : ""} attention`} />}
            </>
          )
        }
        controls={
          <VariableSelect
            id="services-range"
            label="time"
            value={range}
            options={RANGE_PRESETS.map((preset) => ({ value: preset, label: RANGE_LABELS[preset] }))}
            onChange={(value) => scope.setRange(value as RangePreset)}
          />
        }
      />
      {loading ? (
        <div className="h-48 animate-pulse rounded-xl border border-border bg-surface motion-reduce:animate-none" aria-label="Loading services" />
      ) : scope.shown.length === 0 ? (
        <p className="rounded-xl border border-dashed border-border px-4 py-6 text-ui text-ink-muted" data-testid="services-none-shown">
          None of these apps runs anything {all ? "yet" : `in ${env}`}.
        </p>
      ) : rows.length === 0 ? (
        <p className="rounded-xl border border-dashed border-border px-4 py-6 text-ui text-ink-muted">Nothing has reported in this scope yet. Workloads appear once Reliant sees their pods.</p>
      ) : (
        <div className="overflow-x-auto rounded-xl border border-border bg-surface" data-testid="services-table" data-mode="several">
          <table className={cn("w-full border-collapse", tagged ? "min-w-[64rem]" : "min-w-[60rem]")}>
            <ServicesHead app={tagged} />
            <tbody>
              {rows.map(({ app, item: row }) => (
                <ServiceRow
                  key={`${app.key}/${row.key}`}
                  row={row}
                  redLoading={redLoading}
                  showEnv={all}
                  lead={tagged ? <AppTag app={app} href={consolePath(app.app, { kind: "services" })} /> : undefined}
                  testId={`services-row-${app.app}-${row.name}`}
                  href={withSearch(consolePath(app.app, row.type === "database" ? { kind: "data" } : { kind: "service", name: row.name }), { env: row.envName })}
                  releaseHref={(version) => consolePath(app.app, { kind: "release", version })}
                />
              ))}
            </tbody>
          </table>
        </div>
      )}
      {silent.length > 0 && (
        <p className="text-meta text-ink-muted" data-testid="services-silent">
          Nothing reported {all ? "" : `in ${env} `}in the window: {silent.map((candidate) => candidate.name).join(", ")}
        </p>
      )}
      <p className="text-meta text-ink-muted">
        CPU and memory are each container&apos;s busiest instance, added up over the containers. Requests, p95 and errors are over the last {range}.
      </p>
    </Page>
  );
}
