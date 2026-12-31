// Copyright (c) 2026 Reliant Labs

/**
 * How many tasks wait on the person, for the nav's Tasks row: the
 * `task_count` of ListWorkWaits' MINE scope at All projects, and within a
 * project the tasks of it that wait on them. Not part of the Inbox's count.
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
import { idsOfScope } from "@/lib/urlState/shellScope";
import { useShellScope } from "@/lib/urlState/shellScopeStore";
import { useAuthStore } from "@/store/authStore";

import type { WorkAccess } from "./access";
import { OPEN_CATEGORIES } from "./model";

const COUNT_REFRESH_MS = 60_000;

const COUNT_OPTIONS = {
  staleTime: COUNT_REFRESH_MS / 2,
  refetchInterval: COUNT_REFRESH_MS,
  refetchIntervalInBackground: false,
  refetchOnWindowFocus: true,
  meta: { silenceErrorToast: true },
} as const;

export function useWorkWaitingCount(access: WorkAccess): number | undefined {
  const client = useContext(QueryClientContext) ?? appQueryClient;
  const orgId = access.enabled ? access.orgId : null;
  const projectIds = idsOfScope(useShellScope());
  const selfId = useAuthStore((state) => state.user?.id ?? "");
  const narrowed = projectIds.length > 0;
  const everywhere = useQuery(
    workServiceQueries.listWorkWaits({ orgId: orgId ?? "", scope: WorkWaitScope.MINE, pageSize: 1 }, { ...COUNT_OPTIONS, enabled: orgId !== null && !narrowed }),
    client,
  );
  const here = useQuery(
    workServiceQueries.listWorkTasks(
      { orgId: orgId ?? "", projectIds, waitingOnUserId: selfId, categories: OPEN_CATEGORIES, pageSize: 1 },
      { ...COUNT_OPTIONS, enabled: orgId !== null && narrowed && !!selfId },
    ),
    client,
  );
  if (orgId === null) return undefined;
  return narrowed ? here.data?.totalCount : everywhere.data?.taskCount;
}
