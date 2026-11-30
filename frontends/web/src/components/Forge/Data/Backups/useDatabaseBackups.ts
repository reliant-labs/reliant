// Copyright (c) 2026 Reliant Labs

/**
 * One managed database's backups, read with the generated
 * DeployService.GetManagedDatabase hook and shaped by backupsModel.
 *
 *   loading      the read is in flight.
 *   unavailable  the control plane cannot answer, for a reason that is not a
 *                fault: an older control plane without the rpc
 *                (Unimplemented), a database it does not track yet
 *                (NotFound), or no access. The card keeps "Coming soon".
 *   error        any other failure: the card says it could not read them.
 *   ready        `view` is the answer.
 */

import { useMemo } from "react";
import { Code, ConnectError } from "@connectrpc/connect";

import { useGetManagedDatabase } from "@/hooks/controlplane/deploy-service-hooks_gen";
import { orgRequest } from "@/lib/orgScope";

import { backupsView, type BackupsView } from "./backupsModel";

/** Refusals that mean "the platform does not report this here", not a fault. */
const QUIET_CODES: ReadonlySet<Code> = new Set([Code.Unimplemented, Code.NotFound, Code.PermissionDenied, Code.Unauthenticated]);

export type DatabaseBackupsState =
  | { state: "loading" }
  | { state: "unavailable" }
  | { state: "error"; error: Error }
  | { state: "ready"; view: BackupsView };

export interface DatabaseBackupsTarget {
  orgId: string | null;
  /** The forge project (app) the environment belongs to. */
  project: string;
  environment: string;
  database: string;
}

export function useDatabaseBackups({ orgId, project, environment, database }: DatabaseBackupsTarget): DatabaseBackupsState {
  const read = useGetManagedDatabase(orgRequest({ project, environment, database }, orgId), {
    enabled: project !== "" && environment !== "" && database !== "",
    staleTime: 60_000,
    refetchInterval: 5 * 60_000,
  });
  const db = read.data?.database;
  const view = useMemo(() => (db ? backupsView(db) : null), [db]);
  if (view) return { state: "ready", view };
  if (read.error) {
    const error = ConnectError.from(read.error);
    return QUIET_CODES.has(error.code) ? { state: "unavailable" } : { state: "error", error };
  }
  // Answered with no database: nothing to report, like an older control plane.
  if (read.isSuccess) return { state: "unavailable" };
  return { state: "loading" };
}
