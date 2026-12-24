// Copyright (c) 2025 Reliant Labs

/**
 * THE HEALTH STRIP — the project Overview's headline: Requests as the one
 * big number, with its window and its change against the previous window;
 * error rate, p95 and alerts firing beside it as equal, quieter cells of one
 * StatStrip grid; then one chart of requests under the whole strip.
 *
 * A change is coloured only when it crosses a threshold that matters
 * (`DELTA_THRESHOLDS`): "+1.1ms" on a 180ms p95 stays grey.
 *
 * The chart marks only the LATEST release in the window ("did the last deploy
 * move this?"), and shades the stretches an alert was firing. The workload
 * page's full charts carry every marker.
 */

import { useMemo, type ReactNode } from "react";

import { useAlertHistory, useAlerts, usePanelQuery } from "@/hooks/observability-queries";
import type { ObsScope, PanelResult } from "@/services/controlPlane/observability/types";
import { keepsLastResult } from "@/services/controlPlane/observability/quota";
import { RANGE_LABELS, type RangePreset } from "@/services/controlPlane/observability/window";

import StatStrip, { type StatCell, type StatDelta } from "../../Console/parts/StatStrip";
import { UPlotChart, type ChartBand, type ChartMarker } from "../charts/UPlotChart";
import { alertBands, rangeMs } from "../Dashboards/dashboardModel";
import { unionTimestamps } from "../Dashboards/PanelBody";
import { formatAgo, formatCount, formatDuration, formatPercent } from "../format";
import type { ObsEnvironment } from "../obsPlace";
import { useReleaseMarkers } from "../releaseMarkers";
import { firingCounts, redPanel, seriesValues } from "./homeModel";

export interface HealthStripProps {
  /** Null until the org is known (or when the scope names an unrecorded environment): the cells show their loading state. */
  scope: ObsScope | null;
  range: RangePreset;
  environments: readonly ObsEnvironment[];
  /** The one environment in scope, or null for every environment. */
  envId: string | null;
  alertsHref: string;
  /**
   * Beside the chart from 1280px (the Overview's 12-column grid: chart 8,
   * this 4; 9 and 3 from 1760px of content, over the rail): a page across
   * several apps puts its per-app breakdown here, so the chart's band has no
   * empty half. Under it below 1280px. Absent: the chart takes the row.
   */
  beside?: ReactNode;
}

export function HealthStrip({ scope, range, environments, envId, alertsHref, beside }: HealthStripProps) {
  const orgId = scope?.orgId ?? null;
  const alerts = useAlerts(orgId, envId ?? undefined);
  const history = useAlertHistory(orgId, range, envId ?? undefined);
  const releases = useReleaseMarkers(scope, range, environments, !!scope);
  const latestMarker = useMemo(() => {
    const newest = [...releases.markers].sort((a, b) => b.timeSec - a.timeSec)[0];
    return newest ? [newest] : [];
  }, [releases.markers]);
  const numberPanel = useMemo(() => redPanel("number"), []);
  const linePanel = useMemo(() => redPanel("line"), []);
  const totals = usePanelQuery(scope, range, numberPanel, []);
  const previous = usePanelQuery(scope, range, numberPanel, [], [], { offset: { endsAgoMs: rangeMs(range) } });
  const trend = usePanelQuery(scope, range, linePanel, []);

  const scopeEnvIds = useMemo(() => (envId ? [envId] : environments.map((candidate) => candidate.id)), [envId, environments]);
  const firing = (alerts.data ?? []).filter((a) => a.state === "firing" && scopeEnvIds.includes(a.envId));
  const bands = alertBands(history.data ?? [], scopeEnvIds, Date.now());

  return (
    <HealthStripView
      totals={scope ? totals : { data: undefined, isLoading: true, error: null }}
      previous={previous.data}
      trend={trend}
      markers={latestMarker}
      firing={firing.length}
      firingDetail={firing[0] ? `${firing[0].rule}${firing[0].firingAtMs ? ` · ${formatAgo(firing[0].firingAtMs).replace(" ago", "")}` : ""}` : null}
      firingCounts={(timestamps) => firingCounts(timestamps, bands)}
      range={range}
      alertsHref={alertsHref}
      beside={beside}
    />
  );
}

interface Query<T> {
  data: T | undefined;
  isLoading: boolean;
  error: unknown;
}

function valueOf(result: PanelResult | undefined, label: string): number | null {
  return result?.series.find((s) => s.label === label)?.value ?? null;
}

/**
 * When a change in error rate or p95 is worth colour. Below these it stays
 * grey whichever way it moved. A rise past the bar is bad news (danger); a
 * fall past the same bar the other way (the before and after swapped) is good
 * news (success). Requests have no bar: more or fewer is neither.
 *
 * Error rates are fractions (0.005 is 0.5 percentage points); p95 is in ms.
 */
export const DELTA_THRESHOLDS = {
  errorRate: {
    /** Up by at least this many points (0.5pt)… */
    points: 0.005,
    /** …or to at least this multiple of before (doubled)… */
    ratio: 2,
    /** …as long as the doubling is at least 0.05pt, so 0% → one stray error is not news. */
    minPoints: 0.0005,
  },
  p95: {
    /** Up by at least 10% of before… */
    ratio: 0.1,
    /** …and by at least 50ms. */
    ms: 50,
  },
} as const;

// Rates and durations are floats: 0.009 − 0.004 lands a hair under 0.005.
const EPSILON = 1e-9;

/** Whether an error rate's rise from `before` to `after` crosses `DELTA_THRESHOLDS.errorRate`. */
export function errorRateRiseMatters(before: number, after: number): boolean {
  const { points, ratio, minPoints } = DELTA_THRESHOLDS.errorRate;
  const rise = after - before;
  if (rise + EPSILON >= points) return true;
  return rise + EPSILON >= minPoints && after + EPSILON >= before * ratio;
}

/** Whether a p95's rise from `before` to `after` crosses `DELTA_THRESHOLDS.p95`. */
export function p95RiseMatters(before: number, after: number): boolean {
  const { ratio, ms } = DELTA_THRESHOLDS.p95;
  const rise = after - before;
  return rise + EPSILON >= ms && rise + EPSILON >= before * ratio;
}

/**
 * A figure's change against the previous window, as a StatStrip delta.
 * `riseMatters` (lower-is-better figures) decides when it takes a colour;
 * without it the delta stays grey.
 */
export function changeDelta(
  now: number | null,
  before: number | null,
  format: (delta: number) => string,
  label: string,
  riseMatters?: (before: number, after: number) => boolean
): StatDelta | null {
  if (now === null || before === null) return null;
  const delta = now - before;
  // A change too small to show at the figure's precision ("+0pt") is no change.
  const shown = format(Math.abs(delta));
  if (Math.abs(delta) < 1e-9 || shown === format(0)) return { text: `no change vs ${label}`, direction: null };
  const up = delta > 0;
  const text = `${up ? "+" : "−"}${shown} vs ${label}`;
  if (!riseMatters) return { text, direction: up ? "up" : "down" };
  return {
    text,
    direction: up ? "up" : "down",
    significant: up ? riseMatters(before, now) : riseMatters(now, before),
    tone: up ? "danger" : "success",
  };
}

export function HealthStripView({
  totals,
  previous,
  trend,
  markers,
  firing,
  firingDetail,
  firingCounts: countsOf,
  range,
  alertsHref,
  beside,
}: {
  totals: Query<PanelResult>;
  previous: PanelResult | undefined;
  trend: Query<PanelResult>;
  markers: readonly ChartMarker[];
  firing: number;
  firingDetail: string | null;
  firingCounts: (timestamps: number[]) => number[];
  range: RangePreset;
  alertsHref: string;
  beside?: ReactNode;
}) {
  const label = `previous ${range === "30d" ? "30 days" : range === "7d" ? "week" : range === "24h" ? "day" : range}`;
  const requests = valueOf(totals.data, "requests");
  const errors = valueOf(totals.data, "errors");
  const p95 = valueOf(totals.data, "p95");
  const prevRequests = valueOf(previous, "requests");
  const prevErrors = valueOf(previous, "errors");
  const prevP95 = valueOf(previous, "p95");
  const rate = requests ? (errors ?? 0) / requests : null;
  const prevRate = prevRequests ? (prevErrors ?? 0) / prevRequests : null;

  const timestamps = trend.data ? unionTimestamps(trend.data.series) : [];
  const trendRequests = trend.data ? seriesValues(trend.data.series, "requests") : [];
  const loading = totals.isLoading;
  const failed = !!totals.error && !keepsLastResult(totals.error, totals.data);
  const charted = timestamps.length > 1 && trendRequests.some((value) => !!value);
  const windowWords = RANGE_LABELS[range];
  // Alerts history is drawn as a shaded stretch under the requests: when they fired, against what was asked.
  const alertCounts = countsOf(timestamps);

  const cells: StatCell[] = [
    {
      id: "requests",
      label: "Requests",
      hint: windowWords,
      figure: loading ? null : failed ? "—" : formatCount(requests ?? 0),
      delta: requests !== null && prevRequests ? changeDelta(requests, prevRequests, (d) => formatPercent(d / prevRequests), label) : null,
    },
    {
      id: "error-rate",
      label: "Error rate",
      figure: loading ? null : failed || rate === null ? "—" : formatPercent(rate),
      status: rate !== null && rate >= 0.05 ? "warning" : undefined,
      statusLabel: "High error rate",
      delta: changeDelta(rate, prevRate, (d) => `${formatCount(d * 100)}pt`, label, errorRateRiseMatters),
    },
    {
      id: "p95",
      label: "p95 latency",
      figure: loading ? null : failed || p95 === null ? "—" : formatDuration(p95),
      delta: changeDelta(p95, prevP95, (d) => formatDuration(d), label, p95RiseMatters),
    },
    {
      id: "alerts",
      label: "Alerts firing",
      figure: String(firing),
      status: firing > 0 ? "warning" : undefined,
      statusLabel: "Firing",
      detail: (
        <span className="block truncate" title={firingDetail ?? undefined}>
          {firingDetail ?? "None in this scope"}
        </span>
      ),
      link: { label: "Open alerts", href: alertsHref },
    },
  ];

  const chart = (
    <div className={charted ? "h-[180px]" : "h-24"} data-testid="observability-strip-chart">
      {charted ? (
        <UPlotChart
          height={180}
          area="fill"
          legend={false}
          timestamps={timestamps}
          series={[{ label: "Requests", values: trendRequests, color: "--chart-1" }]}
          unit="count"
          label={`Requests over the ${windowWords.toLowerCase()}`}
          markers={markers}
          // The marker and the shaded stretches carry their own labels on hover; a caption listing them is noise here.
          annotationSummary={false}
          bands={alertCounts.some((count) => count > 0) ? firingBands(timestamps, alertCounts) : undefined}
        />
      ) : (
        // An empty window still has a shape: a flat baseline and the sentence that says why.
        <div className="flex h-full flex-col justify-end" data-testid="observability-strip-chart-empty">
          {!loading && (
            <p className="pb-3 text-ui text-ink-muted">{failed ? "Requests could not be read right now." : `No requests traced in the ${windowWords.toLowerCase()}.`}</p>
          )}
          <div className="border-b border-border" aria-hidden="true" />
        </div>
      )}
    </div>
  );

  return (
    // The headline: Requests leads one grid of equal cells, so the row reads
    // across at any width rather than one wide column and three crammed
    // against the right edge; the chart runs under the whole strip, or under
    // its main columns with `beside` over the rail.
    <StatStrip cells={cells} lead variant="bare" label={`Requests, errors and latency, ${windowWords.toLowerCase()}`} testId="observability-strip">
      {beside ? (
        // The Overview's grid: the chart over the main column, `beside` over the rail.
        <div className="@container">
          <div className="grid grid-cols-[minmax(0,1fr)] gap-6 xl:grid-cols-12" data-testid="observability-strip-split">
            <div className="min-w-0 xl:col-span-8 @min-[1760px]:col-span-9">{chart}</div>
            <div className="min-w-0 xl:col-span-4 @min-[1760px]:col-span-3">{beside}</div>
          </div>
        </div>
      ) : (
        chart
      )}
    </StatStrip>
  );
}

/** The stretches where an alert was firing, as chart bands. */
function firingBands(timestamps: number[], counts: number[]): ChartBand[] {
  const bands: ChartBand[] = [];
  let start: number | null = null;
  timestamps.forEach((t, i) => {
    if (counts[i] > 0 && start === null) start = t;
    if ((counts[i] === 0 || i === timestamps.length - 1) && start !== null) {
      bands.push({ startSec: start, endSec: counts[i] > 0 ? t : timestamps[i - 1] ?? t, label: "Alert firing", tone: "warning" });
      start = null;
    }
  });
  return bands;
}
