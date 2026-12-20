// Copyright (c) 2026 Reliant Labs

/**
 * RELEASES › DELIVERY — the project's DORA figures over time, and the path
 * each change took to every environment.
 *
 *   controls      the window (30 days, 90 days, a year), the bucket (day,
 *                 week) and what one series is (an environment, a workload).
 *   trend         four charts, one per DORA figure (GetDeliveryTrend), one
 *                 series per environment or workload; each heading carries
 *                 the server's definition on hover.
 *   table         one row per series from its whole-window total: the
 *                 per-environment or per-workload figures.
 *   value stream  the changes of the releases cut in the window
 *                 (ListDeliveryChanges), newest release first, each with the
 *                 environments it reached and how it went there; a row opens
 *                 its whole timeline. A page at a time.
 *
 * The scope is the console's: the top-bar environment, or every environment
 * of the project. What fails a deployment is each environment's own DORA
 * policy (forge's delivery_policy.dora; a rollback within 24 hours without
 * one): the tab sends no failure window of its own, so it counts exactly as
 * the Releases tab's strip does. Every figure is the server's; this file only
 * lays them out (deliveryModel.ts).
 */

import { useMemo, useState } from "react";
import { ChevronDown, ChevronRight, GitCommitHorizontal, GitPullRequest, Tag as TagIcon } from "lucide-react";

import DataTable, { type DataTableColumn } from "@/components/forge-ui/data_table";
import Link from "@/components/forge-ui/link";
import Status, { type StatusTone } from "@/components/forge-ui/status";
import Tag from "@/components/forge-ui/tag";
import { isDeliveryReadUnsupported, useDeliveryChanges, useDeliveryTrend, useObservabilityOrg } from "@/hooks/observability-queries";
import { cn } from "@/lib/utils";
import type { DeliveryChange, DeliveryScope, DeliveryTrend } from "@/services/controlPlane/observability/deliveryTypes";

import { ENV_ALL } from "../Console/envScope";
import ConsoleSection from "../Console/parts/ConsoleSection";
import { Segmented } from "../Observability/Dashboards/parts";
import { UPlotChart } from "../Observability/charts/UPlotChart";
import { formatPerDay, formatSpan } from "../Observability/deliveryScope";
import { formatPercent } from "../Observability/format";
import { ObsLoadingRows } from "../Observability/ObsStates";
import {
  DELIVERY_FAILURE_HOURS,
  DELIVERY_GROUPING_LABELS,
  DELIVERY_GROUPINGS,
  DELIVERY_METRIC_LABELS,
  DELIVERY_RANGE_LABELS,
  DELIVERY_RANGES,
  changeEnvSteps,
  changeHref,
  changeRef,
  changeTimeline,
  deliveryCharts,
  deliveryQueryOf,
  deliveryRows,
  longestWait,
  mixedDefinitions,
  orderedSeries,
  type ChangeEnvStep,
  type DeliveryChart,
  type DeliveryMetric,
  type DeliveryRow,
  type DeliverySearch,
} from "./deliveryModel";
import { Ago, BUTTON_SECONDARY, Chain, INK_BUTTON, INK_LINK, Note } from "./releaseParts";
import type { ReleaseEnv } from "./releaseModel";

export interface DeliveryTabProps {
  project: string;
  /** The top-bar scope: an environment name or "all". */
  env: string;
  envs: ReleaseEnv[];
  search: DeliverySearch;
  onSearch: (next: Partial<DeliverySearch>) => void;
  releaseHref: (version: string, search?: Record<string, unknown>) => string;
}

export function DeliveryTab({ project, env, envs, search, onSearch, releaseHref }: DeliveryTabProps) {
  const org = useObservabilityOrg();
  const query = deliveryQueryOf(search);
  const scopedEnv = envs.find((candidate) => candidate.name === env) ?? null;
  const scope = useMemo<DeliveryScope | null>(
    () => (org.orgId ? { orgId: org.orgId, projectId: project, envIds: env === ENV_ALL || !scopedEnv ? [] : [scopedEnv.id] } : null),
    [org.orgId, project, env, scopedEnv]
  );
  const where = env === ENV_ALL || !scopedEnv ? "every environment" : env;
  const window = DELIVERY_RANGE_LABELS[query.range];

  return (
    <div className="space-y-4" data-testid="delivery" role="tabpanel" aria-label="Delivery">
      <div className="flex flex-wrap items-center gap-2" data-testid="delivery-controls">
        <Segmented
          label="Last"
          value={query.range}
          options={DELIVERY_RANGES.map((range) => ({ value: range, label: DELIVERY_RANGE_LABELS[range] }))}
          onChange={(range) => onSearch({ range: range === "30d" ? undefined : range, bucket: undefined })}
          testId="delivery-range"
        />
        <Segmented
          label="Per"
          value={query.bucket}
          options={[
            { value: "day", label: "Day" },
            { value: "week", label: "Week" },
          ]}
          onChange={(bucket) => onSearch({ bucket })}
          testId="delivery-bucket"
        />
        <Segmented
          label="By"
          value={query.groupBy}
          options={DELIVERY_GROUPINGS.map((by) => ({ value: by, label: DELIVERY_GROUPING_LABELS[by] }))}
          onChange={(by) => onSearch({ by: by === "environment" ? undefined : by })}
          testId="delivery-by"
        />
        <span className="text-meta text-ink-muted">
          {project} in {where}; a failed change is what each environment&apos;s DORA policy counts (a rollback within 24 hours by default).
        </span>
      </div>

      <DeliveryTrendSections scope={scope} loading={org.isLoading} query={query} envOrder={envs.map((candidate) => candidate.name)} window={window} />

      <ValueStream scope={scope} loading={org.isLoading} days={query.days} window={window} releaseHref={releaseHref} />
    </div>
  );
}

// ── Trend ───────────────────────────────────────────────────────────────────

const METRIC_HINT: Record<DeliveryMetric, string> = {
  deployments: "per bucket",
  "lead-time": "median, commit to promotion",
  "change-failure": "share of deployments",
  restore: "median, failure to the promotion that replaced it",
};

const METRIC_EMPTY: Record<DeliveryMetric, string> = {
  deployments: "No deployment in this window.",
  "lead-time": "No deployment in this window recorded its commit time.",
  "change-failure": "No deployment in this window, so no failure rate.",
  restore: "No failed deployment in this window has been replaced.",
};

function definitionOf(trend: DeliveryTrend, metric: DeliveryMetric): string {
  const d = trend.definitions;
  switch (metric) {
    case "deployments":
      return d.deploymentFrequency;
    case "lead-time":
      return d.leadTime;
    case "change-failure":
      return d.changeFailureRate;
    case "restore":
      return d.timeToRestore;
  }
}

function DeliveryTrendSections({
  scope,
  loading,
  query,
  envOrder,
  window,
}: {
  scope: DeliveryScope | null;
  loading: boolean;
  query: ReturnType<typeof deliveryQueryOf>;
  envOrder: string[];
  window: string;
}) {
  const trend = useDeliveryTrend(scope, { days: query.days, bucket: query.bucket, groupBy: query.groupBy, failureHours: DELIVERY_FAILURE_HOURS });
  const series = useMemo(() => (trend.data ? orderedSeries(trend.data, envOrder) : []), [trend.data, envOrder]);
  const charts = useMemo(() => (trend.data ? deliveryCharts(trend.data, series) : []), [trend.data, series]);
  const rows = useMemo(() => (trend.data ? deliveryRows(trend.data, series) : []), [trend.data, series]);

  if (trend.error) {
    if (isDeliveryReadUnsupported(trend.error)) {
      return (
        <Note testId="delivery-trend-unsupported">
          This control plane does not chart delivery over time yet. The figures for the last 30 days are on the Releases tab&apos;s strip.
        </Note>
      );
    }
    return (
      <Note tone="warning" testId="delivery-trend-error">
        The delivery trend could not be read: {(trend.error as Error).message || "the control plane did not answer"}.{" "}
        <button type="button" className={INK_BUTTON} onClick={() => void trend.refetch()}>
          {trend.isFetching ? "Retrying…" : "Try again"}
        </button>
      </Note>
    );
  }

  const data = trend.data;
  const pending = loading || trend.isLoading || !data;
  const bucketSeconds = query.bucket === "week" ? 7 * 86_400 : 86_400;
  const grouping = DELIVERY_GROUPING_LABELS[query.groupBy].toLowerCase();

  return (
    <>
      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2" data-testid="delivery-trend" data-state={pending ? "loading" : "ready"}>
        {pending
          ? Object.entries(DELIVERY_METRIC_LABELS).map(([metric, label]) => (
              <ConsoleSection key={metric} title={label} meta={METRIC_HINT[metric as DeliveryMetric]} testId={`delivery-chart-${metric}`}>
                <ObsLoadingRows rows={4} testId={`delivery-chart-${metric}-loading`} />
              </ConsoleSection>
            ))
          : charts.map((chart) => (
              <TrendChart key={chart.metric} chart={chart} definition={definitionOf(data, chart.metric)} bucketSeconds={bucketSeconds} window={window} />
            ))}
      </div>

      <ConsoleSection
        title={`By ${grouping}`}
        meta={`last ${window}`}
        flush
        testId="delivery-table"
      >
        <DataTable<DeliveryRow>
          flush
          stacked
          columns={rowColumns(query.groupBy === "workload" ? "Workload" : "Environment")}
          data={pending ? [] : rows}
          loading={pending}
          getRowKey={(row) => row.key}
          getRowProps={(row) => ({ "data-testid": `delivery-row-${row.label}` })}
          emptyMessage={query.groupBy === "workload" ? "No workload was deployed in this window." : "No environment in scope."}
        />
        {data && (
          <div className="space-y-1 border-t border-border-subtle px-4 py-3 text-meta text-ink-muted" data-testid="delivery-table-notes">
            {data.truncated && <p>More workloads deployed than one view holds: these are the busiest by deployments.</p>}
            {mixedDefinitions(series) && (
              <p data-testid="delivery-mixed-definitions">
                The environments declare different DORA policies, so their change failure rates are not counted alike: hover a rate for its own definition.
              </p>
            )}
            {data.definitions.changeFailureRate && <p data-testid="delivery-failure-definition">Failed change: {data.definitions.changeFailureRate}</p>}
            {query.groupBy === "workload" && data.definitions.workloads && <p data-testid="delivery-workloads-definition">{data.definitions.workloads}</p>}
          </div>
        )}
      </ConsoleSection>
    </>
  );
}

function TrendChart({ chart, definition, bucketSeconds, window }: { chart: DeliveryChart; definition: string; bucketSeconds: number; window: string }) {
  const label = DELIVERY_METRIC_LABELS[chart.metric];
  const format =
    chart.metric === "deployments" ? undefined : chart.metric === "change-failure" ? (value: number) => formatPercent(value) : (value: number) => formatSpan(value);
  return (
    <ConsoleSection
      title={<span title={definition}>{label}</span>}
      meta={METRIC_HINT[chart.metric]}
      testId={`delivery-chart-${chart.metric}`}
    >
      {chart.hasData ? (
        <UPlotChart
          height={180}
          timestamps={chart.timestamps}
          series={chart.series}
          unit={chart.metric === "deployments" ? "count" : undefined}
          format={format}
          bars={chart.metric === "deployments"}
          // Every figure is read against zero (a 0% failure rate sits on the axis, not mid-chart): deployments stack, the rest fill.
          area={chart.metric === "deployments" ? "stacked" : "fill"}
          calendar={{ timezone: "UTC", bucketSeconds }}
          syncKey="delivery-trend"
          label={`${label} over the last ${window}`}
        />
      ) : (
        <p className="flex h-[180px] items-center justify-center text-sm text-ink-muted" data-testid={`delivery-chart-${chart.metric}-empty`}>
          {METRIC_EMPTY[chart.metric]}
        </p>
      )}
    </ConsoleSection>
  );
}

function rowColumns(name: string): DataTableColumn<DeliveryRow>[] {
  return [
    { key: "label", header: name, render: (_, row) => <span className="font-medium text-ink">{row.label}</span> },
    {
      key: "deployments",
      header: "Deployments",
      numeric: true,
      render: (_, row) => (
        <span title={formatPerDay(row.perDay)}>
          {row.deployments}
          <span className="ml-1.5 text-ink-muted">{formatPerDay(row.perDay)}</span>
        </span>
      ),
    },
    {
      key: "leadTime",
      header: "Lead time",
      numeric: true,
      render: (_, row) => (
        <span title={row.leadTimeUnknown ? `${row.leadTimeUnknown} deployment${row.leadTimeUnknown === 1 ? "" : "s"} recorded no commit time` : undefined}>
          {formatSpan(row.leadTimeMedianMs)}
          {row.leadTimeUnknown > 0 && <span className="ml-1.5 text-ink-muted">{row.leadTimeMeasured} measured</span>}
        </span>
      ),
    },
    {
      key: "changeFailure",
      header: "Change failure",
      numeric: true,
      render: (_, row) => (
        <span title={row.failureDefinition}>
          {row.changeFailureRate === null ? "—" : formatPercent(row.changeFailureRate)}
          {row.deployments > 0 && (
            <span className="ml-1.5 text-ink-muted">
              {row.failedChanges} of {row.deployments}
            </span>
          )}
        </span>
      ),
    },
    { key: "restore", header: "Time to restore", numeric: true, render: (_, row) => formatSpan(row.timeToRestoreMedianMs) },
    {
      key: "notCounted",
      header: "Not counted",
      numeric: true,
      render: (_, row) => {
        const bits = [row.rollbacks && `${row.rollbacks} rollback${row.rollbacks === 1 ? "" : "s"}`, row.reapplies && `${row.reapplies} re-apply`].filter(Boolean);
        return <span className="text-ink-muted">{bits.length ? bits.join(", ") : "—"}</span>;
      },
    },
  ];
}

// ── Value stream ────────────────────────────────────────────────────────────

function ValueStream({
  scope,
  loading,
  days,
  window,
  releaseHref,
}: {
  scope: DeliveryScope | null;
  loading: boolean;
  days: number;
  window: string;
  releaseHref: DeliveryTabProps["releaseHref"];
}) {
  const changes = useDeliveryChanges(scope, days, DELIVERY_FAILURE_HOURS);
  const pages = changes.data?.pages ?? [];
  const list = pages.flatMap((page) => page.changes);
  const definition = pages[0]?.definition ?? "";
  const failureDefinitions = pages[0]?.failureDefinitions ?? {};
  // Name each environment's policy only when they differ: one shared definition is already under the table.
  const policies = new Set(Object.values(failureDefinitions));
  const pending = loading || changes.isLoading;

  let body;
  if (changes.error && !list.length) {
    body = isDeliveryReadUnsupported(changes.error) ? (
      <p className="text-sm text-ink-muted" data-testid="delivery-changes-unsupported">
        This control plane does not list the changes behind each release yet.
      </p>
    ) : (
      <p className="text-sm text-ink-muted" data-testid="delivery-changes-error">
        The changes could not be read: {(changes.error as Error).message || "the control plane did not answer"}.{" "}
        <button type="button" className={INK_BUTTON} onClick={() => void changes.refetch()}>
          Try again
        </button>
      </p>
    );
  } else if (pending) {
    body = <ObsLoadingRows rows={5} testId="delivery-changes-loading" />;
  } else if (!list.length) {
    body = (
      <p className="text-sm text-ink-muted" data-testid="delivery-changes-empty">
        No release was cut in the last {window}.
      </p>
    );
  } else {
    body = (
      <>
        <ul className="divide-y divide-border-subtle" data-testid="delivery-changes-list">
          {list.map((change) => (
            <ChangeRow key={change.id} change={change} releaseHref={releaseHref} failureDefinitions={failureDefinitions} />
          ))}
        </ul>
        {changes.hasNextPage && (
          <div className="pt-3">
            <button type="button" className={BUTTON_SECONDARY} onClick={() => void changes.fetchNextPage()} disabled={changes.isFetchingNextPage} data-testid="delivery-changes-more">
              {changes.isFetchingNextPage ? "Loading…" : "Show more changes"}
            </button>
          </div>
        )}
      </>
    );
  }

  return (
    <ConsoleSection title="Value stream" meta={`changes in the releases cut in the last ${window}`} testId="delivery-changes">
      {body}
      {definition && (
        <p className="mt-3 border-t border-border-subtle pt-3 text-meta text-ink-muted" data-testid="delivery-changes-definition">
          {definition}
        </p>
      )}
      {policies.size > 1 && (
        <dl className="mt-2 space-y-1 text-meta text-ink-muted" data-testid="delivery-changes-policies">
          {Object.entries(failureDefinitions).map(([envId, text]) => (
            <div key={envId}>
              <dt className="inline font-medium text-ink">{list.flatMap((c) => c.stages).find((stage) => stage.envId === envId)?.envName || envId}: </dt>
              <dd className="inline">{text}</dd>
            </div>
          ))}
        </dl>
      )}
    </ConsoleSection>
  );
}

/** A step is red only when the change failed there by the environment's policy; a pass is green; anything else is neutral. */
function stepTone(step: ChangeEnvStep): StatusTone {
  if (step.failed) return "danger";
  return step.outcome === "verified" ? "success" : "neutral";
}

function stepWords(step: ChangeEnvStep): string {
  const what = { verified: "verified", promoted: "promoted, not verified", regressed: "regressed", rolled_back: "rolled back", alert_fired: "an alert fired" }[step.outcome];
  const signal = step.outcome === "regressed" || step.outcome === "rolled_back" || step.outcome === "alert_fired";
  return signal && !step.failed ? `${what}, not a failure by its DORA policy` : what;
}

function ChangeRow({
  change,
  releaseHref,
  failureDefinitions,
}: {
  change: DeliveryChange;
  releaseHref: DeliveryTabProps["releaseHref"];
  failureDefinitions: Record<string, string>;
}) {
  const [open, setOpen] = useState(false);
  const href = changeHref(change);
  const ref = changeRef(change);
  const steps = changeEnvSteps(change);
  const wait = longestWait(change);
  const detailId = `delivery-change-${change.id}`;
  const Icon = change.kind === "pull_request" ? GitPullRequest : change.kind === "release" ? TagIcon : GitCommitHorizontal;
  return (
    <li className="py-2.5" data-testid="delivery-change" data-failed={change.failed || undefined}>
      <div className="flex flex-wrap items-start gap-x-4 gap-y-2">
        <button
          type="button"
          aria-expanded={open}
          aria-controls={detailId}
          onClick={() => setOpen((was) => !was)}
          className="mt-0.5 inline-flex h-5 w-5 shrink-0 items-center justify-center rounded text-ink-muted hover:bg-ink/5 hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          aria-label={open ? "Hide the timeline" : "Show the timeline"}
          data-testid="delivery-change-toggle"
        >
          {open ? <ChevronDown className="h-3.5 w-3.5" aria-hidden="true" /> : <ChevronRight className="h-3.5 w-3.5" aria-hidden="true" />}
        </button>
        <div className="min-w-0 flex-1 basis-72">
          <div className="flex min-w-0 items-center gap-2 text-sm">
            <Icon className="h-3.5 w-3.5 shrink-0 text-ink-muted" aria-hidden="true" />
            {ref &&
              (href ? (
                <Link href={href} target="_blank" rel="noreferrer" className={cn(INK_LINK, "shrink-0 font-mono text-code")}>
                  {ref}
                </Link>
              ) : (
                <span className="shrink-0 font-mono text-code text-ink-muted">{ref}</span>
              ))}
            <span className="min-w-0 truncate text-ink" title={change.title}>
              {change.title || "A release with no recorded commit"}
            </span>
            {change.failed && <Tag tone="danger">failed</Tag>}
          </div>
          <div className="mt-0.5 flex flex-wrap items-center gap-x-1.5 text-meta text-ink-muted">
            {change.author && <span>{change.author}</span>}
            {change.author && change.releaseVersion && <span aria-hidden="true">·</span>}
            {change.releaseVersion && (
              <span>
                in{" "}
                <Link href={releaseHref(change.releaseVersion)} className={INK_LINK}>
                  {change.releaseVersion}
                </Link>
              </span>
            )}
            {wait && (
              <>
                <span aria-hidden="true">·</span>
                <span data-testid="delivery-change-wait">
                  waited longest before {wait.before.charAt(0).toLowerCase() + wait.before.slice(1)} ({formatSpan(wait.ms)})
                </span>
              </>
            )}
          </div>
        </div>
        <ol className="flex flex-wrap items-center gap-1.5" aria-label="Where it went" data-testid="delivery-change-steps">
          {steps.length === 0 ? (
            <li className="text-meta text-ink-muted">not promoted yet</li>
          ) : (
            steps.map((step) => (
              <li
                key={step.envId}
                className="inline-flex h-6 items-center gap-1.5 rounded-md border border-border bg-surface px-2 text-meta"
                title={[
                  `${step.envName}: ${stepWords(step)}${step.sinceStartMs !== null ? `, ${formatSpan(step.sinceStartMs)} after the change` : ""}.`,
                  failureDefinitions[step.envId] && `Failed change there: ${failureDefinitions[step.envId]}`,
                ]
                  .filter(Boolean)
                  .join(" ")}
                data-outcome={step.outcome}
                data-failed={step.failed || undefined}
              >
                <Status tone={stepTone(step)} />
                <span className="text-ink">{step.envName}</span>
                {step.sinceStartMs !== null && <span className="tabular-nums text-ink-muted">{formatSpan(step.sinceStartMs)}</span>}
              </li>
            ))
          )}
        </ol>
      </div>
      {open && (
        <div id={detailId} className="mt-3 grid gap-4 pl-9 md:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]" data-testid="delivery-change-detail">
          <Chain entries={changeTimeline(change)} testId="delivery-change-timeline" />
          {change.commits.length > 0 && (
            <div className="min-w-0 space-y-1.5 text-xs">
              <p className="text-ink-muted">
                {change.commits.length} commit{change.commits.length === 1 ? "" : "s"}
              </p>
              <ul className="space-y-1">
                {change.commits.map((commit) => (
                  <li key={commit.sha} className="flex min-w-0 gap-2">
                    <span className="shrink-0 font-mono text-ink-muted">{commit.sha.slice(0, 7)}</span>
                    <span className="min-w-0 truncate text-ink" title={commit.subject}>
                      {commit.subject}
                    </span>
                    {commit.timeMs !== null && <Ago at={new Date(commit.timeMs).toISOString()} className="ml-auto shrink-0 text-ink-muted" />}
                  </li>
                ))}
              </ul>
            </div>
          )}
        </div>
      )}
    </li>
  );
}
