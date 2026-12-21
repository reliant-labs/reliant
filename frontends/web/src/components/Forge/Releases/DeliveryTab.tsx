// Copyright (c) 2026 Reliant Labs

/**
 * RELEASES › DELIVERY — what shipped and where it waited, with the project's
 * DORA figures above it.
 *
 *   controls      the window (30 days, 90 days, a year), the bucket the
 *                 sparklines draw (day, week), and what the table at the
 *                 bottom breaks the figures down by (environment, workload).
 *   tiles         the four DORA figures for the whole scope (GetDeliveryTrend,
 *                 no grouping): the value, its change against the period
 *                 before when that period has the figure too, and a sparkline
 *                 per bucket; each label carries the server's definition.
 *   value stream  the main body: the changes of the releases cut in the
 *                 window (ListDeliveryChanges), newest release first, each
 *                 with the environments it reached and how it went there; a
 *                 row opens its whole timeline. A page at a time.
 *   table         collapsed at the bottom: one row per environment or
 *                 workload from its whole-window total, with the failure
 *                 definition, mixed definitions and truncation noted under
 *                 it. Read only once opened; picking a grouping opens it.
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
import StatStrip, { type StatCell } from "../Console/parts/StatStrip";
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
  deliveryQueryOf,
  deliveryRows,
  deliveryTiles,
  formatMetric,
  longestWait,
  mixedDefinitions,
  orderedSeries,
  type ChangeEnvStep,
  type DeliveryMetric,
  type DeliveryQuery,
  type DeliveryRow,
  type DeliverySearch,
  type DeliveryTile,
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
  // The breakdown is collapsed until asked for; picking a grouping is asking.
  const [tableOpen, setTableOpen] = useState(false);
  const envOrder = useMemo(() => envs.map((candidate) => candidate.name), [envs]);

  return (
    <div className="space-y-4" data-testid="delivery" role="tabpanel" aria-label="Delivery">
      <div className="space-y-1.5">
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
            label="Table by"
            value={query.groupBy}
            options={DELIVERY_GROUPINGS.map((by) => ({ value: by, label: DELIVERY_GROUPING_LABELS[by] }))}
            onChange={(by) => {
              onSearch({ by: by === "environment" ? undefined : by });
              setTableOpen(true);
            }}
            testId="delivery-by"
          />
        </div>
        <p className="text-meta text-ink-muted" data-testid="delivery-scope-note">
          The tiles are {project} in {where} as a whole; the table at the bottom breaks them down by {DELIVERY_GROUPING_LABELS[query.groupBy].toLowerCase()}. A failed
          change is what each environment&apos;s DORA policy counts (a rollback within 24 hours by default).
        </p>
      </div>

      <DeliveryTiles scope={scope} loading={org.isLoading} query={query} window={window} />

      <ValueStream scope={scope} loading={org.isLoading} days={query.days} window={window} releaseHref={releaseHref} />

      <BreakdownTable scope={scope} query={query} envOrder={envOrder} window={window} open={tableOpen} onToggle={() => setTableOpen((was) => !was)} />
    </div>
  );
}

// ── Tiles ───────────────────────────────────────────────────────────────────

const TILE_HINT: Record<DeliveryMetric, string> = {
  deployments: "",
  "lead-time": "median",
  "change-failure": "share of deployments",
  restore: "median",
};

const SPARK_EMPTY: Record<DeliveryMetric, string> = {
  deployments: "No deployment in this window",
  "lead-time": "No commit time recorded",
  "change-failure": "No deployment to judge",
  restore: "Nothing failed and was replaced",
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

/** The four figures for the whole scope: this window, compared with the one before it. */
function DeliveryTiles({ scope, loading, query, window }: { scope: DeliveryScope | null; loading: boolean; query: DeliveryQuery; window: string }) {
  const trendQuery = { days: query.days, bucket: query.bucket, groupBy: "none" as const, failureHours: DELIVERY_FAILURE_HOURS };
  const now = useDeliveryTrend(scope, trendQuery);
  const before = useDeliveryTrend(scope, { ...trendQuery, endsAgoDays: query.days }, { enabled: !!now.data });
  const current = now.data?.series[0];
  // A period before that could not be read is not compared, as one with no figure is not.
  const previous = before.data?.series[0]?.total;
  const tiles = useMemo(() => deliveryTiles(current, previous, query.bucket), [current, previous, query.bucket]);

  if (now.error) {
    if (isDeliveryReadUnsupported(now.error)) {
      return (
        <Note testId="delivery-trend-unsupported">
          This control plane does not chart delivery over time yet. The figures for the last 30 days are on the Releases tab&apos;s strip.
        </Note>
      );
    }
    return (
      <Note tone="warning" testId="delivery-trend-error">
        The delivery figures could not be read: {(now.error as Error).message || "the control plane did not answer"}.{" "}
        <button type="button" className={INK_BUTTON} onClick={() => void now.refetch()}>
          {now.isFetching ? "Retrying…" : "Try again"}
        </button>
      </Note>
    );
  }

  const pending = loading || now.isLoading || !now.data;
  const bucketSeconds = query.bucket === "week" ? 7 * 86_400 : 86_400;
  const cells: StatCell[] = tiles.map((tile) => ({
    id: tile.metric,
    label: <span title={now.data ? definitionOf(now.data, tile.metric) : undefined}>{DELIVERY_METRIC_LABELS[tile.metric]}</span>,
    hint: tile.metric === "deployments" ? `last ${window}` : TILE_HINT[tile.metric],
    figure: pending ? null : formatMetric(tile.metric, tile.value),
    delta: pending || !tile.delta
      ? null
      : {
          text: tile.delta.direction ? `${tile.delta.text} vs the ${window} before` : `no change vs the ${window} before`,
          direction: tile.delta.direction,
          significant: tile.delta.significant,
          tone: tile.delta.good ? "success" : "danger",
        },
    detail: pending ? undefined : <TileDetail tile={tile} current={current} days={query.days} bucket={query.bucket} bucketSeconds={bucketSeconds} />,
  }));
  return <StatStrip cells={cells} label={`Delivery, last ${window}`} testId="delivery-tiles" />;
}

function TileDetail({
  tile,
  current,
  days,
  bucket,
  bucketSeconds,
}: {
  tile: DeliveryTile;
  current: DeliveryTrend["series"][number] | undefined;
  days: number;
  bucket: string;
  bucketSeconds: number;
}) {
  const total = current?.total;
  const words =
    tile.metric === "deployments" && total
      ? formatPerDay(total.deployments / days)
      : tile.metric === "change-failure" && total?.deployments
        ? `${total.failedChanges} of ${total.deployments} deployments`
        : tile.metric === "lead-time" && total?.leadTimeUnknown
          ? `${total.leadTimeMeasured} of ${total.leadTimeMeasured + total.leadTimeUnknown} measured`
          : "";
  return (
    <span className="block space-y-1 pt-1">
      {tile.hasSpark ? (
        <UPlotChart
          compact
          className="w-full"
          height={28}
          timestamps={tile.timestamps}
          series={[{ label: DELIVERY_METRIC_LABELS[tile.metric], values: tile.spark, color: "--chart-1" }]}
          bars={tile.metric === "deployments"}
          format={tile.metric === "deployments" ? undefined : tile.metric === "change-failure" ? (v: number) => formatPercent(v) : (v: number) => formatSpan(v)}
          calendar={{ timezone: "UTC", bucketSeconds }}
          label={`${DELIVERY_METRIC_LABELS[tile.metric]} per ${bucket}`}
        />
      ) : (
        <span className="flex h-7 items-center text-ink-muted" data-testid={`delivery-tiles-${tile.metric}-empty`}>
          {SPARK_EMPTY[tile.metric]}
        </span>
      )}
      {words && <span className="block">{words}</span>}
    </span>
  );
}

// ── The breakdown table ─────────────────────────────────────────────────────

/** One row per environment or workload, collapsed at the bottom; read only once opened. */
function BreakdownTable({
  scope,
  query,
  envOrder,
  window,
  open,
  onToggle,
}: {
  scope: DeliveryScope | null;
  query: DeliveryQuery;
  envOrder: string[];
  window: string;
  open: boolean;
  onToggle: () => void;
}) {
  const trend = useDeliveryTrend(scope, { days: query.days, bucket: query.bucket, groupBy: query.groupBy, failureHours: DELIVERY_FAILURE_HOURS }, { enabled: open });
  const series = useMemo(() => (trend.data ? orderedSeries(trend.data, envOrder) : []), [trend.data, envOrder]);
  const rows = useMemo(() => (trend.data ? deliveryRows(trend.data, series) : []), [trend.data, series]);
  const grouping = DELIVERY_GROUPING_LABELS[query.groupBy].toLowerCase();
  const data = trend.data;
  const bodyId = "delivery-table-body";
  return (
    <section className="overflow-hidden rounded-xl border border-border bg-surface" data-testid="delivery-table" data-open={open || undefined}>
      <button
        type="button"
        aria-expanded={open}
        aria-controls={bodyId}
        onClick={onToggle}
        className="flex w-full flex-wrap items-baseline gap-x-2 px-4 py-3 text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        data-testid="delivery-table-toggle"
      >
        {open ? (
          <ChevronDown className="h-3.5 w-3.5 shrink-0 self-center text-ink-muted" aria-hidden="true" />
        ) : (
          <ChevronRight className="h-3.5 w-3.5 shrink-0 self-center text-ink-muted" aria-hidden="true" />
        )}
        <span className="text-section text-ink">By {grouping}</span>
        <span className="text-meta text-ink-muted">the figures above for each {grouping}, last {window}</span>
      </button>
      {open && (
        <div id={bodyId}>
          {trend.error ? (
            <p className="border-t border-border-subtle px-4 py-3 text-sm text-ink-muted" data-testid="delivery-table-error">
              {isDeliveryReadUnsupported(trend.error)
                ? "This control plane does not break delivery down by environment or workload yet."
                : `The breakdown could not be read: ${(trend.error as Error).message || "the control plane did not answer"}.`}
            </p>
          ) : (
            <>
              <DataTable<DeliveryRow>
                flush
                stacked
                columns={rowColumns(DELIVERY_GROUPING_LABELS[query.groupBy])}
                data={rows}
                loading={trend.isLoading}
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
            </>
          )}
        </div>
      )}
    </section>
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
