// Copyright (c) 2026 Reliant Labs

/**
 * Usage across several apps, BLENDED (dev-docs/design/group-console.md): the
 * one-app Usage page (ProjectUsagePage.tsx) over every shown app at once.
 *
 *   headline     month to date, the forecast and last month, each the sum of
 *                the shown apps' own figures, its basis said (one basis, or
 *                the bases it mixes); an app whose figure is absent (not
 *                measured, or not read) makes the sum a lower bound, never
 *                $0, and nothing measured is "n/a" (projectUsageModel.ts)
 *   by day       one chart of every app's days by category
 *   by app       each app's month at list price, tagged; by category beside it
 *   drivers      every app's workloads in one list, costliest first, tagged,
 *                each one's share of the shown apps' list price together
 *
 * There is no multi-app cost read: each app's GetProjectCost is read by its
 * own probe (useFanOut), only for the shown apps.
 */

import { useMemo } from "react";

import Card from "@/components/forge-ui/card";
import Link from "@/components/forge-ui/link";
import type { GetProjectCostResponse, ProjectCostDriver } from "@/gen/controlplane/services/billing/v1/billing_pb";
import { useObservabilityOrg } from "@/hooks/observability-queries";
import { useProjectCost } from "@/hooks/organization-usage-queries";
import { settingsPath } from "@/lib/paths";
import { cn } from "@/lib/utils";

import { AppTag, BlendHeader, blendTagged, useBlendScope, useFanOut, type BlendedPageProps } from "../Console/blend";
import { consolePath } from "../Console/paths";
import type { SeveralApp } from "../Console/severalProjects";
import { UPlotChart } from "../Observability/charts/UPlotChart";
import { aggregateAmountText, projectDaily, sumProjectAmounts, type AggregateAmount } from "./projectUsageModel";
import { BASIS_LABEL, Breakdown, CATEGORY_COLOR, categoryLabel, DriversTable, Figure, formatDay, usd } from "./ProjectUsagePage";

/** One app's cost read, memoised for useFanOut. */
export interface AppCost {
  data: GetProjectCostResponse | undefined;
  loading: boolean;
  error: unknown;
}

function useAppCost(app: SeveralApp): AppCost {
  const org = useObservabilityOrg();
  const cost = useProjectCost(org.orgId, app.app);
  const error = cost.error && !cost.data ? cost.error : null;
  return useMemo(() => ({ data: cost.data, loading: cost.isLoading, error }), [cost.data, cost.isLoading, error]);
}

/** A summed figure's basis in words: the one basis, or the ones it adds. */
function basisWords(sum: { bases: string[]; nanos: bigint | undefined }): string | undefined {
  if (sum.nanos === undefined) return undefined;
  if (sum.bases.length === 1) return BASIS_LABEL[sum.bases[0]!] ?? sum.bases[0];
  return `Adds ${sum.bases.map((basis) => (BASIS_LABEL[basis] ?? basis).split(" · ")[0]!.toLowerCase()).join(" and ")} figures`;
}

const dollarsOf = (nanos: bigint | undefined) => (nanos === undefined ? null : Number(nanos) / 1e9);

export function UsageBlendedPage(props: BlendedPageProps) {
  const scope = useBlendScope(props);
  const tagged = blendTagged(scope);
  const fan = useFanOut(scope.shown, useAppCost, { page: props.page });
  const answered = scope.shown.flatMap((app) => {
    const data = fan.results.get(app.app)?.data;
    return data ? [{ app, data }] : [];
  });
  const unread = scope.shown.filter((app) => !!fan.results.get(app.app)?.error);
  const loading = scope.shown.some((app) => !fan.results.has(app.app) || fan.results.get(app.app)!.loading);

  const view = useMemo(() => {
    // An app not read yet (or whose read failed) is an absent figure: the sums say so.
    const each = <T,>(pick: (data: GetProjectCostResponse) => T | undefined) => scope.shown.map((app) => {
      const data = fan.results.get(app.app)?.data;
      return data ? pick(data) : undefined;
    });
    const monthToDate = sumProjectAmounts(each((data) => data.monthToDate));
    const forecast = sumProjectAmounts(each((data) => data.forecast?.amount));
    const lastPeriod = sumProjectAmounts(each((data) => data.lastPeriod));
    const bands = each((data) => data.forecast);
    const band = bands.every((f) => f?.lowUsdNanos !== undefined && f?.highUsdNanos !== undefined)
      ? { low: bands.reduce((total, f) => total + f!.lowUsdNanos!, 0n), high: bands.reduce((total, f) => total + f!.highUsdNanos!, 0n) }
      : null;
    const daily = projectDaily(scope.shown.flatMap((app) => fan.results.get(app.app)?.data?.daily ?? []));
    const byApp: [SeveralApp, AggregateAmount][] = scope.shown.map((app) => {
      const data = fan.results.get(app.app)?.data;
      return [app, data ? projectDaily(data.daily).total : { nanos: undefined, lowerBound: false }];
    });
    const drivers: { app: SeveralApp; driver: ProjectCostDriver }[] = scope.shown.flatMap((app) => (fan.results.get(app.app)?.data?.drivers ?? []).map((driver) => ({ app, driver })));
    const nanosOf = (d: ProjectCostDriver) => d.list?.usdNanos;
    drivers.sort((a, b) => {
      const x = nanosOf(a.driver);
      const y = nanosOf(b.driver);
      if (x === undefined || y === undefined) return x === undefined ? (y === undefined ? 0 : 1) : -1;
      return x > y ? -1 : x < y ? 1 : 0;
    });
    return { monthToDate, forecast, lastPeriod, band, daily, byApp, drivers };
  }, [scope.shown, fan.results]);

  const { monthToDate, forecast, lastPeriod, band, daily, byApp, drivers } = view;
  const categories = daily.categories.map((c, i) => ({ label: categoryLabel(c.category), values: c.values, color: CATEGORY_COLOR[i % CATEGORY_COLOR.length]! }));
  const listTotal = daily.total;
  const appOfDriver = new Map(drivers.map(({ app, driver }) => [driver, app]));
  const envName = (id: string) => {
    for (const app of scope.shown) {
      const env = fan.results.get(app.app)?.data?.drivers.find((d) => d.environmentId === id);
      if (env?.environmentName) return env.environmentName;
    }
    return id;
  };
  const total = listTotal.nanos;

  return (
    <div className="min-w-0 space-y-4" data-testid="usage-blended">
      <BlendHeader title="Usage" scope={scope} meta={<span className="text-ui text-ink-muted">This month</span>} />
      {fan.probes}
      {scope.shown.length === 0 ? null : loading && answered.length === 0 ? (
        <div className="h-64 animate-pulse rounded-xl border border-border bg-surface motion-reduce:animate-none" aria-label="Loading usage" />
      ) : (
        <>
          {unread.length > 0 && (
            <p className="text-meta text-ink-muted" data-testid="usage-unread">
              {`Costs could not be read for ${unread.map((app) => app.name).join(", ")}: the sums below leave them out and read as "at least".`}
            </p>
          )}
          <div className="grid gap-4 md:grid-cols-3" data-testid="usage-headline">
            <Figure title="This month so far" figure={aggregateAmountText(monthToDate)} detail={basisWords(monthToDate)} big />
            <Figure
              title="Forecast for the month"
              figure={aggregateAmountText(forecast)}
              detail={forecast.nanos === undefined ? "Not enough measured hours yet" : band && !forecast.lowerBound ? `Likely ${usd(dollarsOf(band.low))} to ${usd(dollarsOf(band.high))}` : basisWords(forecast)}
            />
            <Figure title="Last month" figure={aggregateAmountText(lastPeriod)} detail={basisWords(lastPeriod) ?? ""} />
          </div>

          <Card padding="none" className="min-w-0" data-testid="usage-daily">
            <div className="flex flex-wrap items-baseline justify-between gap-2 px-4 pt-3">
              <h2 className="text-section text-ink">By day</h2>
              <span className="text-meta text-ink-muted" data-testid="usage-daily-total">
                At list price, before allowances · {listTotal.nanos === undefined ? "nothing measured yet" : `${aggregateAmountText(listTotal)} so far`}
              </span>
            </div>
            <div className="px-2 pb-3 pt-2">
              {daily.days.length === 0 ? (
                <p className="px-2 py-8 text-center text-meta text-ink-muted" data-testid="usage-none">
                  No hosted usage recorded this month yet in these apps.
                </p>
              ) : daily.days.length === 1 ? (
                <p className="px-2 py-8 text-center text-ui text-ink" data-testid="usage-one-day">
                  {formatDay(daily.days[0]!)}: <span className="font-semibold tabular-nums">{aggregateAmountText(listTotal)}</span>
                  <span className="block text-meta text-ink-muted">The daily chart starts once a second day is recorded.</span>
                </p>
              ) : (
                <UPlotChart height={200} timestamps={daily.days} series={categories} unit="" label="Daily cost of these apps by category" bars area="stacked" />
              )}
            </div>
          </Card>

          {/* One app is all of the total: no "By app" split, the categories take the row. */}
          <div className={cn("grid gap-4", tagged && "lg:grid-cols-2")}>
            {tagged && (
              <Breakdown
                title="By app"
                rows={byApp.map(([app, value]) => ({ key: app.app, label: <AppTag app={app} href={consolePath(app.app, props.page)} />, value }))}
                total={total}
                testId="usage-by-app"
              />
            )}
            <Breakdown title="By category" rows={daily.byCategory.map(([c, v]) => ({ key: c, label: categoryLabel(c), value: v }))} total={total} testId="usage-by-category" />
          </div>

          {drivers.length > 0 && (
            <DriversTable
              drivers={drivers.map(({ driver }) => driver)}
              envName={envName}
              appOf={
                tagged
                  ? (driver) => {
                      const app = appOfDriver.get(driver);
                      return app ? <AppTag app={app} /> : null;
                    }
                  : undefined
              }
              shareOf={(driver) => (total && driver.list?.usdNanos !== undefined ? Number(driver.list.usdNanos) / Number(total) : 0)}
            />
          )}
        </>
      )}
      <p className="text-meta text-ink-muted" data-testid="usage-org-note">
        AI and machine time are billed to the org — see{" "}
        <Link href={settingsPath("billing")} className="no-color text-primary-ink hover:underline">
          Settings › Billing
        </Link>
        .
      </p>
    </div>
  );
}
