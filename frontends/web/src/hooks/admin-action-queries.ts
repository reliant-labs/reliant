// Copyright (c) 2026 Reliant Labs

/**
 * React Query hooks for admin actions (AdminActionsService), on its generated
 * hooks (hooks/controlplane/admin-actions-service-hooks_gen.ts): requests are
 * built and answers mapped in services/controlPlane/adminActions/adminActionsApi.ts,
 * and every call runs on its QueryClient's transport.
 *
 * The invocation is the generated mutation itself: on success it invalidates
 * every AdminActionsService read, so the runs list shows the new run and the
 * action list re-reads `invocable` and the release.
 */

import { Code, ConnectError } from "@connectrpc/connect";
import { useQuery, type QueryClient } from "@tanstack/react-query";

import {
  adminActionsServiceKeys,
  adminActionsServiceQueries,
  useCancelAdminActionRun,
  useDecideAdminActionRun,
  useGetAdminActionRun,
  useInvokeAdminAction,
  useInvokeAdminActionBatch,
  useListAdminActionRuns,
  useListAdminActions,
} from "@/hooks/controlplane/admin-actions-service-hooks_gen";
import { adminActionsUIEnabled } from "@/lib/adminActionsFeature";
import {
  cancelAdminActionRunRequest,
  decideAdminActionRunRequest,
  invokeAdminActionBatchRequest,
  invokeAdminActionRequest,
  listAdminActionRunsRequest,
  listAdminActionsRequest,
  mapRun,
  toBatchResult,
  toCancelResult,
  toDecideResult,
  toInvokeResult,
  toListing,
  toRunsPage,
  type AdminActionView,
  type AdminBatchInput,
  type AdminBatchResult,
  type AdminDecisionKind,
  type AdminInvokeInput,
  type AdminInvokeResult,
  type AdminRunsFilter,
  type AdminRunView,
} from "@/services/controlPlane/adminActions/adminActionsApi";

/**
 * An answer is never retried: a service that is not served (Unimplemented), an
 * environment the caller may not see (NotFound, PermissionDenied) or a refusal
 * says the same thing twice. Only a dropped connection is worth one more try.
 */
export function adminActionsRetry(failureCount: number, error: unknown): boolean {
  if (!(error instanceof ConnectError)) return failureCount < 1;
  return error.code === Code.Unavailable && failureCount < 1;
}

const READ = { staleTime: 15_000, retry: adminActionsRetry, meta: { silenceErrorToast: true } } as const;

/** The environment's actions, from its running release. `environmentId` "" waits. */
export function useAdminActionsListing(environmentId: string) {
  return useListAdminActions(listAdminActionsRequest(environmentId), { ...READ, select: toListing, enabled: !!environmentId });
}

/** One page of the environment's runs, newest first. */
export function useAdminActionRuns(environmentId: string, filter: AdminRunsFilter, cursor = "", enabled = true) {
  return useListAdminActionRuns(listAdminActionRunsRequest(environmentId, filter, cursor), {
    ...READ,
    select: toRunsPage,
    enabled: !!environmentId && enabled,
  });
}

/** Run an action. The page renders a refusal itself, so the app-wide toast stays quiet. */
export function useRunAdminAction() {
  const mutation = useInvokeAdminAction({ meta: { silenceErrorToast: true } });
  return {
    ...mutation,
    run: (input: AdminInvokeInput): Promise<AdminInvokeResult> => mutation.mutateAsync(invokeAdminActionRequest(input)).then(toInvokeResult),
  };
}

/**
 * The environment's actions for the data browser to offer on rows (it keeps
 * those whose subject is the table: Actions/rowActionsModel.ts), with the
 * release they were read from. Empty, and nothing is asked of the control
 * plane, while the console hides admin actions (ADMIN_ACTIONS_UI) or `wanted`
 * is false; empty, too, while the list loads or when it cannot be read: a
 * table's rows never wait on, or fail with, admin actions.
 */
export function useOfferedAdminActions(environmentId: string, wanted = true) {
  const enabled = wanted && !!environmentId && adminActionsUIEnabled();
  const listing = useListAdminActions(listAdminActionsRequest(environmentId), { ...READ, select: toListing, enabled });
  const data = enabled && listing.data?.enabled ? listing.data : null;
  return { actions: data?.actions ?? NO_ACTIONS, releaseId: data?.releaseId ?? "" };
}

const NO_ACTIONS: AdminActionView[] = [];

/** Run one action once per request, as one batch. */
export function useRunAdminActionBatch() {
  const mutation = useInvokeAdminActionBatch({ meta: { silenceErrorToast: true } });
  return {
    ...mutation,
    run: (input: AdminBatchInput): Promise<AdminBatchResult> => mutation.mutateAsync(invokeAdminActionBatchRequest(input)).then(toBatchResult),
  };
}

/** How often a batch's runs are read again while any has not ended. */
export const ADMIN_BATCH_POLL_MS = 2000;
/** The most runs one ListAdminActionRuns page carries. */
const RUNS_MAX_PAGE = 200;
/** A batch carries at most 1000 runs: five full pages. */
const BATCH_MAX_PAGES = 5;

/**
 * Every run of one batch, read again every ADMIN_BATCH_POLL_MS until
 * `settled` says nothing more will move without a person (every run ended,
 * or waiting for approval). Pages through the server's cursor: a batch can
 * hold more runs than one page.
 */
export function useAdminBatchRuns(environmentId: string, batchId: string, settled: (runs: readonly AdminRunView[]) => boolean) {
  return useQuery({
    queryKey: [...adminActionsServiceKeys.all, "batch-runs", environmentId, batchId],
    queryFn: async (context): Promise<AdminRunView[]> => {
      const runs: AdminRunView[] = [];
      let cursor = "";
      for (let page = 0; page < BATCH_MAX_PAGES; page++) {
        const res = await context.client.fetchQuery({
          ...adminActionsServiceQueries.listAdminActionRuns(listAdminActionRunsRequest(environmentId, { batchId }, cursor, RUNS_MAX_PAGE)),
          staleTime: 0,
        });
        const mapped = toRunsPage(res);
        runs.push(...mapped.runs);
        if (!mapped.nextCursor) break;
        cursor = mapped.nextCursor;
      }
      return runs;
    },
    enabled: !!environmentId && !!batchId,
    retry: adminActionsRetry,
    refetchInterval: (query) => (query.state.data && settled(query.state.data) ? false : ADMIN_BATCH_POLL_MS),
    meta: { silenceErrorToast: true },
  });
}

/** Every run matching `filter`, following every cursor; a repeated cursor refuses rather than publish a partial scope. */
async function readAllRuns(client: QueryClient, environmentId: string, filter: AdminRunsFilter): Promise<AdminRunView[]> {
  const runs: AdminRunView[] = [];
  const cursors = new Set<string>();
  let cursor = "";
  do {
    if (cursors.has(cursor)) throw new Error("The runs cursor repeated; approval scope could not be read.");
    cursors.add(cursor);
    const response = await client.fetchQuery({
      ...adminActionsServiceQueries.listAdminActionRuns(listAdminActionRunsRequest(environmentId, filter, cursor, RUNS_MAX_PAGE)),
      staleTime: 0,
    });
    const page = toRunsPage(response);
    runs.push(...page.runs);
    cursor = page.nextCursor;
  } while (cursor);
  return runs;
}

/** All pending requests and each batch's full scope, published only after every page is read. */
export function usePendingAdminRuns(environmentId: string) {
  return useQuery({
    queryKey: [...adminActionsServiceKeys.all, "pending-runs", environmentId],
    queryFn: async (context) => {
      const readAll = (filter: AdminRunsFilter) => readAllRuns(context.client, environmentId, filter);
      const pending = await readAll({ statuses: ["pending_approval"] });
      const batches = [...new Set(pending.map((run) => run.batchId).filter(Boolean))];
      const members = await Promise.all(batches.map((batchId) => readAll({ batchId })));
      return { runs: [...pending.filter((run) => !run.batchId), ...members.flat()], nextCursor: "" };
    },
    ...READ,
    enabled: !!environmentId,
  });
}

/** Approve or decline a run waiting for approval (for a batch, any of its runs: the decision covers the batch). */
export function useDecideAdminRun() {
  const mutation = useDecideAdminActionRun({ meta: { silenceErrorToast: true } });
  return {
    ...mutation,
    decide: (runId: string, decision: AdminDecisionKind, reason: string): Promise<AdminInvokeResult> =>
      mutation.mutateAsync(decideAdminActionRunRequest(runId, decision, reason)).then(toDecideResult),
  };
}

/** Withdraw a run (or a batch) still waiting for approval: its requester's way out. */
export function useCancelAdminRun() {
  const mutation = useCancelAdminActionRun({ meta: { silenceErrorToast: true } });
  return {
    ...mutation,
    cancel: (runId: string, reason: string): Promise<AdminRunView | null> => mutation.mutateAsync(cancelAdminActionRunRequest(runId, reason)).then(toCancelResult),
  };
}

/**
 * One run, read once (it does not change while a person looks at its
 * approval: a decision invalidates every AdminActionsService read). The
 * Inbox's item carries no reason or decisions; this fills them in. A failed
 * read leaves the card as the item drew it.
 */
export function useAdminRun(runId: string) {
  return useGetAdminActionRun({ runId }, { ...READ, select: (res) => (res.run ? mapRun(res.run) : null), enabled: !!runId });
}

/**
 * How many runs a batch's decision covers: every member of the batch, read
 * across every cursor (as the Admin actions page sizes it), not only the ones
 * an Inbox item counts as waiting. `batchId` "" (a single run) waits.
 */
export function useAdminBatchScope(environmentId: string, batchId: string) {
  return useQuery({
    queryKey: [...adminActionsServiceKeys.all, "batch-scope", environmentId, batchId],
    queryFn: async (context) => new Set((await readAllRuns(context.client, environmentId, { batchId })).map((run) => run.id)).size,
    ...READ,
    enabled: !!environmentId && !!batchId,
  });
}
