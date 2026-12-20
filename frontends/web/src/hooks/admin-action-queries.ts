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

import { useInvokeAdminAction, useListAdminActionRuns, useListAdminActions } from "@/hooks/controlplane/admin-actions-service-hooks_gen";
import {
  invokeAdminActionRequest,
  listAdminActionRunsRequest,
  listAdminActionsRequest,
  toInvokeResult,
  toListing,
  toRunsPage,
  type AdminInvokeInput,
  type AdminInvokeResult,
  type AdminRunsFilter,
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
