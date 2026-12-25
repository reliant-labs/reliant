// Copyright (c) 2026 Reliant Labs

/**
 * Whether a connected machine can do work, as its daemon reports it
 * (internal/forkwatch, internal/stallwatch → DaemonInfo.health; reliant#1919).
 *
 * `status` says whether a machine is connected; `health` says whether it can
 * start a process, and has the memory to run it. They are separate fields so a
 * client that switches on status keeps working: a machine whose process table is full stays ACTIVE —
 * attached and answering — while every command it is asked to run fails.
 * Before this, the UI showed it as a healthy, connected machine for the 24
 * minutes it took its owner to restart it by hand.
 */

import { DaemonStatus, type DaemonInfo } from "@/gen/reliant/v1/daemon_registry_pb";
import { MachineHealthState } from "@/gen/reliant/v1/tools_daemon_pb";

/** Shown when a degraded machine's daemon gave no reason of its own. */
const FALLBACK_REASON = "This machine is connected, but commands on it may fail or run very slowly.";

/**
 * Why a connected machine cannot do work, or null when it can (or when it is
 * not connected, which its status already explains). Unset health is healthy.
 */
export function degradedReason(daemon: Pick<DaemonInfo, "status" | "health"> | null | undefined): string | null {
  if (!daemon) return null;
  if (daemon.status !== DaemonStatus.ACTIVE && daemon.status !== DaemonStatus.IDLE) return null;
  if (daemon.health?.state !== MachineHealthState.DEGRADED) return null;
  return daemon.health.reason.trim() || FALLBACK_REASON;
}

/** What each cause of a degraded machine is called: a sentence, and a badge. */
const TITLES: Record<string, { title: string; badge: string }> = {
  process_table_full: { title: "This machine can't start new processes", badge: "Can't start processes" },
  memory_thrashing: { title: "This machine is out of memory", badge: "Out of memory" },
  commands_memory_limit: { title: "Commands on this machine are short of memory", badge: "Commands short of memory" },
};

/** The title for a degraded machine's cause; one that fits any for a cause this client does not know. */
export function degradedTitle(daemon: Pick<DaemonInfo, "health"> | null | undefined): { title: string; badge: string } {
  return TITLES[daemon?.health?.code ?? ""] ?? { title: "This machine has a problem", badge: "Degraded" };
}

/**
 * The heartbeat's `health_state` ("ok" | "degraded") disagrees with what the
 * cached daemon list says, so the list is stale. A heartbeat without the key
 * never disagrees.
 */
export function heartbeatHealthDisagrees(
  daemon: Pick<DaemonInfo, "status" | "health"> | null | undefined,
  heartbeatHealth: unknown,
): boolean {
  if (heartbeatHealth !== "ok" && heartbeatHealth !== "degraded") return false;
  const cachedDegraded = daemon?.health?.state === MachineHealthState.DEGRADED;
  return cachedDegraded !== (heartbeatHealth === "degraded");
}
