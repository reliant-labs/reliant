// Copyright (c) 2026 Reliant Labs

/** Every item a ListItems filter matches, its pages fetched one after another: a page that lists all of a person's work never stops at the first page. */

import { useEffect, useMemo } from "react";

import type { GtmItem, ListItemsRequest } from "@/gen/reliant/v1/gtm_pb";
import { useListItemsInfinite } from "@/hooks/gtm-service-hooks_gen";

import { useGtmOrgId } from "./GtmShell";

type ItemsFilter = Partial<Pick<ListItemsRequest, "status" | "needsResponse" | "sendInDoubt" | "forMe" | "pageSize">>;

export interface AllItems {
  items: GtmItem[];
  loading: boolean;
  failed: boolean;
  /** More matching items exist than were read. */
  incomplete: boolean;
  /** The server does not know the filter: an item came back that `matches` refuses, or `forMe` was not confirmed. `items` is then empty. */
  unfiltered: boolean;
  refetch: () => void;
}

interface AllItemsOptions {
  /** False: read nothing yet. */
  enabled?: boolean;
  /** What every item the filter matches looks like. An API server older than the filter ignores it and lists everything. */
  matches?: (item: GtmItem) => boolean;
}

export function useAllItems(filter: ItemsFilter, { enabled = true, matches }: AllItemsOptions = {}): AllItems {
  const orgId = useGtmOrgId();
  const q = useListItemsInfinite({ orgId, ...filter }, { enabled: !!orgId && enabled });
  const pages = q.data?.pages;
  const all = useMemo(() => (pages ?? []).flatMap((p) => p.items), [pages]);
  const unfiltered = (!!matches && !all.every(matches)) || (!!filter.forMe && !!pages && !pages.every((p) => p.forMe));
  const { hasNextPage, isFetchingNextPage, isError, fetchNextPage } = q;
  useEffect(() => {
    if (hasNextPage && !isFetchingNextPage && !isError && !unfiltered) void fetchNextPage();
  }, [hasNextPage, isFetchingNextPage, isError, unfiltered, fetchNextPage, pages]);
  const items = useMemo(() => (unfiltered ? [] : all), [unfiltered, all]);
  return {
    items,
    loading: q.isPending || (!!hasNextPage && !isError && !unfiltered),
    failed: q.isError,
    incomplete: !!hasNextPage,
    unfiltered,
    refetch: () => void q.refetch(),
  };
}
