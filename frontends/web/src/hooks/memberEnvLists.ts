// Copyright (c) 2026 Reliant Labs

/**
 * A list read per ENVIRONMENT (an environment's databases, its buckets) over
 * a set (hooks/appSet.tsx). The set's environment `prod` is every member's
 * `prod`, and its synthetic id is never sent: the read is made once per member
 * environment and the answers are one list, each item named as the set shows
 * it (`app/name` only where two members use the name) and knowing the member
 * environment and the name it is read by there.
 *
 * Outside a set, and for a member's own environment id, the list is the one
 * environment's, so a one-app page reads exactly what it always read.
 */

import { useMemo } from "react";
import type { UseQueryResult } from "@tanstack/react-query";

import { appOfEnvId, collidingNames, expandEnvIds, isMergedEnvId, qualifyBy, useAppSet, type AppSetValue } from "./appSet";

/** One item of a set's environment: where it is read, and the name the set shows. */
export interface MemberEnvItem<I> {
  /** The member environment the item is read in (a real id). */
  environmentId: string;
  /** Its app; undefined outside a set. */
  app: string | undefined;
  /** The name its own environment knows it by: what every read sends. */
  name: string;
  /** The name the page shows: `name`, or `app/name` on a collision. */
  shown: string;
  item: I;
}

const NO_OWNERS: ReadonlyMap<string, ReadonlySet<string>> = new Map();

/** The member environment ids a set's environment id stands for; null for any other id (read it as is). */
export function useMemberEnvIds(environmentId: string | null | undefined): string[] | null {
  const set = useAppSet();
  return useMemo(() => (set && environmentId && isMergedEnvId(environmentId) ? expandEnvIds(set, [environmentId]) : null), [set, environmentId]);
}

/** `lists` (one per member environment) as one list, named as the set shows them (module comment). */
export function memberEnvItems<I>(set: AppSetValue | null, lists: readonly { environmentId: string; items: readonly I[] }[], nameOf: (item: I) => string): MemberEnvItem<I>[] {
  const flat = lists.flatMap(({ environmentId, items }) => items.map((item) => ({ environmentId, app: appOfEnvId(set, environmentId), name: nameOf(item), item })));
  const local = collidingNames(flat, (entry) => entry.app, (entry) => entry.name);
  return flat.map((entry) => ({ ...entry, shown: set ? qualifyBy(NO_OWNERS, entry.app, entry.name, local) : entry.name }));
}

/**
 * How a fan-out stands, read like one query: answered once no member's read
 * is still loading (a member that fails costs only its own items), failed
 * only when every member failed.
 */
export interface MemberEnvRead<T> {
  answers: { environmentId: string; data: T }[] | undefined;
  error: Error | null;
  isLoading: boolean;
  isFetching: boolean;
  refetch: () => void;
}

export function settleMemberReads<T>(environmentIds: readonly string[], results: readonly UseQueryResult<T, Error>[]): MemberEnvRead<T> {
  // A read that is not running (answered, failed, or not allowed yet: no reader) holds nothing back.
  const settled = results.every((result) => !result.isLoading);
  const errors = results.map((result) => result.error).filter((error): error is Error => !!error);
  const error = results.length > 0 && errors.length === results.length ? errors[0]! : null;
  return {
    answers: settled && !error ? results.flatMap((result, index) => (result.data !== undefined ? [{ environmentId: environmentIds[index]!, data: result.data }] : [])) : undefined,
    error,
    isLoading: !settled,
    isFetching: results.some((result) => result.isFetching),
    refetch: () => {
      for (const result of results) void result.refetch();
    },
  };
}
