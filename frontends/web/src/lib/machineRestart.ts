// Copyright (c) 2026 Reliant Labs

/**
 * Whether a connected machine is restarting, as its daemon reports it (the
 * drain protocol → DaemonInfo.upgrade).
 *
 * While a daemon drains for a restart it stays connected — `status` reads
 * ACTIVE — but takes no new tool call: each waits until the daemon is back,
 * by the drain's deadline at the latest. Before the registry carried this,
 * every chat with a call waiting read "Waiting for your machine" with no
 * reason and no end: on 2026-12-10 an owner's 7-minute restart of
 * ovh-build-1 looked like 14 chats losing their machine at once.
 *
 * Pure: no React, no RPCs.
 */

import { DaemonStatus, type DaemonInfo } from "@/gen/reliant/v1/daemon_registry_pb";
import { DaemonUpgradeState } from "@/gen/reliant/v1/tools_daemon_pb";

export interface MachineRestart {
  /** When the restart's drain ends at the latest, epoch ms; null when the daemon named no deadline. */
  backBy: number | null;
}

/**
 * The restart a connected machine is going through, or null when it is not
 * restarting (or not connected, which its status already explains).
 */
export function machineRestart(
  daemon: Pick<DaemonInfo, "status" | "upgrade"> | null | undefined,
): MachineRestart | null {
  if (!daemon) return null;
  if (daemon.status !== DaemonStatus.ACTIVE && daemon.status !== DaemonStatus.IDLE) return null;
  const state = daemon.upgrade?.state;
  if (state !== DaemonUpgradeState.UPDATING && state !== DaemonUpgradeState.DRAINED) return null;
  const deadline = Number(daemon.upgrade?.deadlineUnixMs ?? 0);
  return { backBy: deadline > 0 ? deadline : null };
}

/**
 * "Back by 8:44 PM at the latest." — or a plain promise when the deadline is
 * unknown or already past (the drain is over; the restart itself takes
 * seconds).
 */
export function restartBackByDetail(restart: MachineRestart, now: number = Date.now()): string {
  if (restart.backBy === null || restart.backBy <= now) {
    return "Running work finishes first; it should be back in a moment.";
  }
  const at = new Date(restart.backBy).toLocaleTimeString([], { hour: "numeric", minute: "2-digit" });
  return `Running work finishes first; back by ${at} at the latest.`;
}
