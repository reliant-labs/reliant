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
  refetch: () => void;
}

export function useAllItems(filter: ItemsFilter): AllItems {
  const orgId = useGtmOrgId();
  const q = useListItemsInfinite({ orgId, ...filter }, { enabled: !!orgId });
  const pages = q.data?.pages;
  const { hasNextPage, isFetchingNextPage, isError, fetchNextPage } = q;
  useEffect(() => {
    if (hasNextPage && !isFetchingNextPage && !isError) void fetchNextPage();
  }, [hasNextPage, isFetchingNextPage, isError, fetchNextPage, pages]);
  const items = useMemo(() => (pages ?? []).flatMap((p) => p.items), [pages]);
  return {
    items,
    loading: q.isPending || (!!hasNextPage && !isError),
    failed: q.isError,
    incomplete: !!hasNextPage,
    refetch: () => void q.refetch(),
  };
}
