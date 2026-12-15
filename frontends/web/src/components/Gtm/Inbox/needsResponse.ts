// Copyright (c) 2026 Reliant Labs

/**
 * The org's sent emails whose thread needs a response (GtmItem
 * needs_response: the newest reply, not an auto-reply, is newer than our
 * newest message and than any "no response needed"), across campaigns,
 * newest reply first. The Needs response page lists them; the Overview
 * counts them.
 *
 * Both reads use ListItems' needs_response filter. The Overview reads only
 * the first page, showing "N+" when more matching items exist. The Needs
 * response page fetches every page of matching items.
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

/** Matching items per page, for both reads. */
export const NEEDS_RESPONSE_PAGE_SIZE = 200;

export interface NeedsResponse {
  items: GtmItem[];
  loading: boolean;
  failed: boolean;
  /** More matching items exist than were read. */
  incomplete: boolean;
  refetch: () => void;
}

/** The Overview's read: the first page of matching items only. */
export function useNeedsResponseFirstPage(): NeedsResponse {
  const orgId = useGtmOrgId();
  const q = useListItems({ orgId, status: GtmItemStatus.SENT, needsResponse: true, pageSize: NEEDS_RESPONSE_PAGE_SIZE }, { enabled: !!orgId });
  const page = q.data?.items;
  const items = useMemo(() => needsResponseItems(page ?? []), [page]);
  return { items, loading: q.isPending, failed: q.isError, incomplete: !!q.data?.nextPageToken, refetch: () => void q.refetch() };
}

/** The Needs response page's read: every matching page, fetched one after another. */
export function useNeedsResponse(): NeedsResponse {
  const orgId = useGtmOrgId();
  const q = useListItemsInfinite({ orgId, status: GtmItemStatus.SENT, needsResponse: true, pageSize: NEEDS_RESPONSE_PAGE_SIZE }, { enabled: !!orgId });
  const pages = q.data?.pages;
  const { hasNextPage, isFetchingNextPage, isError, fetchNextPage } = q;
  useEffect(() => {
    if (hasNextPage && !isFetchingNextPage && !isError) void fetchNextPage();
  }, [hasNextPage, isFetchingNextPage, isError, fetchNextPage, pages]);
  const items = useMemo(() => needsResponseItems((pages ?? []).flatMap((p) => p.items)), [pages]);
  return {
    items,
    loading: q.isPending || (!!hasNextPage && !isError),
    failed: q.isError,
    incomplete: !!hasNextPage,
    refetch: () => void q.refetch(),
  };
}
