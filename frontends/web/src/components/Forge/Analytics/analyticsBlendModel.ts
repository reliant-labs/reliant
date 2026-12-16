// Copyright (c) 2026 Reliant Labs

/**
 * Pure reading for the blended Analytics, Events and Site insights pages
 * (AnalyticsBlendedPages.tsx, dev-docs/design/group-console.md): the
 * observability scope of a group, which of a built-in dashboard's panels read
 * as one answer over several apps, and the per-app rows of a group read.
 *
 * The panels are the one-app pages' own (the built-in dashboard specs,
 * EventsMetricsPage's product events, speedInsightsModel's), so a figure here
 * means what it means on one app's page, over the union of the shown apps'
 * environments in scope (QueryScope.project_ids + env ids: ONE read).
 * ClickHouse rows carry no app, but they carry their environment (product
 * events' EnvId) or the app's telemetry namespace (web vitals), and an
 * environment belongs to one app: that is how a row of a group read is
 * tagged with its app.
 */

import type { Dashboard, ObsScope, Panel, PanelResult, Unit } from "@/services/controlPlane/observability/types";
import { RANGE_PRESETS, type RangePreset } from "@/services/controlPlane/observability/window";

import type { BlendScope, BlendedApp } from "../Console/blend";
import { sqlAggregate } from "../Observability/Dashboards/viewerModel";
import { formatFigure } from "../Observability/format";

/** A telemetry read names at most this many projects and this many environments (QueryScope). */
export const OBS_SCOPE_MAX = 50;

export type GroupScopeStatus = "loading" | "empty" | "limit" | "ready";

/**
 * The group's observability scope: the shown apps (`projectIds`, when the
 * shell shows a chosen several; every project otherwise, held by the env ids)
 * and their environments in the page's scope. Null until the org and the apps'
 * environments are known, with nothing shown, or past the read's limits.
 */
export function groupObsScope(orgId: string | null, scope: Pick<BlendScope, "shown" | "mode" | "loading">): { scope: ObsScope | null; status: GroupScopeStatus } {
  if (scope.shown.length === 0) return { scope: null, status: scope.loading ? "loading" : "empty" };
  const envIds = [...new Set(scope.shown.flatMap((app) => app.envs.map((env) => env.id)))].sort();
  if (!orgId || (scope.loading && envIds.length === 0)) return { scope: null, status: "loading" };
  if (envIds.length === 0) return { scope: null, status: "empty" };
  const projectIds = scope.mode === "many" ? [...new Set(scope.shown.map((app) => app.app))].sort() : undefined;
  if (envIds.length > OBS_SCOPE_MAX || (projectIds?.length ?? 0) > OBS_SCOPE_MAX) return { scope: null, status: "limit" };
  return { scope: { orgId, ...(projectIds ? { projectIds } : {}), envIds, filters: [] }, status: "ready" };
}

/** One app's own scope: its environments in the page's scope. */
export function appObsScope(orgId: string | null, app: Pick<BlendedApp, "app" | "envs">): ObsScope | null {
  if (!orgId || app.envs.length === 0) return null;
  return { orgId, projectId: app.app, envIds: app.envs.map((env) => env.id), filters: [] };
}

/** Each shown app by the ids of its environments in scope: what tags a row read by environment. */
export function appsByEnvId(shown: readonly BlendedApp[]): ReadonlyMap<string, BlendedApp> {
  const byId = new Map<string, BlendedApp>();
  for (const app of shown) for (const env of app.envs) byId.set(env.id, app);
  return byId;
}

// ── Dashboards ──────────────────────────────────────────────────────────────

/** A funnel: one journey through one product, never combined across apps. */
export function isFunnelPanel(panel: Panel): boolean {
  return panel.kind === "funnel" || panel.display?.style === "funnel";
}

/** A panel whose answer is one app's own: what needs its attention, its notes. */
function isAppOnlyPanel(panel: Panel): boolean {
  return panel.kind === "attention" || panel.kind === "text";
}

/** A one-number sql panel: a figure with no chart style of its own. */
function isFigurePanel(panel: Panel): boolean {
  const style = panel.display?.style;
  return panel.kind === "sql" && (style === undefined || style === "kpi" || style === "stat");
}

export interface DashboardSplit {
  /** The first section's figures: the group's headline, and the by-app breakdown's columns. */
  headline: Panel[];
  /** Every other panel that reads as one answer over several apps. */
  combined: Panel[];
  /** Panels left to each app's own page: funnels and app-only panels. */
  notCombined: Panel[];
}

/** A built-in dashboard's panels, split for a page across several apps. */
export function splitDashboard(spec: Pick<Dashboard, "panels" | "sections">): DashboardSplit {
  const firstSection = spec.sections?.[0]?.id;
  const split: DashboardSplit = { headline: [], combined: [], notCombined: [] };
  for (const panel of spec.panels) {
    if (isFunnelPanel(panel) || isAppOnlyPanel(panel)) split.notCombined.push(panel);
    else if (isFigurePanel(panel) && (firstSection === undefined || panel.section === firstSection)) split.headline.push(panel);
    else split.combined.push(panel);
  }
  return split;
}

/** The by-app breakdown shows at most this many headline figures: more do not fit a row. */
export const BREAKDOWN_FIGURES = 4;

/** A dashboard's default window, as a preset the reads take; 7 days when it names none this client knows. */
export function rangeOfSpec(defaultRange: string | undefined): RangePreset {
  return (RANGE_PRESETS as readonly string[]).includes(defaultRange ?? "") ? (defaultRange as RangePreset) : "7d";
}

/** A figure panel's value in an answer: its first figure, as the panel's own body reads it. */
export function figureValue(result: PanelResult | undefined): number | null {
  if (!result) return null;
  if (result.kind === "sql") return sqlAggregate(result) ? (result.rows[0]!.values[0] ?? null) : null;
  return result.series[0]?.value ?? null;
}

const UNITS: readonly string[] = ["", "count", "ms", "bytes", "percent", "s"];

/** A figure in a table cell, formatted as the panel draws it; "—" with no value. */
export function figureText(panel: Panel, result: PanelResult | undefined): string {
  if (!result) return "—";
  const unit = (panel.unit ?? (UNITS.includes(result.unit) ? result.unit : "")) as Unit;
  return formatFigure(figureValue(result), unit, panel.display?.exact === true);
}

// ── Product events ──────────────────────────────────────────────────────────

/** EventsMetricsPage's EVENTS_PANEL by environment: each (environment, event) its own row, so a row names its app. */
export const EVENTS_BY_ENV_PANEL: Panel = {
  id: "product-events-catalog-by-env",
  title: "Product events by environment",
  kind: "sql",
  signal: "",
  series: [],
  sql:
    "SELECT EnvId AS env, EventName AS event, count() AS events, uniqExact(UserId) AS users, toUnixTimestamp(max(Timestamp)) AS last_seen FROM product_events " +
    "WHERE Timestamp >= {from:DateTime64(9)} AND Timestamp < {to:DateTime64(9)} GROUP BY env, event ORDER BY events DESC LIMIT 500",
};

/** The panel's LIMIT: a full answer may leave events out. */
export const EVENTS_BY_ENV_LIMIT = 500;

export interface AppEventRow {
  app: BlendedApp;
  event: string;
  events: number | null;
  users: number | null;
  lastSeen: number | null;
}

/**
 * EVENTS_BY_ENV_PANEL's answer as one row per app and event: an app's
 * environments added together (the scope's: one under a named environment),
 * busiest first. Only the app's own product events (`product.<name>`) are
 * kept, as on the one-app page; a row of an environment no shown app owns is
 * dropped. Users add across environments: a person seen in two environments
 * of one app counts twice, which the page says.
 */
export function appEventRows(result: PanelResult | undefined, byEnvId: ReadonlyMap<string, BlendedApp>): AppEventRow[] {
  if (!result) return [];
  const at = (name: string) => result.columns.indexOf(name);
  const merged = new Map<string, AppEventRow>();
  for (const row of result.rows) {
    const num = (name: string) => {
      const i = at(name);
      return i >= 0 ? (row.values[i] ?? null) : null;
    };
    const event = row.group.event ?? "";
    const app = byEnvId.get(row.group.env ?? "");
    if (!app || !event.startsWith("product.")) continue;
    const key = `${app.app}|${event}`;
    const prev = merged.get(key);
    const add = (a: number | null, b: number | null) => (a === null ? b : b === null ? a : a + b);
    const lastSeen = num("last_seen");
    merged.set(key, {
      app,
      event,
      events: add(prev?.events ?? null, num("events")),
      users: add(prev?.users ?? null, num("users")),
      lastSeen: prev?.lastSeen === null || prev?.lastSeen === undefined ? lastSeen : lastSeen === null ? prev.lastSeen : Math.max(prev.lastSeen, lastSeen),
    });
  }
  return [...merged.values()].sort((a, b) => (b.events ?? -1) - (a.events ?? -1) || a.event.localeCompare(b.event));
}
