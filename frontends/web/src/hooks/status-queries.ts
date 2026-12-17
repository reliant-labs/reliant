// Copyright (c) 2026 Reliant Labs

/**
 * React Query reads and writes for Observability › Uptime & Status page
 * (StatusService), on its generated hooks (hooks/controlplane/
 * status-service-hooks_gen.ts). Every call runs on its QueryClient's
 * transport: a TransportScope's (the demo's fixture pack), else the app's.
 *
 * Writes go through `useStatusWrite`, which calls statusServiceMutations: the
 * rpc, then on success the same invalidation the generated hooks do (every
 * StatusService read, so the page, the list and the open incident all show
 * the new revision). It catches the failure for the surface that made it
 * (an inline message beside the form, never a toast), and on a revision
 * conflict refetches, so the incident the reader retries on is the current
 * one.
 */

import { useCallback, useMemo, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";

import { statusServiceKeys, statusServiceMutations, useGetStatusPage, useListStatusIncidentsInfinite } from "@/hooks/controlplane/status-service-hooks_gen";
import { obsRetry, obsRetryDelay } from "@/services/controlPlane/observability/errors";
import { describeStatusError, statusErrorKind } from "@/components/Forge/Observability/StatusPage/statusModel";

/** An answer that will not change on a retry (not declared, not here, not allowed, not served) is never retried. */
export function statusRetry(failureCount: number, error: unknown): boolean {
  if (statusErrorKind(error) !== "unavailable") return false;
  return obsRetry(failureCount, error);
}

const READ = { staleTime: 30_000, retry: statusRetry, retryDelay: obsRetryDelay, meta: { silenceErrorToast: true } } as const;

/** One environment's declared page: its components, open incidents and what the caller may do. */
export function useStatusPage(environmentId: string | null) {
  return useGetStatusPage({ environmentId: environmentId ?? "" }, { ...READ, enabled: !!environmentId });
}

/** The environment's incidents, newest started first; resolved ones too with `includeResolved`. */
export function useStatusIncidents(environmentId: string | null, includeResolved: boolean, enabled = true) {
  return useListStatusIncidentsInfinite(
    { environmentId: environmentId ?? "", includeResolved },
    {
      ...READ,
      enabled: !!environmentId && enabled,
      select: (data) => ({ incidents: data.pages.flatMap((page) => page.incidents), nextPageToken: data.pages.at(-1)?.nextPageToken ?? "" }),
    }
  );
}

export type StatusWriteCalls = ReturnType<typeof statusServiceMutations>;

/**
 * Run one StatusService write. Resolves with its answer, or null when it
 * failed; `error` then says why in the page's words. On a revision conflict
 * every StatusService read is refetched before `error` is set, so the next
 * attempt reads the current revision.
 */
export function useStatusWrite() {
  const queryClient = useQueryClient();
  const calls = useMemo(() => statusServiceMutations(queryClient), [queryClient]);
  const [error, setError] = useState<string | null>(null);
  const [pending, setPending] = useState(false);

  const run = useCallback(
    async <T,>(call: (calls: StatusWriteCalls) => Promise<T>): Promise<T | null> => {
      setPending(true);
      setError(null);
      try {
        return await call(calls);
      } catch (err) {
        if (statusErrorKind(err) === "conflict") await queryClient.invalidateQueries({ queryKey: statusServiceKeys.all });
        setError(describeStatusError(err));
        return null;
      } finally {
        setPending(false);
      }
    },
    [calls, queryClient]
  );

  const clearError = useCallback(() => setError(null), []);
  return { run, error, pending, clearError };
}
