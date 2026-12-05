// Copyright (c) 2026 Reliant Labs

/**
 * The org's sent emails whose thread needs a response (GtmItem
 * needs_response: the newest reply, not an auto-reply, is newer than our
 * newest message and than any "no response needed"), across campaigns,
 * newest reply first. The Needs response page lists them; the Overview
 * counts them.
 *
 * ListItems has no needs_response filter yet, so both read SENT items and
 * filter here, each with a bound on what it reads: every GTM write
 * invalidates every GtmService read, and an unbounded walk of the sent
 * items would be repeated on each one.
 *   - The Overview reads one page (useNeedsResponseFirstPage): a count of
 *     "N+" when there are more sent items than that page holds.
 *   - The Needs response page reads at most INBOX_MAX_PAGES pages
 *     (useNeedsResponse), and says when it stopped short.
 *
 * TODO(N8): N8 adds a needs_response filter to ListItems. Once it lands, ask
 * for `needsResponse: true` in both reads instead of every sent item, and
 * drop the client-side filter and the caps.
 */

import { useEffect, useMemo } from "react";

import { GtmItemStatus, type GtmItem } from "@/gen/reliant/v1/gtm_pb";
import { useListItems, useListItemsInfinite } from "@/hooks/gtm-service-hooks_gen";

import { useGtmOrgId } from "../shared/GtmShell";
import { tsMs } from "../shared/ui";

/** The items that need a response, newest reply first (then newest sent). */
export function needsResponseItems(items: readonly GtmItem[]): GtmItem[] {
  return items
    .filter((i) => i.needsResponse && i.status === GtmItemStatus.SENT)
    .sort((a, b) => tsMs(b.lastInboundAt) - tsMs(a.lastInboundAt) || tsMs(b.sentAt) - tsMs(a.sentAt));
}

/** Sent items per page, for both reads. */
export const NEEDS_RESPONSE_PAGE_SIZE = 200;
/** How many pages of sent items the Needs response page reads before it says the list may be incomplete. */
export const INBOX_MAX_PAGES = 5;

export interface NeedsResponse {
  items: GtmItem[];
  loading: boolean;
  failed: boolean;
  /** More sent items exist than were read: the list may be missing some. */
  incomplete: boolean;
  refetch: () => void;
}

/** The Overview's read: the first page of sent items only. */
export function useNeedsResponseFirstPage(): NeedsResponse {
  const orgId = useGtmOrgId();
  const q = useListItems({ orgId, status: GtmItemStatus.SENT, pageSize: NEEDS_RESPONSE_PAGE_SIZE }, { enabled: !!orgId });
  const page = q.data?.items;
  const items = useMemo(() => needsResponseItems(page ?? []), [page]);
  return { items, loading: q.isPending, failed: q.isError, incomplete: !!q.data?.nextPageToken, refetch: () => void q.refetch() };
}

/** The Needs response page's read: up to INBOX_MAX_PAGES pages of sent items, fetched one after another. */
export function useNeedsResponse(): NeedsResponse {
  const orgId = useGtmOrgId();
  // maxPages bounds what an invalidation refetches as well as what is kept.
  const q = useListItemsInfinite({ orgId, status: GtmItemStatus.SENT, pageSize: NEEDS_RESPONSE_PAGE_SIZE }, { enabled: !!orgId, maxPages: INBOX_MAX_PAGES });
  const pages = q.data?.pages;
  const read = pages?.length ?? 0;
  const { hasNextPage, isFetchingNextPage, isError, fetchNextPage } = q;
  useEffect(() => {
    if (hasNextPage && !isFetchingNextPage && !isError && read < INBOX_MAX_PAGES) void fetchNextPage();
  }, [hasNextPage, isFetchingNextPage, isError, read, fetchNextPage]);
  const items = useMemo(() => needsResponseItems((pages ?? []).flatMap((p) => p.items)), [pages]);
  return {
    items,
    // Still reading the pages under the cap: the list is not settled yet.
    loading: q.isPending || (!!hasNextPage && read < INBOX_MAX_PAGES && !isError),
    failed: q.isError,
    incomplete: !!hasNextPage && read >= INBOX_MAX_PAGES,
    refetch: () => void q.refetch(),
  };
}
