// Copyright (c) 2025 Reliant Labs

/**
 * The data browser's reads, as React Query hooks.
 *
 * Every DescribeDatabase and BrowseTable writes an audit row (and, in an
 * audited environment, an Activity entry with the reader's reason), so these
 * never refetch on their own: no window-focus refetch, no polling, and a
 * result stays fresh for a while. A reader who wants newer rows asks (the
 * grid's Refresh), and that is one more recorded read, on purpose.
 *
 * They are hand-written, not AppDatabaseService's generated hooks: every key
 * carries the reader session (principal and epoch), which
 * useReaderCacheCleanup("data-browser") evicts by, and each read checks that
 * reader before and after it runs; DescribeDatabase and BrowseTable leave the
 * audited confirmation (the reason) out of the key, and forge generates them
 * as writes (each records an audit row). The client is still the generated
 * hooks' one: `scopedClient` over the QueryClient the read runs on, so inside
 * a TransportScope (the tour's sample app, the preview) the read goes to the
 * scope's transport, and everywhere else to the app's.
 */

import { useMemo } from "react";
import { keepPreviousData, useQueries, useQuery, type QueryFunctionContext } from "@tanstack/react-query";

import { AppDatabaseService } from "@/gen/controlplane/services/app_database/v1/app_database_pb";
import { useAppSet } from "@/hooks/appSet";
import { memberEnvItems, settleMemberReads, useMemberEnvIds } from "@/hooks/memberEnvLists";
import { connectClient } from "@/lib/connect";
import { scopedClient } from "@/lib/transportScope";
import { createDataBrowserApi, type BrowsableDb, type BrowseInput, type DataAccessConfirmation } from "@/services/controlPlane/observability/appDatabaseApi";
import { dataBrowserRetry, dataBrowserRetryDelay } from "@/services/controlPlane/observability/errors";

import { useReaderSession, requireCurrentReader, type ReaderSession } from "../AuditedAccess/readerSession";

const BASE = ["data-browser"] as const;
const clientOf = scopedClient(AppDatabaseService, connectClient(AppDatabaseService));
/** The three reads, mapped to the browser's model, on the client the query's QueryClient resolves. */
const readsOf = (context: Pick<QueryFunctionContext, "client">) => createDataBrowserApi(clientOf(context));
async function forReader<T>(reader: ReaderSession, read: () => Promise<T>): Promise<T> {
  requireCurrentReader(reader);
  const result = await read();
  requireCurrentReader(reader);
  return result;
}
function readerRetry(reader: ReaderSession) {
  return (count: number, error: unknown) => {
    try { requireCurrentReader(reader); } catch { return false; }
    return dataBrowserRetry(count, error);
  };
}

const READ_OPTIONS = {
  retry: dataBrowserRetry,
  retryDelay: dataBrowserRetryDelay,
  refetchOnWindowFocus: false,
  refetchOnReconnect: false,
} as const;

function databasesQuery(reader: ReaderSession, environmentId: string | null) {
  return {
    queryKey: [...BASE, reader.principalId, reader.epoch, "databases", environmentId],
    queryFn: (context: QueryFunctionContext) => forReader(reader, () => readsOf(context).listBrowsableDatabases(environmentId!, { signal: context.signal })),
    enabled: !!environmentId && !!reader.principalId,
    staleTime: 60_000,
    ...READ_OPTIONS,
    retry: readerRetry(reader),
  };
}

export function useBrowsableDatabases(environmentId: string | null) {
  const reader = useReaderSession();
  return useQuery(databasesQuery(reader, environmentId));
}

/** Where a database the page shows is read: its environment and the name sent. */
export interface DatabaseTarget {
  environmentId: string;
  database: string;
}

/**
 * An environment's databases, as the browser reads them: useBrowsableDatabases
 * for one environment; for a set's environment (hooks/appSet.tsx) every member
 * environment's, as one list (memberEnvLists.ts), each named as the set shows
 * it. `targetOf` turns a shown name back into what a read sends.
 */
export function useEnvDatabases(environmentId: string) {
  const members = useMemberEnvIds(environmentId);
  const set = useAppSet();
  const reader = useReaderSession();
  const one = useBrowsableDatabases(members ? null : environmentId);
  const lists = useQueries({ queries: (members ?? []).map((id) => databasesQuery(reader, id)) });
  const read = settleMemberReads(members ?? [], lists);
  const answers = read.answers;
  const key = `${!!answers}:${lists.map((list) => list.dataUpdatedAt).join(",")}`;
  const merged = useMemo(() => {
    if (!members || !answers) return null;
    const items = memberEnvItems(set, answers.map(({ environmentId: id, data }) => ({ environmentId: id, items: data })), (db) => db.name);
    return {
      data: items.map((entry): BrowsableDb => ({ ...entry.item, name: entry.shown })),
      targets: new Map(items.map((entry): [string, DatabaseTarget] => [entry.shown, { environmentId: entry.environmentId, database: entry.name }])),
    };
    // `answers` is rebuilt per render; `key` changes when any member's answer does.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [set, members, key]);
  if (!members) return { ...one, targetOf: (shown: string): DatabaseTarget | null => ({ environmentId, database: shown }) };
  return {
    data: merged?.data,
    error: read.error,
    isFetching: read.isFetching,
    refetch: read.refetch,
    targetOf: (shown: string): DatabaseTarget | null => merged?.targets.get(shown) ?? null,
  };
}

/**
 * The tables of one database. `enabled` is false until the read may run: an
 * audited environment waits for its confirmation. The reason is not in the
 * key: changing it does not make the schema stale.
 */
export function useDescribeDatabase(environmentId: string, database: string | null, access: DataAccessConfirmation | undefined, enabled: boolean) {
  const reader = useReaderSession();
  return useQuery({
    queryKey: [...BASE, reader.principalId, reader.epoch, "describe", environmentId, database],
    queryFn: (context) => forReader(reader, () => readsOf(context).describeDatabase({ environmentId, database: database!, ...(access ? { access } : {}) }, { signal: context.signal })),
    enabled: enabled && !!database && !!reader.principalId,
    staleTime: 5 * 60_000,
    ...READ_OPTIONS,
    retry: readerRetry(reader),
  });
}

/** The request's identity, without the confirmation (which does not change what the rows are). */
function browseKey(input: BrowseInput, reader: ReaderSession) {
  const { access: _access, ...rest } = input;
  return [...BASE, reader.principalId, reader.epoch, "browse", rest] as const;
}

/** One page of one table. Paging keeps the previous page on screen until the next arrives. */
export function useBrowseTable(input: BrowseInput | null, options: { keepPrevious?: boolean } = {}) {
  const reader = useReaderSession();
  return useQuery({
    queryKey: input ? browseKey(input, reader) : [...BASE, reader.principalId, reader.epoch, "browse", null],
    queryFn: (context) => forReader(reader, () => readsOf(context).browseTable(input!, { signal: context.signal })),
    enabled: !!input && !!reader.principalId,
    staleTime: 60_000,
    placeholderData: options.keepPrevious ? keepPreviousData : undefined,
    ...READ_OPTIONS,
    retry: readerRetry(reader),
  });
}

/** A Related count: a `limit 1, count ESTIMATED` read, started through `gate` (at most a few at once). */
export function useRelatedCount(input: BrowseInput | null, gate: <T>(task: () => Promise<T>) => Promise<T>) {
  const reader = useReaderSession();
  return useQuery({
    queryKey: input ? browseKey(input, reader) : [...BASE, reader.principalId, reader.epoch, "browse", null],
    queryFn: (context) => gate(() => forReader(reader, () => readsOf(context).browseTable(input!, { signal: context.signal }))),
    enabled: !!input && !!reader.principalId,
    staleTime: 60_000,
    ...READ_OPTIONS,
    retry: readerRetry(reader),
  });
}
