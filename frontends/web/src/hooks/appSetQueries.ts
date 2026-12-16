// Copyright (c) 2026 Reliant Labs

/**
 * Reads over a SET of apps (appSet.tsx) where the backend has no plural read:
 * the one-app query per member, merged into the one-app answer's shape.
 *
 *   const runs = useSetQuery(useAppsOf(project), (app) => deployRunsQuery(app), mergeRuns);
 *
 * The result is a query result (data, isLoading, error, refetch…): the page
 * that read one app's answer reads the set's unchanged. Each member's query is
 * the one-app hook's own cache entry, so a member page opened next is warm.
 *
 * It also says which members are missing from the answer (failedApps,
 * pendingApps): a set that shows some members' items must never pass for the
 * whole set (Console/consoleAppSet.tsx AppSetNotices says so on the page).
 */

import { useMemo } from "react";
import { skipToken, useQueries, useQuery, type QueryKey, type UseQueryOptions, type UseQueryResult } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";

/** One member's answer. */
export interface MemberResult<T> {
  app: string;
  data: T;
}

/**
 * Why a member's answer is not one: `denied`, the person may not read that
 * app; `failed`, anything else (it did not answer, it errored).
 */
export type MemberFailure = "denied" | "failed";

/** What a set's read says beyond a query result: the members its answer is missing. */
export interface SetCoverage {
  /** Members whose read failed (an error, or an answer `failureOf` calls one), in the set's order: their items are missing. */
  failedApps: string[];
  /** Of failedApps, those refused for want of access. */
  deniedApps: string[];
  /** Members with no answer yet (still fetching), in the set's order. */
  pendingApps: string[];
  /** Refetch only the failed members. */
  refetchFailed: () => Promise<void>;
}

/** A set's read: the one-app query result, and which members it is missing (SetCoverage). */
export type SetQueryResult<R> = UseQueryResult<R, Error> & SetCoverage;

/** How an error reads as a member failure. */
export function memberFailureOf(error: unknown): MemberFailure {
  const code = ConnectError.from(error).code;
  return code === Code.PermissionDenied || code === Code.Unauthenticated ? "denied" : "failed";
}

/**
 * The set's answer: `merge` over the members that answered. Loading while any
 * member has no answer yet; failed only when every member failed (a member
 * that fails costs only its own items, and is named in failedApps); refetch
 * refetches every member, refetchFailed the failed ones. `failureOf` says
 * when an ANSWER is a failure (a read that resolves its errors into data, as
 * the live view does): that member is failed, and still passed to `merge`.
 */
export function useSetQuery<T, R>(
  apps: readonly string[],
  optionsFor: (app: string) => UseQueryOptions<T, Error, T, QueryKey>,
  merge: (results: MemberResult<T>[]) => R,
  { enabled = true, failureOf }: { enabled?: boolean; failureOf?: (data: T) => MemberFailure | null } = {},
): SetQueryResult<R> {
  const results = useQueries({
    queries: apps.map((app) => {
      const options = optionsFor(app);
      return { ...options, enabled: enabled && (options.enabled ?? true) };
    }),
  });
  // react-query's results are new objects each render: key the merge on what they carry.
  const key = results.map((result) => `${result.dataUpdatedAt}:${result.errorUpdatedAt}:${result.status}:${result.fetchStatus}`).join(",");
  return useMemo(() => {
    const answered: MemberResult<T>[] = [];
    const failedApps: string[] = [];
    const deniedApps: string[] = [];
    const pendingApps: string[] = [];
    const failedIndexes: number[] = [];
    results.forEach((result, index) => {
      const app = apps[index]!;
      if (result.data !== undefined) answered.push({ app, data: result.data });
      // A failed refresh over an answer keeps the answer (it is shown); only a member with none is missing.
      const failure = result.data !== undefined ? (failureOf?.(result.data) ?? null) : result.error ? memberFailureOf(result.error) : null;
      if (failure) {
        failedApps.push(app);
        failedIndexes.push(index);
        if (failure === "denied") deniedApps.push(app);
      } else if (enabled && result.data === undefined && result.fetchStatus === "fetching") {
        pendingApps.push(app);
      }
    });
    const isLoading = enabled && results.some((result) => result.isLoading);
    const errors = results.map((result) => result.error).filter((error): error is Error => !!error);
    const error = results.length > 0 && errors.length === results.length ? errors[0]! : null;
    const data = answered.length > 0 || (!isLoading && results.length > 0 && !error) ? merge(answered) : undefined;
    const refetch = async () => {
      await Promise.all(results.map((result) => result.refetch({ cancelRefetch: false })));
      return undefined as never;
    };
    const refetchFailed = async () => {
      await Promise.all(failedIndexes.map((index) => results[index]!.refetch({ cancelRefetch: false })));
    };
    return {
      data,
      error,
      isError: !!error,
      isLoading: isLoading && answered.length === 0,
      isPending: data === undefined && !error,
      isFetching: results.some((result) => result.isFetching),
      isSuccess: data !== undefined && !error,
      isRefetching: results.some((result) => result.isRefetching),
      status: error ? "error" : data !== undefined ? "success" : "pending",
      fetchStatus: results.some((result) => result.isFetching) ? "fetching" : "idle",
      dataUpdatedAt: Math.max(0, ...results.map((result) => result.dataUpdatedAt)),
      errorUpdatedAt: Math.max(0, ...results.map((result) => result.errorUpdatedAt)),
      refetch,
      failedApps,
      deniedApps,
      pendingApps,
      refetchFailed,
    } as unknown as SetQueryResult<R>;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key, apps, enabled, merge, failureOf]);
}

/** The disabled stand-in for the one-app query while there is not exactly one app: no request is built. */
const NO_APP_QUERY = { queryKey: ["app-set", "no-single-app"] as const, queryFn: skipToken, enabled: false } as const;

/**
 * The one-app query for a single app, else the set's answer merged into the
 * same shape: the hook a one-app read becomes. Both are always called (the
 * hooks rule); the unused one is disabled, and the one-app options are built
 * only for exactly one app (never for an empty name). `merge` must be stable
 * (module level or memoised).
 */
export function useOneOrSet<T>(
  apps: readonly string[],
  optionsFor: (app: string) => UseQueryOptions<T, Error, T, QueryKey>,
  merge: (results: MemberResult<T>[]) => T,
): UseQueryResult<T, Error> {
  const several = apps.length > 1;
  const single = apps.length === 1 ? apps[0]! : null;
  const oneOptions = single !== null ? optionsFor(single) : null;
  const one = useQuery<T, Error, T, QueryKey>(
    oneOptions ? { ...oneOptions, enabled: oneOptions.enabled ?? true } : (NO_APP_QUERY as unknown as UseQueryOptions<T, Error, T, QueryKey>),
  );
  const set = useSetQuery(apps, optionsFor, merge, { enabled: several });
  return several ? set : one;
}
