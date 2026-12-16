// Copyright (c) 2026 Reliant Labs

/**
 * A SET's GetProjectCost answer (hooks/appSet.tsx): every member's cost read
 * and added up into the one-app shape, so the Usage page renders it unchanged.
 *
 *   amounts   summed under the optional-money contract (projectUsageModel.ts):
 *             a member whose figure is absent makes the sum a lower bound,
 *             none measured is absent. The basis is kept: one basis is
 *             itself; mixed bases are the least settled of them (an invoiced
 *             month plus an estimated one is an estimate).
 *   rows      daily rows and drivers concatenated, each environment id the
 *             set's merged one (the roster's), each workload named as the
 *             set shows it (`app/name` only on a collision); a driver's share
 *             is of the set's list total.
 */

import { create } from "@bufbuild/protobuf";
import type { Timestamp } from "@bufbuild/protobuf/wkt";

import { GetProjectCostResponseSchema, type GetProjectCostResponse, type ProjectCostAmount, type ProjectCostDriver, type ProjectCostForecast } from "@/gen/controlplane/services/billing/v1/billing_pb";

import { appOfEnvId, canonicalEnvId, collidingNames, qualify, type AppSetValue } from "./appSet";
import type { MemberResult } from "./appSetQueries";

/** Least settled first: a sum takes the first of these any measured part has. */
const BASIS_ORDER = ["not_measured", "not_billed", "list", "estimated", "invoiced"];

function weakestBasis(bases: readonly string[]): string {
  const known = bases.filter(Boolean);
  if (known.length === 0) return "";
  if (new Set(known).size === 1) return known[0]!;
  const rank = (basis: string) => (BASIS_ORDER.includes(basis) ? BASIS_ORDER.indexOf(basis) : -1);
  return known.reduce((weakest, basis) => (rank(basis) < rank(weakest) ? basis : weakest));
}

/** `amounts` summed; undefined when no member has the figure at all. */
export function sumCostAmounts(amounts: readonly (ProjectCostAmount | undefined)[]): ProjectCostAmount | undefined {
  const present = amounts.filter((amount): amount is ProjectCostAmount => !!amount);
  if (present.length === 0) return undefined;
  const measured = present.filter((amount) => amount.usdNanos !== undefined);
  const first = present[0]!;
  return {
    ...first,
    usdNanos: measured.length > 0 ? measured.reduce((sum, amount) => sum + amount.usdNanos!, 0n) : undefined,
    basis: weakestBasis((measured.length > 0 ? measured : present).map((amount) => amount.basis)),
    // A member that has no figure, or one that is itself a floor, leaves the sum a floor.
    lowerBound: measured.length > 0 && (measured.length < amounts.length || measured.some((amount) => amount.lowerBound)),
    unpricedDimensions: [...new Set(present.flatMap((amount) => amount.unpricedDimensions))],
    allocated: present.some((amount) => amount.allocated),
  };
}

function sumOptional(values: readonly (bigint | undefined)[]): bigint | undefined {
  return values.length > 0 && values.every((value) => value !== undefined) ? values.reduce<bigint>((sum, value) => sum + value!, 0n) : undefined;
}

function sumForecasts(forecasts: readonly (ProjectCostForecast | undefined)[]): ProjectCostForecast | undefined {
  const present = forecasts.filter((forecast): forecast is ProjectCostForecast => !!forecast);
  if (present.length === 0) return undefined;
  const withAmount = present.filter((forecast) => forecast.amount?.usdNanos !== undefined);
  const first = present[0]!;
  if (withAmount.length === 0) return first;
  const methods = new Set(withAmount.map((forecast) => forecast.method));
  return {
    ...first,
    amount: sumCostAmounts(forecasts.map((forecast) => forecast?.amount)),
    // The range is a range of the whole only when every member gave one.
    lowUsdNanos: withAmount.length === forecasts.length ? sumOptional(withAmount.map((forecast) => forecast.lowUsdNanos)) : undefined,
    highUsdNanos: withAmount.length === forecasts.length ? sumOptional(withAmount.map((forecast) => forecast.highUsdNanos)) : undefined,
    method: methods.size === 1 ? [...methods][0]! : "",
    measuredHours: Math.min(...withAmount.map((forecast) => forecast.measuredHours)),
    unavailableReason: "",
    list: sumCostAmounts(forecasts.map((forecast) => forecast?.list)),
  };
}

const ms = (ts: Timestamp | undefined) => (ts ? Number(ts.seconds) * 1000 + ts.nanos / 1e6 : 0);

/**
 * The order the server lists one app's drivers in (control-plane
 * internal/orgcosts/project.go): list cost, highest first, an unpriced one
 * last; then environment id; then deployment id. A set's list is in the same.
 */
export function serverDriverOrder(a: ProjectCostDriver, b: ProjectCostDriver): number {
  const cost = (driver: ProjectCostDriver) => driver.list?.usdNanos ?? -1n;
  if (cost(a) !== cost(b)) return cost(b) > cost(a) ? 1 : -1;
  if (a.environmentId !== b.environmentId) return a.environmentId < b.environmentId ? -1 : 1;
  return a.deploymentId < b.deploymentId ? -1 : a.deploymentId > b.deploymentId ? 1 : 0;
}

/** The members' answers as one (module comment); the one answer as is. */
export function mergeProjectCosts(set: AppSetValue | null, results: readonly MemberResult<GetProjectCostResponse>[]): GetProjectCostResponse {
  if (results.length === 0) return create(GetProjectCostResponseSchema);
  if (results.length === 1 || !set) return results[0]!.data;
  const answers = results.map(({ data }) => data);
  const first = answers[0]!;
  const env = (id: string) => canonicalEnvId(set, id);

  const drivers = results.flatMap(({ app, data }) => data.drivers.map((driver) => ({ app: appOfEnvId(set, driver.environmentId) ?? app, driver })));
  const local = collidingNames(drivers, (item) => item.app, (item) => item.driver.deploymentName);
  const monthToDateList = sumCostAmounts(answers.map((answer) => answer.monthToDateList));
  const listTotal = monthToDateList?.usdNanos ?? drivers.reduce((sum, { driver }) => sum + (driver.list?.usdNanos ?? 0n), 0n);
  const mergedDrivers: ProjectCostDriver[] = drivers
    .map(({ app, driver }) => ({
      ...driver,
      deploymentName: driver.deploymentName ? qualify(set, "workloads", app, driver.deploymentName, local) : driver.deploymentName,
      environmentId: env(driver.environmentId),
      share: listTotal > 0n && driver.list?.usdNanos !== undefined ? Number(driver.list.usdNanos) / Number(listTotal) : 0,
    }))
    .sort(serverDriverOrder);

  const byTime = (pick: (answer: GetProjectCostResponse) => Timestamp | undefined, newest: boolean) =>
    answers.map(pick).reduce<Timestamp | undefined>((best, ts) => (ts && (!best || (newest ? ms(ts) > ms(best) : ms(ts) < ms(best))) ? ts : best), undefined);

  return {
    ...first,
    generatedAt: byTime((answer) => answer.generatedAt, true),
    // Measured as far as every member is.
    measuredThrough: byTime((answer) => answer.measuredThrough, false),
    monthToDate: sumCostAmounts(answers.map((answer) => answer.monthToDate)),
    monthToDateList,
    samePointLastPeriod: sumCostAmounts(answers.map((answer) => answer.samePointLastPeriod)),
    forecast: sumForecasts(answers.map((answer) => answer.forecast)),
    lastPeriod: sumCostAmounts(answers.map((answer) => answer.lastPeriod)),
    daily: answers.flatMap((answer) => answer.daily.map((day) => ({ ...day, environmentId: env(day.environmentId) }))),
    drivers: mergedDrivers,
    allowances: answers.flatMap((answer) => answer.allowances),
    caps: answers.flatMap((answer) => answer.caps),
    coverage: answers.flatMap((answer) => answer.coverage),
    allowanceShare: sumCostAmounts(answers.map((answer) => answer.allowanceShare)),
    last24h: sumCostAmounts(answers.map((answer) => answer.last24h)),
    lastPeriodDaily: answers.flatMap((answer) => answer.lastPeriodDaily.map((day) => ({ ...day, environmentId: env(day.environmentId) }))),
  };
}
