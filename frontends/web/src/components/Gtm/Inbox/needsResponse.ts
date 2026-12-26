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

import { useMemo } from "react";

import { GtmItemStatus, type GtmItem } from "@/gen/reliant/v1/gtm_pb";
import { useListItems } from "@/hooks/gtm-service-hooks_gen";

import { useAllItems, type AllItems } from "../shared/allItems";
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

/** The Overview's read: the first page of the person's own matching items only. A page the server did not confirm is theirs has failed. */
export function useNeedsResponseFirstPage(): Omit<AllItems, "unfiltered"> {
  const orgId = useGtmOrgId();
  const q = useListItems({ orgId, status: GtmItemStatus.SENT, needsResponse: true, forMe: true, pageSize: NEEDS_RESPONSE_PAGE_SIZE }, { enabled: !!orgId });
  const everyones = q.data?.forMe === false;
  const page = everyones ? undefined : q.data?.items;
  const items = useMemo(() => needsResponseItems(page ?? []), [page]);
  return { items, loading: q.isPending, failed: q.isError || everyones, incomplete: !!q.data?.nextPageToken, refetch: () => void q.refetch() };
}

/** The Needs response page's read: every matching page, fetched one after another; `forMe` the person's own (ShowFilter). */
export function useNeedsResponse(forMe: boolean): AllItems {
  const all = useAllItems({ status: GtmItemStatus.SENT, needsResponse: true, forMe, pageSize: NEEDS_RESPONSE_PAGE_SIZE });
  const items = useMemo(() => needsResponseItems(all.items), [all.items]);
  return { ...all, items };
}
