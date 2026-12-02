// Copyright (c) 2026 Reliant Labs

/**
 * The org's sent emails whose thread needs a response (GtmItem
 * needs_response: the newest reply, not an auto-reply, is newer than our
 * newest message and than any "no response needed"), across campaigns,
 * newest reply first. The Needs response page lists them; the Overview
 * counts them.
 */

import { useEffect, useMemo } from "react";

import { GtmItemStatus, type GtmItem } from "@/gen/reliant/v1/gtm_pb";
import { useListItemsInfinite } from "@/hooks/gtm-service-hooks_gen";

import { useGtmOrgId } from "../shared/GtmShell";
import { tsMs } from "../shared/ui";

/** The items that need a response, newest reply first (then newest sent). */
export function needsResponseItems(items: readonly GtmItem[]): GtmItem[] {
  return items
    .filter((i) => i.needsResponse && i.status === GtmItemStatus.SENT)
    .sort((a, b) => tsMs(b.lastInboundAt) - tsMs(a.lastInboundAt) || tsMs(b.sentAt) - tsMs(a.sentAt));
}

const PAGE_SIZE = 500;
/** How many pages of sent items are read before the list says it may be incomplete. */
const MAX_PAGES = 10;

export interface NeedsResponse {
  items: GtmItem[];
  loading: boolean;
  failed: boolean;
  /** More sent items exist than were read: the list may be missing some. */
  incomplete: boolean;
  refetch: () => void;
}

/**
 * Every sent item, read page by page, filtered here.
 *
 * TODO(N8): N8 adds a needs_response filter to ListItems. Once it lands, ask
 * for `needsResponse: true` instead of reading every sent item, and drop the
 * client-side filter and the page cap.
 */
export function useNeedsResponse(): NeedsResponse {
  const orgId = useGtmOrgId();
  const q = useListItemsInfinite({ orgId, status: GtmItemStatus.SENT, pageSize: PAGE_SIZE }, { enabled: !!orgId });
  const pages = q.data?.pages;
  const read = pages?.length ?? 0;
  const { hasNextPage, isFetchingNextPage, isError, fetchNextPage } = q;
  useEffect(() => {
    if (hasNextPage && !isFetchingNextPage && !isError && read < MAX_PAGES) void fetchNextPage();
  }, [hasNextPage, isFetchingNextPage, isError, read, fetchNextPage]);
  const items = useMemo(() => needsResponseItems((pages ?? []).flatMap((p) => p.items)), [pages]);
  return {
    items,
    loading: q.isPending,
    failed: q.isError,
    incomplete: !!hasNextPage,
    refetch: () => void q.refetch(),
  };
}
