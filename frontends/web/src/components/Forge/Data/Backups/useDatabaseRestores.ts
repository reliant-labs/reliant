// Copyright (c) 2026 Reliant Labs

/**
 * An environment's restores (DeployService.ListDatabaseRestores), read once
 * per environment however many database cards show it (React Query shares
 * the request).
 *
 *   loading      the read is in flight.
 *   unsupported  a control plane without restores (Unimplemented): the card
 *                offers no Restore and lists no copies, exactly as before.
 *   error        any other failure.
 *   ready        `restores`, newest first.
 *
 * While a copy is being made it is re-read every 15 seconds, so the row
 * turns Ready without a reload; otherwise every 5 minutes.
 */

import { Code, ConnectError } from "@connectrpc/connect";

import { DatabaseRestoreState, type DatabaseRestore, type ListDatabaseRestoresResponse } from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import { useListDatabaseRestores } from "@/hooks/controlplane/deploy-service-hooks_gen";
import { orgRequest } from "@/lib/orgScope";

export type DatabaseRestoresState =
  | { state: "loading" }
  | { state: "unsupported" }
  | { state: "error"; error: Error }
  | { state: "ready"; restores: DatabaseRestore[] };

const IN_FLIGHT: ReadonlySet<DatabaseRestoreState> = new Set([DatabaseRestoreState.REQUESTED, DatabaseRestoreState.RESTORING]);

/** How often to re-read: often while a copy is being made, rarely otherwise. */
export function restoresRefetchInterval(data: ListDatabaseRestoresResponse | undefined): number {
  return data?.restores.some((r) => IN_FLIGHT.has(r.state)) ? 15_000 : 5 * 60_000;
}

export function useDatabaseRestores({ orgId, project, environment }: { orgId: string | null; project: string; environment: string }): DatabaseRestoresState {
  const read = useListDatabaseRestores(orgRequest({ project, environment }, orgId), {
    enabled: !!orgId && project !== "" && environment !== "",
    staleTime: 10_000,
    refetchInterval: (query) => restoresRefetchInterval(query.state.data),
  });
  if (read.data) return { state: "ready", restores: read.data.restores };
  if (read.error) {
    const error = ConnectError.from(read.error);
    return error.code === Code.Unimplemented ? { state: "unsupported" } : { state: "error", error };
  }
  return { state: "loading" };
}
