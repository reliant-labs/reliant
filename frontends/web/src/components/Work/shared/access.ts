// Copyright (c) 2026 Reliant Labs

/**
 * Whether this org may see Tasks: the nav's Tasks row (ShellNavBody →
 * `NavCtx.features.tasks`) and every /tasks page (WorkShell) ask this one hook.
 *
 * The answer is the server's, WorkService.GetWorkAccess{org_id}. It fails
 * closed here too: while the org or the answer is loading, when either fails,
 * and when the tab names no org, Tasks is not enabled.
 */

import { QueryClientContext, useQuery } from "@tanstack/react-query";
import { useContext } from "react";

import { workServiceQueries } from "@/hooks/work-service-hooks_gen";
import { useOrgScope } from "@/lib/orgScope";
import { queryClient as appQueryClient } from "@/lib/query-client";

export interface WorkAccess {
  /** The server said yes for this org. False while loading, on error and on no. */
  enabled: boolean;
  /** No answer yet: the org is resolving or GetWorkAccess is in flight. */
  loading: boolean;
  /** The org asked about; null when the tab names none (then Tasks is off). */
  orgId: string | null;
}

const ACCESS_STALE_MS = 5 * 60_000;

/**
 * Tasks' gate for the tab's org. `ask: false` asks nothing and answers "not
 * enabled" (a nav with no Tasks row). Outside a QueryClientProvider (a nav
 * rendered on its own) it reads the app's one client, as useGtmAccess does.
 */
export function useWorkAccess({ ask = true }: { ask?: boolean } = {}): WorkAccess {
  const client = useContext(QueryClientContext) ?? appQueryClient;
  const org = useOrgScope();
  const orgId = org.ready ? org.orgId : null;
  const asking = ask && orgId !== null;
  const q = useQuery(
    workServiceQueries.getWorkAccess(
      { orgId: orgId ?? "" },
      { enabled: asking, staleTime: ACCESS_STALE_MS, refetchOnWindowFocus: false, meta: { silenceErrorToast: true } },
    ),
    client,
  );
  if (!ask) return { enabled: false, loading: false, orgId };
  const orgLoading = !org.ready && org.error === null;
  return {
    enabled: asking && q.isSuccess && q.data.enabled === true,
    loading: orgLoading || (asking && q.isPending),
    orgId,
  };
}
