// Copyright (c) 2026 Reliant Labs

/**
 * Pure reading of ListOrganizationUsage grouped by project
 * (ORGANIZATION_USAGE_GROUP_BY_PROJECT) for the aggregate Usage page
 * (UsageAggregatePage.tsx).
 *
 * The backend splits each hosted category by the environment's project
 * (group_key is the project's name), so each project's figure is the
 * server's: this file only keeps the selected projects' points and adds a
 * project's points of one period together, as the response's partition rule
 * allows ("summing over group_key reproduces the category's total"). Managed
 * LLM, sandboxes and observability are metered per organization and carry no
 * project: they are the org-level line, never split across projects. Amounts
 * of different bases (settled charges, list equivalents) are never added
 * together; the hosted categories are all list equivalents.
 *
 * The optional-money contract holds: a project with no measured point has no
 * figure (never $0), and unpriced dimensions make a sum a lower bound.
 */

import type { OrganizationUsage, OrganizationUsagePoint, OrganizationUsageRequest } from "@/services/controlPlane/observability/organizationUsageApi";

import type { AggregateTotal } from "../Console/aggregate/AggregatePage";
import type { SeveralApp } from "../Console/severalProjects";
import {
  categoryAmount,
  categoryLabel,
  completenessOf,
  coverageOf,
  formatUsd,
  sumAmounts,
  usageWindow,
  utcMonthStart,
  type Amount,
  type CategoryAmount,
} from "../Observability/Dashboards/organizationUsageModel";

/** The categories metered per environment, and so per project. */
export const HOSTED_CATEGORIES = ["hosted_apps", "databases", "static_hosting", "hosted_other"] as const;
export type HostedCategory = (typeof HOSTED_CATEGORIES)[number];

/** The categories metered per organization: no point of theirs names a project. */
export const ORG_LEVEL_CATEGORIES = ["managed_llm", "machines", "observability"] as const;

const isHosted = (category: string): category is HostedCategory => (HOSTED_CATEGORIES as readonly string[]).includes(category);

// ── The period ──────────────────────────────────────────────────────────────

export type UsagePeriod = "month" | "last-month" | "30d" | "90d";

export const USAGE_PERIODS: { value: UsagePeriod; label: string }[] = [
  { value: "month", label: "This month" },
  { value: "last-month", label: "Last month" },
  { value: "30d", label: "30 days" },
  { value: "90d", label: "90 days" },
];

/** The default is the project page's own period: this month so far. */
export const DEFAULT_USAGE_PERIOD: UsagePeriod = "month";

export function usagePeriodOf(value: unknown): UsagePeriod {
  return USAGE_PERIODS.some((period) => period.value === value) ? (value as UsagePeriod) : DEFAULT_USAGE_PERIOD;
}

/** What the figures cover, after the scope: "this month so far". */
export function periodWords(period: UsagePeriod): string {
  return { month: "this month so far", "last-month": "last month", "30d": "the last 30 days", "90d": "the last 90 days" }[period];
}

/** The period as one ListOrganizationUsage read, grouped by project. */
export function periodRequest(orgId: string, period: UsagePeriod, nowMs: number): OrganizationUsageRequest {
  if (period === "month" || period === "last-month") {
    const offset = period === "month" ? 0 : -1;
    return { orgId, startMs: utcMonthStart(nowMs, offset), endMs: utcMonthStart(nowMs, offset + 1), granularity: "month", groupBy: "project" };
  }
  return { ...usageWindow(period, nowMs), orgId, groupBy: "project" };
}

// ── Projects ────────────────────────────────────────────────────────────────

export interface ProjectUsage {
  project: string;
  /** Every hosted category of the project summed; undefined when nothing was measured. */
  total: Amount | undefined;
  byCategory: Partial<Record<HostedCategory, Amount>>;
}

function usageOf(project: string, points: readonly OrganizationUsagePoint[]): ProjectUsage {
  const byCategory: Partial<Record<HostedCategory, Amount>> = {};
  for (const category of HOSTED_CATEGORIES) {
    const amount = sumAmounts(points.filter((point) => point.category === category));
    if (amount) byCategory[category] = amount;
  }
  return { project, total: sumAmounts(points), byCategory };
}

/** The selected projects' hosted usage, by project; a project with no point in the period is left out. */
export function projectUsage(usage: OrganizationUsage | undefined, apps: readonly SeveralApp[]): ReadonlyMap<string, ProjectUsage> {
  const selected = new Set(apps.map((app) => app.app));
  const points = new Map<string, OrganizationUsagePoint[]>();
  for (const point of usage?.points ?? []) {
    if (!isHosted(point.category) || !point.groupKey || !selected.has(point.groupKey)) continue;
    points.set(point.groupKey, [...(points.get(point.groupKey) ?? []), point]);
  }
  return new Map([...points].map(([project, list]) => [project, usageOf(project, list)]));
}

/** Highest cost first; projects with no figure last, in the order they came. */
export function rankByCost(apps: readonly SeveralApp[], rows: ReadonlyMap<string, ProjectUsage>): SeveralApp[] {
  return apps
    .map((app, index) => ({ app, index, nanos: rows.get(app.app)?.total?.nanos }))
    .sort((a, b) => {
      if (a.nanos === undefined || b.nanos === undefined) return a.nanos === undefined ? (b.nanos === undefined ? a.index - b.index : 1) : -1;
      return a.nanos > b.nanos ? -1 : a.nanos < b.nanos ? 1 : a.index - b.index;
    })
    .map(({ app }) => app);
}

/** "$1.20", "≥ $1.20" for a lower bound, "n/a" when nothing was measured. */
export function amountText(amount: Amount | undefined): string {
  if (!amount) return "n/a";
  return `${amount.unpricedDimensions.length > 0 ? "≥ " : ""}${formatUsd(amount.nanos)}`;
}

/**
 * The totals strip: the selected projects' hosting, at list price before
 * allowances, and its split by category. Each project's figure is the
 * server's; the strip adds the selected ones (the same partition the server
 * sums). Undefined when no selected project has a measured figure.
 */
export function usageTotals(rows: ReadonlyMap<string, ProjectUsage>): AggregateTotal[] | undefined {
  const all = [...rows.values()];
  const sum = (pick: (row: ProjectUsage) => Amount | undefined): Amount | undefined => {
    const amounts = all.map(pick).filter((amount): amount is Amount => amount !== undefined);
    if (amounts.length === 0) return undefined;
    return {
      nanos: amounts.reduce((total, amount) => total + amount.nanos, 0n),
      basis: "list_equivalent",
      unpricedDimensions: [...new Set(amounts.flatMap((amount) => amount.unpricedDimensions))].sort(),
    };
  };
  const total = sum((row) => row.total);
  if (!total) return undefined;
  return [
    { label: "Hosting, these projects", value: amountText(total) },
    ...HOSTED_CATEGORIES.flatMap((category) => {
      const amount = sum((row) => row.byCategory[category]);
      return amount ? [{ label: categoryLabel(category), value: amountText(amount) }] : [];
    }),
  ];
}

// ── The organization ────────────────────────────────────────────────────────

export interface OrgLevelLine {
  category: string;
  label: string;
  amount: CategoryAmount;
}

/** Managed LLM, sandboxes and observability: the org's alone, each on its own basis, never split across projects. */
export function orgLevelLines(usage: OrganizationUsage): OrgLevelLine[] {
  return ORG_LEVEL_CATEGORIES.map((category) => ({ category, label: categoryLabel(category), amount: categoryAmount(usage, category) }));
}

/** Hosted usage of no project (an environment no project owns): read only when the page shows every project. */
export function unattributedHosting(usage: OrganizationUsage): Amount | undefined {
  return sumAmounts(usage.points.filter((point) => isHosted(point.category) && !point.groupKey));
}

/** "$3.60 settled", "$0.11 at list price", or what keeps a category from having a figure. */
export function orgLevelText(amount: CategoryAmount): string {
  switch (amount.kind) {
    case "amount":
      return `${amount.unpricedDimensions.length > 0 ? "≥ " : ""}${formatUsd(amount.nanos)} ${amount.basis === "actual" ? "settled" : "at list price"}`;
    case "unpriced":
      return "measured, not priced";
    case "no-usage":
      return "no usage";
    case "unavailable":
      return "unavailable";
  }
}

/** Whether the hosted figures are complete: a partial or unread hosted source makes every project's figure a floor. */
export function hostedCompleteness(usage: OrganizationUsage): "complete" | "partial" | "unavailable" | "unknown" {
  return completenessOf(coverageOf(usage, "hosted_apps")?.completeness);
}
