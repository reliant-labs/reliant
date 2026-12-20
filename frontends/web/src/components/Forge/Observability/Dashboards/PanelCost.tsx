// Copyright (c) 2025 Reliant Labs

/**
 * What a panel's read cost, where the people who build and view dashboards see
 * it: a quiet badge on a slow or heavy panel's card (which then refreshes only
 * on demand), and a cost line under the panel editor's preview.
 */

import { Gauge, RotateCw } from "lucide-react";
import type { PanelReadCost } from "@/services/controlPlane/observability/types";
import { costVerdict, HEAVY_PANEL_BYTES, HEAVY_PANEL_ROWS, SLOW_PANEL_MS, type PanelCostVerdict } from "@/services/controlPlane/observability/panelCost";
import { cn } from "@/lib/utils";
import { formatBytes, formatCount, formatDuration } from "../format";

/**
 * "31M rows (4.2 GB) in 21s", and "· cached" when the server answered from its cache. Rows lead: ClickHouse's byte
 * count of a map lookup is the whole map's size (ClickHouse#124553), so bytes overstate what a panel really read.
 */
export function costSummary(cost: PanelReadCost): string {
  return `${formatCount(cost.readRows)} rows (${formatBytes(cost.readBytes)}) in ${formatDuration(cost.elapsedMs)}${cost.cached ? " · cached" : ""}`;
}

function verdictLabel(verdict: PanelCostVerdict): string {
  return verdict.slow ? "Slow panel" : "Heavy panel";
}

/** The badge's explanation: what it read, why that is a problem, and what to do. */
export function costAdvice(cost: PanelReadCost, verdict: PanelCostVerdict): string {
  const why = [
    verdict.slow ? `took over ${formatDuration(SLOW_PANEL_MS)}` : "",
    verdict.heavy ? (cost.readRows > HEAVY_PANEL_ROWS ? `read over ${formatCount(HEAVY_PANEL_ROWS)} rows` : `read over ${formatBytes(HEAVY_PANEL_BYTES)}`) : "",
  ].filter(Boolean).join(" and ");
  return (
    `This panel read ${costSummary(cost)}: it ${why}. Narrow the range or rewrite the query ` +
    "(a pre-aggregated table, fewer per-row attribute lookups). On a dashboard it no longer refreshes by itself: refresh it on demand."
  );
}

/** A slow or heavy panel's badge, with its on-demand refresh. Renders nothing for a read that was neither. */
export function PanelCostBadge({ cost, title, onRefresh, refreshing, testId }: {
  cost: PanelReadCost | undefined;
  /** The panel's title, for the refresh button's name. */
  title: string;
  onRefresh: () => void;
  refreshing: boolean;
  testId: string;
}) {
  const verdict = costVerdict(cost);
  if (!cost || !verdict) return null;
  return (
    <span
      role="status"
      data-testid={testId}
      title={costAdvice(cost, verdict)}
      className="inline-flex items-center gap-1 rounded border border-border px-1.5 py-px text-meta text-warning-ink"
    >
      <Gauge className="h-3 w-3" aria-hidden="true" />
      {verdictLabel(verdict)}
      <span className="sr-only">: {costAdvice(cost, verdict)}</span>
      <button
        type="button"
        className="-mr-0.5 ml-0.5 rounded text-ink-muted hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50"
        aria-label={`Refresh ${title}`}
        title="Refresh now"
        disabled={refreshing}
        onClick={onRefresh}
        data-testid={`${testId}-refresh`}
      >
        <RotateCw className={cn("h-3 w-3", refreshing && "animate-spin")} aria-hidden="true" />
      </button>
    </span>
  );
}

/** The panel editor's preview: what the read cost, always, and what to do when it was slow or heavy. */
export function PanelCostLine({ cost }: { cost: PanelReadCost | undefined }) {
  if (!cost) return null;
  const verdict = costVerdict(cost);
  return (
    <p className={cn("mt-2 text-xs", verdict ? "text-warning-ink" : "text-ink-muted")} data-testid="panel-drawer-preview-cost">
      {verdict ? (
        <>
          <Gauge className="mr-1 inline h-3 w-3 align-[-2px]" aria-hidden="true" />
          {verdictLabel(verdict)}: {costAdvice(cost, verdict)}
        </>
      ) : (
        <>Read {costSummary(cost)}</>
      )}
    </p>
  );
}
