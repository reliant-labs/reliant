// Copyright (c) 2026 Reliant Labs

/**
 * Usage across several projects: the console's aggregate page for `usage`
 * (Console/aggregate/registry.ts). ONE ListOrganizationUsage read for the
 * period, grouped by project (ORGANIZATION_USAGE_GROUP_BY_PROJECT): the
 * backend splits each hosted category by the environment's project, so every
 * project's figure is the server's, and the page keeps the selected projects'
 * rows (usageAggregateModel.ts). A row per project, highest cost first, opens
 * that project's Usage page.
 *
 * Managed LLM, sandboxes and observability are metered per organization and
 * carry no project: they are one "Org-level (not per project)" line under the
 * table, never split across projects. Every hosted figure is at list price
 * before allowances; an absent figure is "n/a", never $0.
 *
 * One project's page also forecasts the month and lists its days and its
 * costliest workloads, which are not summed here: the subtitle says so. Billing
 * refuses a credential bound to environments (PermissionDenied), and the
 * page says so rather than show part of a bill.
 */

import { createContext, useContext, useMemo, type ReactNode } from "react";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { Code, ConnectError } from "@connectrpc/connect";
import { Info, Lock, RefreshCw } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Link from "@/components/forge-ui/link";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import { useObservabilityOrg } from "@/hooks/observability-queries";
import { useOrganizationUsage } from "@/hooks/organization-usage-queries";
import { settingsPath } from "@/lib/paths";
import type { OrganizationUsage } from "@/services/controlPlane/observability/organizationUsageApi";

import { AggregatePage, ProjectBreakdown, type BreakdownColumn, type ProjectAccess } from "../Console/aggregate/AggregatePage";
import { Cell, DASH, projectsWord, SegmentedControl } from "../Console/aggregate/AggregateTable";
import type { AggregatePageProps } from "../Console/aggregate/registry";
import type { SeveralApp } from "../Console/severalProjects";
import { categoryLabel } from "../Observability/Dashboards/organizationUsageModel";
import { StateFrame } from "../Observability/ObsStates";
import {
  amountText,
  DEFAULT_USAGE_PERIOD,
  HOSTED_CATEGORIES,
  hostedCompleteness,
  orgLevelLines,
  orgLevelText,
  periodRequest,
  periodWords,
  projectUsage,
  rankByCost,
  unattributedHosting,
  USAGE_PERIODS,
  usagePeriodOf,
  usageTotals,
  type ProjectUsage,
  type UsagePeriod,
} from "./usageAggregateModel";

const RowsContext = createContext<ReadonlyMap<string, ProjectUsage>>(new Map());

/** A project's cost in nanodollars, for sorting: null with no priced figure. */
const nanosOf = (amount: { nanos: bigint } | undefined): number | null => (amount ? Number(amount.nanos) : null);

function columnsOf(rows: ReadonlyMap<string, ProjectUsage>): BreakdownColumn[] {
  return [
    { header: "Total", align: "end", sortValue: (project) => nanosOf(rows.get(project.app)?.total) },
    ...HOSTED_CATEGORIES.map(
      (category): BreakdownColumn => ({ header: categoryLabel(category), align: "end", sortValue: (project) => nanosOf(rows.get(project.app)?.byCategory[category]) }),
    ),
  ];
}

function accessOfRow(rows: ReadonlyMap<string, ProjectUsage>) {
  return (project: SeveralApp): ProjectAccess => (rows.has(project.app) ? "ok" : "no-data");
}

/** Whether billing refused the reader: no billing:read in the org, or a credential bound to environments. */
function deniedBilling(error: unknown): boolean {
  return error instanceof ConnectError && (error.code === Code.PermissionDenied || error.code === Code.Unauthenticated);
}

/** The aggregate Usage page: the period's hosting per project, and the org-level line. */
export function UsageAggregatePage({ page, apps, mode }: AggregatePageProps) {
  const search = useSearch({ strict: false }) as { period?: string };
  const navigate = useNavigate();
  const period = usagePeriodOf(search.period);
  const setPeriod = (next: UsagePeriod) =>
    void navigate({ to: ".", search: (prev: Record<string, unknown>) => ({ ...prev, period: next === DEFAULT_USAGE_PERIOD ? undefined : next }), replace: true } as never);

  const org = useObservabilityOrg();
  // The window is fixed when the period is picked: a re-render keeps one cache key.
  const request = useMemo(() => (org.orgId ? periodRequest(org.orgId, period, Date.now()) : null), [org.orgId, period]);
  const usage = useOrganizationUsage(request);
  const rows = useMemo(() => projectUsage(usage.data, apps), [usage.data, apps]);
  const ranked = useMemo(() => rankByCost(apps, rows), [apps, rows]);
  const columns = useMemo(() => columnsOf(rows), [rows]);
  const totals = useMemo(() => usageTotals(rows), [rows]);

  return (
    <AggregatePage
      title="Usage"
      mode={mode}
      count={apps.length}
      coverage={`hosting at list price before allowances, ${periodWords(period)}`}
      more="One project's page shows its daily cost, its forecast for the month and what costs the most."
      actions={<SegmentedControl<UsagePeriod> label="Period" testId="usage-aggregate-period" value={period} options={USAGE_PERIODS} onChange={setPeriod} />}
      testId="usage-aggregate"
    >
      <UsageState usage={usage}>
        {(data) => (
          <>
            {hostedCompleteness(data) !== "complete" && (
              <Note testId="usage-aggregate-partial">Hosted usage is still being measured for part of this period: each figure is what was measured so far.</Note>
            )}
            <RowsContext.Provider value={rows}>
              <ProjectBreakdown
                projects={ranked}
                page={page}
                columns={columns}
                Cells={UsageCells}
                accessOf={accessOfRow(rows)}
                rowTestId={(project) => `usage-aggregate-row-${project.key}`}
                total={
                  totals && (
                    <>
                      <Cell align="end" className="font-semibold" value={totals.total} testId="usage-aggregate-total" />
                      {HOSTED_CATEGORIES.map((category) => (
                        <Cell key={category} align="end" className="font-semibold" value={totals.byCategory[category] ?? DASH} />
                      ))}
                    </>
                  )
                }
                totalSub={`${projectsWord(rows.size)} measured`}
                foldLabel={(n) => `${projectsWord(n)} with no hosted usage ${periodWords(period)}`}
              />
            </RowsContext.Provider>
            <OrgLevel usage={data} showUnattributed={mode === "all"} />
          </>
        )}
      </UsageState>
    </AggregatePage>
  );
}

function UsageCells({ project }: { project: SeveralApp }) {
  const rows = useContext(RowsContext);
  const row = rows.get(project.app);
  if (!row) return null;
  const measured = (category: (typeof HOSTED_CATEGORIES)[number]) => row.points.some((point) => point.category === category);
  return (
    <>
      <Cell align="end" className="font-medium" value={row.total ? amountText(row.total) : "measured, not priced"} testId={`usage-aggregate-total-${project.app}`} />
      {HOSTED_CATEGORIES.map((category) => (
        <Cell
          key={category}
          align="end"
          value={row.byCategory[category] ? amountText(row.byCategory[category]) : measured(category) ? <span className="text-ink-muted">measured, not priced</span> : DASH}
        />
      ))}
    </>
  );
}

/** Managed LLM, sandboxes and observability: the org's alone, one quiet line under the table, each on its own basis. */
function OrgLevel({ usage, showUnattributed }: { usage: OrganizationUsage; showUnattributed: boolean }) {
  const lines = orgLevelLines(usage);
  const unattributed = showUnattributed ? unattributedHosting(usage) : undefined;
  return (
    <p className="flex flex-wrap items-baseline gap-x-4 gap-y-1 px-3 text-ui text-ink-muted" data-testid="usage-aggregate-org-level">
      <span className="font-medium text-ink">Org-level (not per project)</span>
      {lines.map((line) => (
        <span key={line.category} data-testid={`usage-aggregate-org-${line.category}`}>
          {line.label} <span className="tabular-nums text-ink">{orgLevelText(line.amount)}</span>
        </span>
      ))}
      {unattributed && (
        <span data-testid="usage-aggregate-org-unattributed">
          Hosting in no project <span className="tabular-nums text-ink">{amountText(unattributed)}</span>
        </span>
      )}
      <Link href={settingsPath("billing")} className="no-color ml-auto text-ui text-primary-ink hover:underline">
        Settings › Billing
      </Link>
    </p>
  );
}

interface UsageRead {
  data: OrganizationUsage | undefined;
  error: unknown;
  isFetching: boolean;
  refetch: () => unknown;
}

function UsageState({ usage, children }: { usage: UsageRead; children: (data: OrganizationUsage) => ReactNode }) {
  if (usage.error && !usage.data) {
    if (deniedBilling(usage.error)) {
      return (
        <StateFrame testId="usage-aggregate-denied" icon={<Lock className="h-4 w-4" />} title="You can't read this organization's usage">
          <p>
            Usage and cost need the <code className="font-mono text-ink">billing:read</code> grant in the organization. A credential bound to some environments can't read
            the bill. An organization admin can give it to you.
          </p>
        </StateFrame>
      );
    }
    return (
      <StateFrame testId="usage-aggregate-error" icon={<Info className="h-4 w-4" />} title="Couldn't read these projects' usage">
        <p>The control plane did not answer.</p>
        <Button variant="outline" size="sm" className="mt-3" onClick={() => void usage.refetch()} disabled={usage.isFetching} data-testid="usage-aggregate-retry">
          <RefreshCw className="size-3.5" aria-hidden="true" />
          Retry
        </Button>
      </StateFrame>
    );
  }
  if (!usage.data) {
    return (
      <div aria-busy="true" aria-label="Loading" data-testid="usage-aggregate-loading">
        <SkeletonLoader variant="table-row" count={4} />
      </div>
    );
  }
  return <>{children(usage.data)}</>;
}

function Note({ children, testId }: { children: ReactNode; testId: string }) {
  return (
    <p className="flex items-center gap-2 text-meta text-ink-muted" data-testid={testId}>
      <Info className="size-3.5 shrink-0" aria-hidden="true" />
      {children}
    </p>
  );
}
