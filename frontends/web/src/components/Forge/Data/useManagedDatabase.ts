// Copyright (c) 2026 Reliant Labs

/**
 * One managed database as the platform reports it, read once per card with
 * the generated DeployService.GetManagedDatabase hook: its live status
 * (databaseStatus-model.ts) and its backups (Backups/backupsModel.ts) come
 * from the same answer.
 *
 *   loading      the read is in flight.
 *   unavailable  the control plane cannot answer, for a reason that is not a
 *                fault: an older control plane without the rpc
 *                (Unimplemented), a database it does not track yet
 *                (NotFound), or no access. The card keeps "Coming soon".
 *   error        any other failure: the card says it could not read it.
 *   ready        `database` is the answer, `backups` its backups.
 */

import { useMemo } from "react";
import { Code, ConnectError } from "@connectrpc/connect";

import { DeploySuspendReason } from "@/gen/controlplane/controlplane/v1/deploy_pb";
import type { ManagedDatabase } from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import { useGetManagedDatabase } from "@/hooks/controlplane/deploy-service-hooks_gen";
import { orgRequest } from "@/lib/orgScope";

import { backupsView, type BackupsView } from "./Backups/backupsModel";

/** Refusals that mean "the platform does not report this here", not a fault. */
const QUIET_CODES: ReadonlySet<Code> = new Set([Code.Unimplemented, Code.NotFound, Code.PermissionDenied, Code.Unauthenticated]);

export type ManagedDatabaseState =
  | { state: "loading" }
  | { state: "unavailable" }
  | { state: "error"; error: Error }
  | { state: "ready"; database: ManagedDatabase; backups: BackupsView };

export interface ManagedDatabaseTarget {
  orgId: string | null;
  /** The forge project (app) the environment belongs to. */
  project: string;
  environment: string;
  database: string;
}

export function useManagedDatabase({ orgId, project, environment, database }: ManagedDatabaseTarget): ManagedDatabaseState {
  const read = useGetManagedDatabase(orgRequest({ project, environment, database }, orgId), {
    enabled: !!orgId && project !== "" && environment !== "" && database !== "",
    staleTime: 60_000,
    // A sleeping database wakes in about a minute once anything needs it, so
    // while it reports its sleep the card asks again sooner. A hold (an
    // owner's stop, billing) lasts until a person acts: the usual pace.
    refetchInterval: (query) => (query.state.data?.database?.suspendReason === DeploySuspendReason.SLEEPING ? 20_000 : 5 * 60_000),
  });
  const db = read.data?.database;
  const backups = useMemo(() => (db ? backupsView(db) : null), [db]);
  if (db && backups) return { state: "ready", database: db, backups };
  if (read.error) {
    const error = ConnectError.from(read.error);
    return QUIET_CODES.has(error.code) ? { state: "unavailable" } : { state: "error", error };
  }
  // Answered with no database: nothing to report, like an older control plane.
  if (read.isSuccess) return { state: "unavailable" };
  return { state: "loading" };
}
