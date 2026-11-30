// Copyright (c) 2026 Reliant Labs

/**
 * The Overview's scorecard table (owner mockup "A · Scorecard", 2026-11-30):
 * a pinned "All projects" row, one row per active project, and one
 * disclosure row folding the idle ones. Every column sorts; the whole row is
 * the link into that project alone (a chevron at its end), so drill-down
 * lives in the rows, never in a hint beside them.
 *
 * What each figure means and how the total row is made is scorecardModel.ts;
 * this file only draws them, with the table parts every page across several
 * projects shares (AggregateTable.tsx).
 */


import Status from "@/components/forge-ui/status";
import Tooltip from "@/components/forge-ui/tooltip";
import { cn } from "@/lib/utils";

import { verdictBusy, verdictTone } from "../../../Apps/appParts";
import { formatAgo, formatCount, formatDuration } from "../../Observability/format";
import { formatPassRate, formatPercent } from "../../Tests/testsModel";
import type { ConsolePage } from "../paths";
import { Cell, DASH, IdleFold, ProjectName, TableHead, tableTemplate, TableRow, TotalRow } from "./AggregateTable";
import { drillDownHref, useDrillDown } from "./drillDown";
import {
  combinedCoverage,
  errorChange,
  errorChangeWords,
  errorsRising,
  formatNanosUsd,
  isDeployed,
  liveRelease,
  passFigure,
  vulnFigure,
  WINDOW_WORDS,
  type CombinedCoverage,
  type OverviewWindow,
  type ScorecardRow,
  type ScorecardTotals,
  type Sort,
  type SortKey,
  type VulnFigure,
} from "./scorecardModel";

const VERDICT_LABEL = { converged: "Healthy", converging: "Deploying", diverged: "Unhealthy", degraded: "Degraded" } as const;

/** The columns after Project, with their grid tracks: the mockup's proportions, fluid up to the page's width. */
const COLUMNS: { key: SortKey; header: string; track: string; align?: "end" }[] = [
  { key: "health", header: "Health", track: "minmax(0,1.1fr)" },
  { key: "errors", header: "Errors", track: "minmax(0,1.55fr)", align: "end" },
  { key: "p95", header: "p95", track: "minmax(0,0.85fr)", align: "end" },
  { key: "tests", header: "Tests", track: "minmax(0,0.9fr)", align: "end" },
  { key: "coverage", header: "Coverage", track: "minmax(0,0.9fr)", align: "end" },
  { key: "vulns", header: "Vulns", track: "minmax(0,1.05fr)", align: "end" },
  { key: "release", header: "Last release", track: "minmax(0,1.45fr)" },
  { key: "cost", header: "Cost", track: "minmax(0,0.7fr)", align: "end" },
];

const TEMPLATE = tableTemplate(COLUMNS.map((column) => column.track));

export interface ScorecardProps {
  /** The active projects' rows, in the order they show. */
  rows: readonly ScorecardRow[];
  /** The idle projects' rows, folded into one disclosure row. */
  idle: readonly ScorecardRow[];
  totals: ScorecardTotals;
  /** The page a row opens, for its project alone. */
  page: ConsolePage;
  window: OverviewWindow;
  /** The prior window's errors were read (the window before a 7-day one is past what traces keep). */
  comparesErrors: boolean;
  sort: Sort;
  onSort: (key: SortKey) => void;
}

export function Scorecard({ rows, idle, totals, page, window, comparesErrors, sort, onSort }: ScorecardProps) {
  // One scale for every row's sparkline, so a quiet project reads flat beside a loud one.
  const peak = Math.max(0, ...rows.flatMap((row) => row.errorTrend ?? []));
  return (
    <div role="table" aria-label="Projects scorecard" className="min-w-0 text-ui text-ink" data-testid="scorecard">
      <TableHead
        leadSortKey="project"
        columns={COLUMNS.map((column) => ({ header: column.key === "errors" ? `Errors · ${window}` : column.header, align: column.align, sortKey: column.key }))}
        template={TEMPLATE}
        sort={sort}
        onSort={onSort}
        testIdPrefix="scorecard-sort"
      />
      <ScorecardTotal totals={totals} />
      {rows.map((row) => (
        <ProjectRow key={row.project.key} row={row} page={page} window={window} comparesErrors={comparesErrors} peak={peak} />
      ))}
      {idle.length > 0 && <ScorecardIdle idle={idle} page={page} window={window} />}
    </div>
  );
}

// ── The "All projects" row ──────────────────────────────────────────────────

function ScorecardTotal({ totals }: { totals: ScorecardTotals }) {
  const { health, errors, tests, coverage, vulns, release, cost } = totals;
  return (
    <TotalRow template={TEMPLATE} sub={`${totals.active} active${totals.idle > 0 ? ` · ${totals.idle} idle` : ""}`} testId="scorecard-total">
      {health.deployed > 0 ? (
        <Cell className="font-semibold" value={`${health.healthy} of ${health.deployed} healthy`} sub={`${health.degraded} degraded`} />
      ) : (
        <Cell value={DASH} sub="nothing deployed" />
      )}
      <Cell
        align="end"
        className="font-semibold tabular-nums"
        value={errors ? formatCount(errors.total) : DASH}
        sub={errors?.allIn ? `all in ${errors.allIn}` : errors && errors.projects > 1 ? `in ${errors.projects} projects` : undefined}
        title={errors ? "Every project's errors, counted by one read across them" : undefined}
      />
      <Cell align="end" value={DASH} sub="not summed" title="A percentile cannot be added across projects: open one for its p95" />
      <Cell align="end" className="font-semibold tabular-nums" value={tests ? formatPassRate(tests.rate) : DASH} sub={tests ? `${tests.runs.toLocaleString("en-US")} runs` : undefined} />
      <CoverageCell coverage={coverage} total testId="scorecard-coverage-total" />
      <VulnCell vulns={vulns} total />
      <Cell value={release ? formatAgo(release.at) : DASH} className="font-semibold" sub={release?.project} title={release ? `${release.version}, ${release.project}` : undefined} />
      <Cell
        align="end"
        className="font-semibold tabular-nums"
        value={cost ? formatNanosUsd(cost.nanos) : DASH}
        sub={cost ? (cost.partial ? "MTD, so far" : "MTD") : undefined}
        title={cost?.partial ? "A project's cost has not answered yet: this is the rest summed" : undefined}
      />
    </TotalRow>
  );
}

// ── A project's row ─────────────────────────────────────────────────────────

function ProjectRow({ row, page, window, comparesErrors, peak = 0 }: { row: ScorecardRow; page: ConsolePage; window: OverviewWindow; comparesErrors: boolean; peak?: number }) {
  const drillDown = useDrillDown();
  return (
    <TableRow
      template={TEMPLATE}
      href={drillDownHref(row.project, page)}
      // Into this project alone: the shell's one project, on the same page of its app.
      onOpen={() => drillDown(row.project, page)}
      label={`Open ${row.label}`}
      testId={`projects-overview-row-${row.project.key}`}
    >
      <ProjectCells row={row} window={window} comparesErrors={comparesErrors} peak={peak} />
    </TableRow>
  );
}

function projectSubline(row: ScorecardRow): string {
  const counts = row.env?.workloadCounts;
  if (isDeployed(row) && counts && counts.total > 0) {
    if (counts.static === counts.total) return counts.total === 1 ? "static site" : `${counts.total} static sites`;
    return `${counts.total} ${counts.total === 1 ? "workload" : "workloads"}`;
  }
  if (row.project.app !== row.project.name) return row.project.app;
  return isDeployed(row) ? "deployed" : "nothing deployed";
}

function ProjectCells({ row, window, comparesErrors, peak }: { row: ScorecardRow; window: OverviewWindow; comparesErrors: boolean; peak: number }) {
  const deployed = isDeployed(row);
  const env = row.env;
  const counts = env?.workloadCounts;
  const noTraffic = deployed && row.requests === 0;
  const change = comparesErrors ? errorChange(row.errors, row.priorErrors) : null;
  const tests = passFigure(row.tests);
  const release = liveRelease(env);
  const vulns = row.vulns?.hasData ? vulnFigure(row.vulns.counts) : null;
  const staticOnly = !!counts && counts.total > 0 && counts.static === counts.total;

  return (
    <>
      <ProjectName name={row.project.name} label={row.label} sub={projectSubline(row)} />

      {deployed && env ? (
        <Cell
          value={<Status tone={verdictTone(env.verdict)} busy={verdictBusy(env.verdict)} label={VERDICT_LABEL[env.verdict as keyof typeof VERDICT_LABEL] ?? "Unknown"} />}
          sub={staticOnly ? (env.links[0]?.host ?? "static site") : counts ? `${counts.converged}/${counts.total} running` : env.name}
        />
      ) : row.project.deployed && !env ? (
        <Cell value={<span className="text-ink-muted">No data</span>} sub="no environment read" />
      ) : (
        <Cell value={<Status tone="neutral" label={<span className="text-ink-muted">Not deployed</span>} />} sub="no environments" />
      )}

      <span role="cell" className="flex min-w-0 items-start justify-end gap-3">
        {deployed && row.errorTrend && row.errorTrend.length > 1 && <Sparkline values={row.errorTrend} max={peak} />}
        <span className="min-w-[3.25rem] text-right">
          <span className={cn("block leading-5 tabular-nums", errorsRising(change) && "font-medium text-danger-ink")}>
            {deployed && row.errors !== null ? formatCount(row.errors) : DASH}
          </span>
          {deployed && (noTraffic || change) && (
            <span
              className="block truncate text-meta leading-[18px] text-ink-muted tabular-nums"
              title={change && row.priorErrors !== null ? `${formatCount(row.priorErrors)} in the ${WINDOW_WORDS[window]} before` : undefined}
            >
              {noTraffic ? "no requests" : errorChangeWords(change!)}
            </span>
          )}
        </span>
      </span>

      {deployed && !noTraffic && row.p95 !== null ? (
        <Cell align="end" className="tabular-nums" value={formatDuration(row.p95)} sub={row.p50 !== null ? `p50 ${formatDuration(row.p50)}` : undefined} />
      ) : (
        <Cell align="end" value={DASH} sub={noTraffic ? "no traffic" : undefined} />
      )}

      {tests ? (
        <Cell align="end" className="tabular-nums" value={formatPassRate(tests.rate)} sub={`${tests.passed}/${tests.runs} runs`} />
      ) : (
        <Cell align="end" value={DASH} sub={row.tests?.hasRuns ? "no runs judged" : undefined} />
      )}

      <CoverageCell coverage={combinedCoverage(row.tests?.coverage)} testId={`scorecard-coverage-${row.project.key}`} />
      <VulnCell vulns={vulns} />

      {release ? (
        <Cell value={<span className="font-mono text-code">{release.version}</span>} sub={release.at !== null ? formatAgo(release.at) : env?.name} title={release.version} />
      ) : (
        <Cell value={DASH} sub={row.hasReleases ? "none live here" : undefined} />
      )}

      <Cell
        align="end"
        className="tabular-nums"
        value={deployed && row.costNanos !== null ? formatNanosUsd(row.costNanos) : DASH}
      />
    </>
  );
}

// ── Coverage and vulnerabilities ────────────────────────────────────────────

const count = (n: number) => n.toLocaleString("en-US");

/** A language as the coverage cell's sub-line names it: "Go · TS". */
const LANG_SHORT: Record<string, string> = { go: "Go", ts: "TS", js: "JS", py: "Py", rb: "Ruby", rs: "Rust" };

/** "747k" for the total row's statement count. */
function compact(n: number): string {
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(1)}M`;
  if (n >= 10_000) return `${Math.round(n / 1000)}k`;
  return count(n);
}

function CoverageBreakdown({ coverage }: { coverage: CombinedCoverage }) {
  return (
    <span className="block min-w-56 text-left" data-testid="scorecard-coverage-breakdown">
      <span className="mb-1 block font-medium">Coverage · statements</span>
      <span className="grid grid-cols-[auto_auto_auto] gap-x-4 gap-y-0.5 tabular-nums">
        {coverage.parts.map((part) => (
          <span key={part.lang} className="contents">
            <span>{part.name}</span>
            <span className="text-right">{formatPercent(part.percent)}</span>
            <span className="text-right opacity-80">
              {count(part.covered)} / {count(part.statements)}
            </span>
          </span>
        ))}
        {coverage.parts.length > 1 && (
          <span className="contents font-medium">
            <span className="mt-1 border-t border-current/20 pt-1">Combined</span>
            <span className="mt-1 border-t border-current/20 pt-1 text-right">{formatPercent(coverage.percent)}</span>
            <span className="mt-1 border-t border-current/20 pt-1 text-right">
              {count(coverage.covered)} / {count(coverage.statements)}
            </span>
          </span>
        )}
      </span>
      {coverage.byLine.length > 0 && (
        <span className="mt-1 block opacity-80">
          Counted by line, not combined: {coverage.byLine.map((line) => `${line.name} ${formatPercent(line.percent)}`).join(", ")}
        </span>
      )}
    </span>
  );
}

function CoverageCell({ coverage, total, testId }: { coverage: CombinedCoverage | null; total?: boolean; testId: string }) {
  if (!coverage) return <Cell align="end" value={DASH} />;
  const sub = total ? `${compact(coverage.statements)} stmts` : coverage.parts.map((part) => LANG_SHORT[part.lang.toLowerCase()] ?? part.name).join(" · ");
  return (
    <span role="cell" className="min-w-0 text-right" data-testid={testId}>
      <Tooltip content={<CoverageBreakdown coverage={coverage} />} focusable={false} side="bottom" triggerClassName="inline-flex justify-end">
        <span className={cn("block leading-5 tabular-nums underline decoration-border decoration-dashed underline-offset-4", total && "font-semibold")}>{formatPercent(coverage.percent)}</span>
      </Tooltip>
      <span className="block truncate text-meta leading-[18px] text-ink-muted">{sub}</span>
    </span>
  );
}

function VulnCell({ vulns, total }: { vulns: VulnFigure | null; total?: boolean }) {
  if (!vulns) return <Cell align="end" value={DASH} />;
  const badge =
    vulns.critical > 0 || vulns.high > 0 ? (
      <span className={cn("inline-flex items-center gap-1.5 tabular-nums", total && "font-semibold")}>
        <span aria-hidden="true" className="size-1.5 rounded-full bg-danger" />
        {[vulns.critical > 0 ? `${vulns.critical} critical` : "", vulns.high > 0 ? `${vulns.high} high` : ""].filter(Boolean).join(" · ")}
      </span>
    ) : null;
  const moderate = vulns.moderate > 0 ? `${count(vulns.moderate)} moderate` : null;
  if (!badge) return <Cell align="end" value={<span className="text-ink-muted">{moderate ?? "None"}</span>} />;
  return <Cell align="end" value={badge} sub={moderate ?? undefined} />;
}

// ── The idle fold ───────────────────────────────────────────────────────────

function ScorecardIdle({ idle, page, window }: { idle: readonly ScorecardRow[]; page: ConsolePage; window: OverviewWindow }) {
  return (
    <IdleFold label={`${idle.length} ${idle.length === 1 ? "project" : "projects"} with nothing deployed or tested`} names={idle.map((row) => row.label)} testId="scorecard-idle">
      {idle.map((row) => (
        <ProjectRow key={row.project.key} row={row} page={page} window={window} comparesErrors={false} />
      ))}
    </IdleFold>
  );
}

// ── The sparkline ───────────────────────────────────────────────────────────

/** Errors per bucket across the window: one hue (--chart-1), scaled to `max` (the rows' shared peak) or its own, flat on the baseline when there were none. */
export function Sparkline({ values, width = 64, height = 22, max }: { values: readonly number[]; width?: number; height?: number; max?: number }) {
  const peak = Math.max(max ?? 0, ...values, 0);
  const step = values.length > 1 ? width / (values.length - 1) : width;
  const y = (v: number) => (peak > 0 ? height - 1 - (v / peak) * (height - 3) : height - 1);
  const points = values.map((v, i) => `${(i * step).toFixed(1)},${y(v).toFixed(1)}`).join(" ");
  return (
    <svg width={width} height={height} viewBox={`0 0 ${width} ${height}`} aria-hidden="true" className="mt-0.5 shrink-0" data-testid="sparkline">
      {/* Runtime geometry: the series is data. */}
      <polyline points={points} fill="none" stroke="hsl(var(--chart-1))" strokeWidth={1.25} strokeLinejoin="round" strokeLinecap="round" />
    </svg>
  );
}
