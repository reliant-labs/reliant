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
 *
 * The page's publication (publish, unpublish, preview, its ledger) has its
 * own write, `usePublicationWrite`: a refusal comes back as what it MEANS
 * (publication.ts PublicationRefusal), never the server's prose, and any
 * failure re-reads the page, so the card the person decides on again is the
 * current one. Nothing is retried by itself.
 *
 * While the card's state changes by itself (published, not live yet; being
 * taken offline; a live page ageing towards "Status unavailable") the page
 * is re-read every few seconds, and only while the browser tab is visible
 * (React Query's refetchIntervalInBackground is off).
 */

import { useCallback, useEffect, useMemo, useState } from "react";
import { useQueries, useQueryClient } from "@tanstack/react-query";

import {
  statusServiceKeys,
  statusServiceMutations,
  statusServiceQueries,
  useGetStatusPage,
  useListStatusIncidentsInfinite,
  useListStatusMaintenanceInfinite,
  useListStatusRevisionsInfinite,
  usePreviewStatusPage,
} from "@/hooks/controlplane/status-service-hooks_gen";
import type { GetStatusPageResponse, StatusPagePublication } from "@/gen/controlplane/services/status/v1/status_pb";
import { useMembers } from "@/components/Settings/cloud/members/useMembers";
import { useActiveOrg } from "@/hooks/useOrgs";
import { obsRetry, obsRetryDelay } from "@/services/controlPlane/observability/errors";
import { describeStatusError, statusErrorKind, type StatusErrorKind, type StatusWriteSubject } from "@/components/Forge/Observability/StatusPage/statusModel";
import { canTargetDomain, isLive, isTransitional, publicationRefusal, publicationState, type PublicationRefusal } from "@/components/Forge/Observability/StatusPage/publication";

/** An answer that will not change on a retry (not declared, not here, not allowed, not served) is never retried. */
export function statusRetry(failureCount: number, error: unknown): boolean {
  if (statusErrorKind(error) !== "unavailable") return false;
  return obsRetry(failureCount, error);
}

const READ = { staleTime: 30_000, retry: statusRetry, retryDelay: obsRetryDelay, meta: { silenceErrorToast: true } } as const;

/** How often the page is re-read while its publication changes by itself, and while it is public (to see it age). */
export const PUBLICATION_FAST_POLL_MS = 5_000;
export const PUBLICATION_SLOW_POLL_MS = 60_000;

/** How often `data`'s page is re-read: fast while its publication is moving, slowly while public, else never by itself. */
export function publicationPollInterval(data: GetStatusPageResponse | undefined, now: number = Date.now()): number | false {
  if (!data?.publication) return false;
  const state = publicationState(data.publication, now);
  if (isTransitional(state)) return PUBLICATION_FAST_POLL_MS;
  return state.kind === "public" ? PUBLICATION_SLOW_POLL_MS : false;
}

/** One environment's declared page: its components, open incidents, publication and what the caller may do. */
export function useStatusPage(environmentId: string | null) {
  return useGetStatusPage(
    { environmentId: environmentId ?? "" },
    { ...READ, enabled: !!environmentId, refetchInterval: (query) => publicationPollInterval(query.state.data), refetchIntervalInBackground: false }
  );
}

/**
 * The current time, re-read every `intervalMs` while the tab is visible (and
 * at once when it becomes visible again), so a time-derived state (a page
 * ageing into "Status unavailable") changes on screen by itself.
 */
export function useVisibleNow(intervalMs = 15_000): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    let id: number | undefined;
    const start = () => {
      window.clearInterval(id);
      if (document.visibilityState === "hidden") return;
      setNow(Date.now());
      id = window.setInterval(() => setNow(Date.now()), intervalMs);
    };
    start();
    document.addEventListener("visibilitychange", start);
    return () => {
      window.clearInterval(id);
      document.removeEventListener("visibilitychange", start);
    };
  }, [intervalMs]);
  return now;
}

/** How often an open preview is re-read: the page's own headline says "Last known" after 2 minutes. */
export const PREVIEW_REFRESH_MS = 60_000;

/**
 * Exactly the page the publisher would write now (PreviewStatusPage: its
 * index.html, untouched). Read only while the preview is open, re-read every
 * minute while it is (and the tab is visible), never cached across openings
 * (a preview of an hour ago is not "now"), never retried.
 */
export function useStatusPagePreview(environmentId: string, open: boolean) {
  return usePreviewStatusPage(
    { environmentId },
    { enabled: open && !!environmentId, staleTime: 0, gcTime: 0, retry: false, refetchInterval: open ? PREVIEW_REFRESH_MS : false, refetchIntervalInBackground: false, meta: { silenceErrorToast: true } }
  );
}

/** The page's ledger, newest first: every publish, unpublish and written document. */
export function useStatusRevisions(environmentId: string, open: boolean) {
  return useListStatusRevisionsInfinite(
    { environmentId, pageSize: 50 },
    {
      enabled: open && !!environmentId,
      retry: false,
      meta: { silenceErrorToast: true },
      select: (data) => ({ revisions: data.pages.flatMap((page) => page.revisions), nextPageToken: data.pages.at(-1)?.nextPageToken ?? "" }),
    }
  );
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

/**
 * The emails of the active organization's members, by control-plane user id
 * (a publication's published_by, a ledger entry's actor_id). An id not in the
 * roster, or a roster not read (yet), has none: the page then leaves the name
 * out rather than showing an id.
 */
export function useMemberEmails(enabled = true): (userId: string) => string | null {
  const { activeOrgId } = useActiveOrg();
  const members = useMembers(enabled && activeOrgId ? activeOrgId : "");
  return useMemo(() => {
    const byId = new Map((members.data?.pages ?? []).flatMap((page) => page.members).map((member) => [member.userId, member.email] as const));
    return (userId: string) => (userId ? byId.get(userId) || null : null);
  }, [members.data]);
}

/** One member's email by control-plane user id, or null (useMemberEmails). */
export function useMemberEmail(userId: string): string | null {
  return useMemberEmails(!!userId)(userId);
}

/**
 * Publish or unpublish the page, naming the publication's revision the
 * person decided on. Resolves with the new publication, or null when it was
 * refused; `refusal` then says why (publication.ts). After ANY refusal every
 * StatusService read is re-read before `refusal` is set, so the person
 * decides again on the current state; nothing is retried.
 */
export function usePublicationWrite() {
  const queryClient = useQueryClient();
  const calls = useMemo(() => statusServiceMutations(queryClient), [queryClient]);
  const [refusal, setRefusal] = useState<PublicationRefusal | null>(null);
  const [pending, setPending] = useState(false);

  const run = useCallback(
    async (action: "publish" | "unpublish", environmentId: string, expectedRevision: bigint): Promise<StatusPagePublication | null> => {
      setPending(true);
      setRefusal(null);
      try {
        const req = { environmentId, expectedRevision };
        const res = action === "publish" ? await calls.publishStatusPage(req) : await calls.unpublishStatusPage(req);
        return res.publication ?? null;
      } catch (err) {
        await queryClient.invalidateQueries({ queryKey: statusServiceKeys.all });
        setRefusal(publicationRefusal(err));
        return null;
      } finally {
        setPending(false);
      }
    },
    [calls, queryClient]
  );

  const clear = useCallback(() => setRefusal(null), []);
  return { run, refusal, pending, clear };
}

/** Whether a custom domain can serve an environment's status page, and whether the page is live. */
export interface StatusPageTarget {
  public: boolean;
}

/**
 * For each environment id, whether a custom domain can be pointed at its
 * status page (`@status`): its release declares a page (GetStatusPage
 * answers) and the control plane publishes pages (publication present,
 * publishing_available). An environment without a page, a refused read, an
 * older control plane, or one still being read is absent: the domain picker
 * offers no status page for it. Stable across renders while no read changes.
 */
export function useStatusPageTargets(environmentIds: readonly string[]): ReadonlyMap<string, StatusPageTarget> {
  return useQueries({
    queries: environmentIds.map((environmentId) => statusServiceQueries.getStatusPage({ environmentId }, { ...READ })),
    combine: (results) => {
      const out = new Map<string, StatusPageTarget>();
      results.forEach((result, index) => {
        const publication = result.data?.publication;
        if (!result.data || !canTargetDomain(publication)) return;
        out.set(environmentIds[index], { public: isLive(publicationState(publication, Date.now())) });
      });
      return out;
    },
  });
}
