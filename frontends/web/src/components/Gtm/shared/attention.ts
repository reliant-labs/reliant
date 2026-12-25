// Copyright (c) 2026 Reliant Labs

/**
 * How much of the org's GTM work waits on a person, for the nav's badges
 * (navConfig/items.tsx): GtmService.GetGtmAttention, counts only.
 *
 * Asked only once GTM's gate said yes (useGtmAccess): with no yes there are
 * no counts, never zeros. A write made in this tab re-reads them (the
 * generated hooks invalidate every GtmService read); what an agent or
 * another person did shows on the next focus, or within a minute while the
 * tab is in view.
 */

import { QueryClientContext, useQuery } from "@tanstack/react-query";
import { useContext } from "react";

import type { GetGtmAttentionResponse } from "@/gen/reliant/v1/gtm_attention_pb";
import { gtmServiceQueries } from "@/hooks/gtm-service-hooks_gen";
import { queryClient as appQueryClient } from "@/lib/query-client";

import type { GtmAccess } from "./access";

const ATTENTION_REFRESH_MS = 60_000;

export function useGtmAttention(access: GtmAccess): GetGtmAttentionResponse | undefined {
  const client = useContext(QueryClientContext) ?? appQueryClient;
  const orgId = access.enabled ? access.orgId : null;
  const q = useQuery(
    gtmServiceQueries.getGtmAttention(
      { orgId: orgId ?? "" },
      {
        enabled: orgId !== null,
        staleTime: ATTENTION_REFRESH_MS / 2,
        refetchInterval: ATTENTION_REFRESH_MS,
        refetchIntervalInBackground: false,
        refetchOnWindowFocus: true,
        meta: { silenceErrorToast: true },
      },
    ),
    client,
  );
  return orgId === null ? undefined : q.data;
}
