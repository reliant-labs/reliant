// Copyright (c) 2026 Reliant Labs

/**
 * How many tasks wait on the person, for the nav's Tasks row: the
 * `task_count` of ListWorkWaits' MINE scope. Not part of the Inbox's count.
 *
 * Asked only once the gate said yes. A write made in this tab re-reads it (the
 * generated hooks invalidate every WorkService read); what an agent or another
 * person did shows on the next focus, or within a minute while the tab is in
 * view.
 */

import { QueryClientContext, useQuery } from "@tanstack/react-query";
import { useContext } from "react";

import { WorkWaitScope } from "@/gen/reliant/v1/work_pb";
import { workServiceQueries } from "@/hooks/work-service-hooks_gen";
import { queryClient as appQueryClient } from "@/lib/query-client";

import type { WorkAccess } from "./access";

const COUNT_REFRESH_MS = 60_000;

export function useWorkWaitingCount(access: WorkAccess): number | undefined {
  const client = useContext(QueryClientContext) ?? appQueryClient;
  const orgId = access.enabled ? access.orgId : null;
  const q = useQuery(
    workServiceQueries.listWorkWaits(
      { orgId: orgId ?? "", scope: WorkWaitScope.MINE, pageSize: 1 },
      {
        enabled: orgId !== null,
        staleTime: COUNT_REFRESH_MS / 2,
        refetchInterval: COUNT_REFRESH_MS,
        refetchIntervalInBackground: false,
        refetchOnWindowFocus: true,
        meta: { silenceErrorToast: true },
      },
    ),
    client,
  );
  return orgId === null ? undefined : q.data?.taskCount;
}
