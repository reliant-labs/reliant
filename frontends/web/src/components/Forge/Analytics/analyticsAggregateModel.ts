// Copyright (c) 2026 Reliant Labs

/**
 * Pure reading for the aggregate Analytics, Events and Site insights pages
 * (AnalyticsAggregatePages.tsx): which of a built-in dashboard's panels are
 * its headline figures, which can be read over several projects at once and
 * which cannot, and how one figure of a panel's answer reads in a table cell.
 *
 * The panels are the single-project pages' own (the control plane's built-in
 * dashboard specs, EventsMetricsPage's EVENTS_PANEL, speedInsightsModel's
 * speedPanel), so a combined figure means what the project page's does, over
 * the union of the projects' environments (QueryScope.project_ids). A panel
 * whose answer is about one journey through one product, a funnel, is not
 * combined: landing page → sign-up across projects is a different question.
 */

import type { Dashboard, Panel, PanelResult, Unit } from "@/services/controlPlane/observability/types";
import { RANGE_PRESETS, type RangePreset } from "@/services/controlPlane/observability/window";

import { sqlAggregate } from "../Observability/Dashboards/viewerModel";
import { formatFigure } from "../Observability/format";

/** A funnel: one journey through one product, never combined across projects. */
export function isFunnelPanel(panel: Panel): boolean {
  return panel.kind === "funnel" || panel.display?.style === "funnel";
}

/** A panel whose answer is one project's own: what needs its attention. */
function isProjectOnlyPanel(panel: Panel): boolean {
  return panel.kind === "attention" || panel.kind === "text";
}

/** A one-number sql panel: a figure with no chart style of its own. */
function isFigurePanel(panel: Panel): boolean {
  const style = panel.display?.style;
  return panel.kind === "sql" && (style === undefined || style === "kpi" || style === "stat");
}

export interface DashboardSplit {
  /** The first section's figures: the combined headline, and the per-project table's columns. */
  headline: Panel[];
  /** Every other panel that reads as one answer over several projects. */
  combined: Panel[];
  /** Panels left to each project's own page: funnels and project-only panels, by title. */
  notCombined: Panel[];
}

/** A built-in dashboard's panels, split for a page over several projects. */
export function splitDashboard(spec: Pick<Dashboard, "panels" | "sections">): DashboardSplit {
  const firstSection = spec.sections?.[0]?.id;
  const split: DashboardSplit = { headline: [], combined: [], notCombined: [] };
  for (const panel of spec.panels) {
    if (isFunnelPanel(panel) || isProjectOnlyPanel(panel)) split.notCombined.push(panel);
    else if (isFigurePanel(panel) && (firstSection === undefined || panel.section === firstSection)) split.headline.push(panel);
    else split.combined.push(panel);
  }
  return split;
}

/** The per-project table shows at most this many headline figures: more do not fit a row. */
export const BREAKDOWN_FIGURES = 4;

/** A dashboard's default window, as a preset the reads take; 7 days when it names none this client knows. */
export function rangeOfSpec(defaultRange: string | undefined): RangePreset {
  return (RANGE_PRESETS as readonly string[]).includes(defaultRange ?? "") ? (defaultRange as RangePreset) : "7d";
}

/**
 * A figure panel's value in an answer: its first figure, as the panel's own
 * body reads it (PanelBody sqlFigures: one row, no text column, a figure per
 * column).
 */
export function figureValue(result: PanelResult | undefined): number | null {
  if (!result) return null;
  if (result.kind === "sql") return sqlAggregate(result) ? (result.rows[0]!.values[0] ?? null) : null;
  return result.series[0]?.value ?? null;
}

const UNITS: readonly string[] = ["", "count", "ms", "bytes", "percent", "s"];

/** The panel's declared unit, else the server's (PanelBody unitOf). */
function unitOfFigure(panel: Panel, result: PanelResult): Unit {
  if (panel.unit) return panel.unit;
  return (UNITS.includes(result.unit) ? result.unit : "") as Unit;
}

/**
 * A figure that is a time (a duration, a latency): a median or a percentile
 * of each project's own, which the pinned "All projects" row never shows
 * combined across projects.
 */
export function isTimeFigure(panel: Panel, result: PanelResult): boolean {
  const unit = unitOfFigure(panel, result);
  return unit === "ms" || unit === "s";
}

/** A figure in a table cell, formatted as the panel draws it; "—" with no value. */
export function figureText(panel: Panel, result: PanelResult | undefined): string {
  if (!result) return "—";
  return formatFigure(figureValue(result), unitOfFigure(panel, result), panel.display?.exact === true);
}

// ── Events ──────────────────────────────────────────────────────────────────

export interface EventRow {
  event: string;
  events: number | null;
  users: number | null;
  lastSeen: number | null;
}

/** EVENTS_PANEL's answer as rows: the app's own product events (`product.<name>`), busiest first as the server ordered them. */
export function eventRows(result: PanelResult | undefined): EventRow[] {
  if (!result) return [];
  const at = (name: string) => result.columns.indexOf(name);
  return result.rows
    .map((row) => {
      const num = (name: string) => {
        const i = at(name);
        return i >= 0 ? (row.values[i] ?? null) : null;
      };
      // String columns come back in the row's group; numbers in values, by column.
      return { event: row.group.event ?? Object.values(row.group)[0] ?? "", events: num("events"), users: num("users"), lastSeen: num("last_seen") };
    })
    .filter((row) => row.event.startsWith("product."));
}

/** The panel's LIMIT: a full answer may leave events out, so a sum over it is a floor. */
export const EVENTS_PANEL_LIMIT = 100;

/** A project's (or the union's) events: how many kinds, how many in all, the busiest. Each count is the server's; the sum adds disjoint per-event counts. */
export function eventsSummary(result: PanelResult | undefined): { kinds: number; events: number; floor: boolean; top: string | null } {
  const rows = eventRows(result);
  const floor = (result?.rows.length ?? 0) >= EVENTS_PANEL_LIMIT || !!result?.truncated;
  return { kinds: rows.length, events: rows.reduce((total, row) => total + (row.events ?? 0), 0), floor, top: rows[0]?.event ?? null };
}
