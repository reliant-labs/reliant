// Copyright (c) 2026 Reliant Labs

/**
 * ONE PAGED LIST OVER SEVERAL PAGED READS (a set of apps, hooks/appSet.tsx,
 * where the backend has no plural read): each member's list read page by page
 * with its own token, merged into one list in the order every member's list
 * already has (newest first, most severe first…), a page at a time.
 *
 * It is a k-way merge: a page takes the head that comes first among the
 * members' buffered rows, reading a member's next page only when its buffer
 * runs dry, so every row of a page is placed exactly as the full merged list
 * would place it and no member is read ahead of need. A row two members both
 * return (`idOf`: an org-wide event every member's feed carries) is listed
 * once. The cursor (each member's token and the rows read but not yet shown)
 * is the infinite query's page param, so "Show older" carries on where the
 * last page stopped and a refetch re-reads the pages from the start.
 */

import { useInfiniteQuery, type InfiniteData, type QueryClient, type QueryKey, type UseInfiniteQueryResult } from "@tanstack/react-query";

/** One member's paged read. */
export interface MergeStream<T> {
  /** What tells it apart in the key (its app, its request). */
  id: string;
  /** One page of it: `token` empty for the first; `next` empty after the last. */
  fetch: (token: string, context: { client: QueryClient; signal: AbortSignal }) => Promise<{ items: T[]; next: string }>;
}

interface StreamCursor<T> {
  token: string;
  buffer: T[];
  done: boolean;
}

/** Where a merged list stands between pages. */
export interface MergeCursor<T> {
  streams: StreamCursor<T>[];
  seen: string[];
}

/** One merged page: its rows, and where the next starts (null: the lists are read out). */
export interface MergedPage<T> {
  items: T[];
  cursor: MergeCursor<T> | null;
}

/** A member answering empty pages with a token forever stops being read after this many in a row. */
const MAX_EMPTY_PAGES = 5;

/** The page of `size` rows after `cursor`, reading members only as their buffers run dry. */
export async function mergePage<T>(
  streams: readonly MergeStream<T>[],
  cursor: MergeCursor<T>,
  size: number,
  before: (a: T, b: T) => boolean,
  idOf: ((item: T) => string) | undefined,
  context: { client: QueryClient; signal: AbortSignal },
): Promise<MergedPage<T>> {
  const state = cursor.streams.map((stream) => ({ ...stream, buffer: [...stream.buffer], empty: 0 }));
  const seen = new Set(cursor.seen);
  const items: T[] = [];
  const fill = async (index: number) => {
    const stream = state[index]!;
    while (stream.buffer.length === 0 && !stream.done) {
      const page = await streams[index]!.fetch(stream.token, context);
      stream.buffer = page.items;
      stream.token = page.next;
      stream.done = !page.next || (page.items.length === 0 && ++stream.empty >= MAX_EMPTY_PAGES);
    }
  };
  while (items.length < size) {
    await Promise.all(state.map((_, index) => fill(index)));
    let lead = -1;
    state.forEach((stream, index) => {
      if (stream.buffer.length > 0 && (lead < 0 || before(stream.buffer[0]!, state[lead]!.buffer[0]!))) lead = index;
    });
    if (lead < 0) break;
    const item = state[lead]!.buffer.shift()!;
    const id = idOf?.(item);
    if (id !== undefined) {
      if (seen.has(id)) continue;
      seen.add(id);
    }
    items.push(item);
  }
  const more = state.some((stream) => stream.buffer.length > 0 || !stream.done);
  return {
    items,
    cursor: more ? { streams: state.map(({ token, buffer, done }) => ({ token, buffer, done })), seen: [...seen] } : null,
  };
}

/**
 * The merged list of `streams` as an infinite query of `size`-row pages
 * (module comment), `select`ed into the shape the one-app read's pages have.
 * `queryKey` must name every stream's request (it is the cache entry).
 */
export function useMergedInfinite<T, P>({
  queryKey,
  streams,
  size,
  before,
  idOf,
  enabled,
  staleTime,
  retry,
  retryDelay,
  page,
}: {
  queryKey: QueryKey;
  streams: readonly MergeStream<T>[];
  size: number;
  before: (a: T, b: T) => boolean;
  idOf?: (item: T) => string;
  enabled: boolean;
  staleTime?: number;
  retry?: (failures: number, error: Error) => boolean;
  retryDelay?: (attempt: number, error: Error) => number;
  /** One merged page in the one-app read's page shape. */
  page: (items: T[], more: boolean) => P;
}): UseInfiniteQueryResult<InfiniteData<P, MergeCursor<T>>, Error> {
  const initial: MergeCursor<T> = { streams: streams.map(() => ({ token: "", buffer: [], done: false })), seen: [] };
  return useInfiniteQuery({
    queryKey,
    queryFn: ({ pageParam, signal, client }) => mergePage(streams, pageParam, size, before, idOf, { client, signal }),
    initialPageParam: initial,
    getNextPageParam: (last: MergedPage<T>) => last.cursor ?? undefined,
    enabled: enabled && streams.length > 0,
    staleTime,
    retry,
    retryDelay,
    select: (data: InfiniteData<MergedPage<T>, MergeCursor<T>>) => ({ ...data, pages: data.pages.map((p) => page(p.items, !!p.cursor)) }),
  });
}
