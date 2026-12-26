// Copyright (c) 2026 Reliant Labs

/**
 * Which RPCs the server answers only after something behind it has: the
 * user's machine, or a ClickHouse read. Their silence says that the machine or
 * the query is slow, not that the connection to the server is dead, so the
 * stall detector (rpcDeadline.ts) does not take it as evidence of one.
 */

import { isReadSlotProcedure } from "../services/controlPlane/observability/readSlots";

/** Services whose every RPC is a command to the user's machine. */
const MACHINE_SERVICES: ReadonlySet<string> = new Set([
  "reliant.v1.BackgroundService",
  "reliant.v1.FileSystemService",
  "reliant.v1.ForgeService",
  "reliant.v1.MCPService",
  "reliant.v1.PackageCommandsService",
  "reliant.v1.TerminalService",
]);

const WORKTREE_SERVICE = "reliant.v1.WorktreeService";

/**
 * WorktreeService's RPCs answered from the database; every other one asks the
 * machine that holds the worktree. Exported for the test that checks the names.
 */
export const WORKTREE_DATABASE_RPCS: ReadonlySet<string> = new Set([
  "GetWorktree",
  "ListArchivedWorktrees",
  "ListWorktreeRecoveries",
  "ListWorktrees",
  "UpdateWorktree",
]);

/** True when the server's answer waits on the user's machine or a ClickHouse read. */
export function waitsOnUpstream(serviceTypeName: string, methodName: string): boolean {
  if (MACHINE_SERVICES.has(serviceTypeName)) return true;
  if (serviceTypeName === WORKTREE_SERVICE) return !WORKTREE_DATABASE_RPCS.has(methodName);
  return isReadSlotProcedure(serviceTypeName, methodName);
}
