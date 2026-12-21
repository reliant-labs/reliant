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

import {
  statusServiceKeys,
  statusServiceMutations,
  useGetStatusPage,
  useListStatusIncidentsInfinite,
  useListStatusMaintenanceInfinite,
} from "@/hooks/controlplane/status-service-hooks_gen";
import { obsRetry, obsRetryDelay } from "@/services/controlPlane/observability/errors";
import { describeStatusError, statusErrorKind, type StatusErrorKind, type StatusWriteSubject } from "@/components/Forge/Observability/StatusPage/statusModel";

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

/** The environment's maintenance windows, newest start first: not over and not cancelled, and every other with `includePast`. */
export function useStatusMaintenance(environmentId: string | null, includePast: boolean, enabled = true) {
  return useListStatusMaintenanceInfinite(
    { environmentId: environmentId ?? "", includePast },
    {
      ...READ,
      enabled: !!environmentId && enabled,
      select: (data) => ({ maintenance: data.pages.flatMap((page) => page.maintenance), nextPageToken: data.pages.at(-1)?.nextPageToken ?? "" }),
    }
  );
}

export type StatusWriteCalls = ReturnType<typeof statusServiceMutations>;

/**
 * Run one StatusService write. Resolves with its answer, or null when it
 * failed; `error` then says why in the page's words (naming `subject`, the
 * incident or the maintenance window it was about), and `errorKind` what it
 * means. When the read was stale (a revision conflict; a window that started
 * meanwhile) every StatusService read is refetched before `error` is set, so
 * the next attempt reads the current revision.
 */
export function useStatusWrite(subject: StatusWriteSubject = "incident") {
  const queryClient = useQueryClient();
  const calls = useMemo(() => statusServiceMutations(queryClient), [queryClient]);
  const [failure, setFailure] = useState<{ message: string; kind: StatusErrorKind } | null>(null);
  const [pending, setPending] = useState(false);

  const run = useCallback(
    async <T,>(call: (calls: StatusWriteCalls) => Promise<T>): Promise<T | null> => {
      setPending(true);
      setFailure(null);
      try {
        return await call(calls);
      } catch (err) {
        const kind = statusErrorKind(err);
        if (kind === "conflict" || kind === "started") await queryClient.invalidateQueries({ queryKey: statusServiceKeys.all });
        setFailure({ message: describeStatusError(err, subject), kind });
        return null;
      } finally {
        setPending(false);
      }
    },
    [calls, queryClient, subject]
  );

  const clearError = useCallback(() => setFailure(null), []);
  return { run, error: failure?.message ?? null, errorKind: failure?.kind ?? null, pending, clearError };
}
