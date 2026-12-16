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
 */

import { useMemo } from "react";
import { useQueries, useQuery, type QueryKey, type UseQueryOptions, type UseQueryResult } from "@tanstack/react-query";

/** One member's answer. */
export interface MemberResult<T> {
  app: string;
  data: T;
}

/**
 * The set's answer: `merge` over the members that answered. Loading while any
 * member has no answer yet; failed only when every member failed (a member
 * that fails costs only its own items); refetch refetches every member.
 */
export function useSetQuery<T, R>(
  apps: readonly string[],
  optionsFor: (app: string) => UseQueryOptions<T, Error, T, QueryKey>,
  merge: (results: MemberResult<T>[]) => R,
  { enabled = true }: { enabled?: boolean } = {},
): UseQueryResult<R, Error> {
  const results = useQueries({
    queries: apps.map((app) => {
      const options = optionsFor(app);
      return { ...options, enabled: enabled && (options.enabled ?? true) };
    }),
  });
  // react-query's results are new objects each render: key the merge on what they carry.
  const key = results.map((result) => `${result.dataUpdatedAt}:${result.status}:${result.fetchStatus}`).join(",");
  return useMemo(() => {
    const answered: MemberResult<T>[] = [];
    results.forEach((result, index) => {
      if (result.data !== undefined) answered.push({ app: apps[index]!, data: result.data });
    });
    const isLoading = enabled && results.some((result) => result.isLoading);
    const errors = results.map((result) => result.error).filter((error): error is Error => !!error);
    const error = results.length > 0 && errors.length === results.length ? errors[0]! : null;
    const data = answered.length > 0 || (!isLoading && results.length > 0 && !error) ? merge(answered) : undefined;
    const refetch = async () => {
      await Promise.all(results.map((result) => result.refetch({ cancelRefetch: false })));
      return undefined as never;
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
    } as unknown as UseQueryResult<R, Error>;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key, apps, enabled, merge]);
}

/**
 * The one-app query for a single app, else the set's answer merged into the
 * same shape: the hook a one-app read becomes. Both are always called (the
 * hooks rule); the unused one is disabled. `merge` must be stable (module
 * level or memoised).
 */
export function useOneOrSet<T>(
  apps: readonly string[],
  optionsFor: (app: string) => UseQueryOptions<T, Error, T, QueryKey>,
  merge: (results: MemberResult<T>[]) => T,
): UseQueryResult<T, Error> {
  const several = apps.length > 1;
  const oneOptions = optionsFor(apps[0] ?? "");
  const one = useQuery({ ...oneOptions, enabled: !several && apps.length === 1 && (oneOptions.enabled ?? true) });
  const set = useSetQuery(apps, optionsFor, merge, { enabled: several });
  return several ? set : one;
}
