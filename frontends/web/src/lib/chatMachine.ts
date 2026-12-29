// Copyright (c) 2025 Reliant Labs

/**
 * Where a new chat runs: on one of the user's machines, or with no machine at
 * all (research/NO_MACHINE_CHATS.md §2).
 *
 * A chat with no machine runs on Reliant's servers only. It can use the web and
 * the user's integrations, but it cannot read or change files in the project,
 * run a shell, or reach a local MCP server. The server enforces that from the
 * chat row (`Chat.no_machine`); this module only decides what the picker
 * offers and preselects.
 *
 * Pure: no React, no RPCs, so the rules are testable on their own.
 */

import { DaemonStatus, type DaemonInfo } from "@/gen/reliant/v1/daemon_registry_pb";
import { ProjectInstallState } from "@/gen/reliant/v1/project_pb";
import { daemonLabel, daemonStatusLabel, NO_MACHINE } from "@/components/Automations/daemonChoices";

export { NO_MACHINE };

/**
 * The picker value that sends no daemon at all and lets the server pick the
 * user's machine — what every chat did before there was a choice. Distinct
 * from NO_MACHINE, which is a chat with no machine by design.
 */
export const DEFAULT_MACHINE = "";

/**
 * The picker value for "Automatic": the least busy machine that has the
 * project, even when the user has a default one. Without a default machine it
 * is also what DEFAULT_MACHINE means (NewChatMachinePreview.automatic).
 */
export const LEAST_BUSY_MACHINE = "__least_busy__";

/** A picker value: DEFAULT_MACHINE, LEAST_BUSY_MACHINE, NO_MACHINE, or a daemon id. */
export type ChatMachineChoice = string;

/** The machine a choice names, or undefined when it names none. */
export function namedMachine(choice: ChatMachineChoice | null): string | undefined {
  return choice && choice !== LEAST_BUSY_MACHINE && choice !== NO_MACHINE ? choice : undefined;
}

/** The server's answer to where a new chat would run now (hooks/useNewChatMachine). */
export interface NewChatMachinePreview {
  /** Where DEFAULT_MACHINE runs. */
  daemonId?: string;
  /** daemonId is the least busy machine, not the user's default. */
  automatic: boolean;
  /** Where LEAST_BUSY_MACHINE runs. */
  leastBusyDaemonId?: string;
  /** How many of the user's machines have the project. */
  machineCount: number;
}

/**
 * The Automatic choice, when there is one to make: the project is on more than
 * one machine. `isDefault`: it is what a chat gets when nothing is picked.
 */
export function automaticChoice(
  preview: NewChatMachinePreview | undefined,
): { daemonId: string; isDefault: boolean } | undefined {
  if (!preview?.leastBusyDaemonId || preview.machineCount < 2) return undefined;
  return { daemonId: preview.leastBusyDaemonId, isDefault: preview.automatic };
}

/** Whether this choice is Automatic: picked, or what an unpicked default means. */
export function isAutomatic(choice: ChatMachineChoice, automatic: { isDefault: boolean } | undefined): boolean {
  return !!automatic && (choice === LEAST_BUSY_MACHINE || (choice === DEFAULT_MACHINE && automatic.isDefault));
}

/**
 * The machine a chat with this choice runs on, undefined for none.
 * `fallback` is the web's own answer (defaultMachineDaemon), for a server that
 * gives none.
 */
export function machineOfChoice(
  choice: ChatMachineChoice,
  preview: NewChatMachinePreview | undefined,
  fallback: string | undefined,
): string | undefined {
  if (choice === NO_MACHINE) return undefined;
  if (choice === LEAST_BUSY_MACHINE) return preview?.leastBusyDaemonId ?? fallback;
  if (choice === DEFAULT_MACHINE) return preview?.daemonId ?? fallback;
  return choice;
}

/**
 * Whether the user has a machine at all, in any state.
 *
 * This, and only this, is what makes a new chat default to No machine
 * (§2.1). "No machine" is a fact about the CHAT, persisted on its row
 * (chats.no_machine) and one-way, so it must never be inferred from a
 * machine's momentary state. A machine that is provisioning, restarting under
 * a release, reconnecting, asleep or even failed still exists: a new chat
 * waits for it (lib/daemon-wait.ts says "starting" / "connecting" / "failed"),
 * and "Continue without machine" is the explicit way out.
 *
 * Prod, 2026-10-09 22:17:30 UTC: the user's only machine read PENDING for the
 * 20 s its pod took to restart. The old rule (connected or asleep only) made
 * the new chat a no-machine chat for good, while the Files tab and the
 * terminal, which resolve the machine per request on the server, worked again
 * as soon as it re-registered.
 */
export function hasMachine(daemons: ReadonlyArray<unknown>): boolean {
  return daemons.length > 0;
}

/** Connected right now: a send needs no wake. */
export function isAwakeMachine(daemon: Pick<DaemonInfo, "status">): boolean {
  return daemon.status === DaemonStatus.ACTIVE || daemon.status === DaemonStatus.IDLE;
}

/** On its way up by itself (provisioning, cloning, restarting): nothing has to wake it. */
export function isStartingMachine(daemon: Pick<DaemonInfo, "status">): boolean {
  return daemon.status === DaemonStatus.PENDING;
}

/**
 * Whether a chat can run on this machine now, once it is up, or after a send
 * wakes it: connected, starting, or asleep. This ranks machines (the Connect a
 * machine preselection); it does NOT decide No machine — see hasMachine.
 * DISCONNECTED and FAILED cannot be brought back from here.
 */
export function isUsableMachineForChat(daemon: Pick<DaemonInfo, "status">): boolean {
  return isAwakeMachine(daemon) || isStartingMachine(daemon) || daemon.status === DaemonStatus.SUSPENDED;
}

/**
 * The machines a project is installed on: the ids of its `installed`
 * project_daemons rows (a clone still in flight or failed has no checkout).
 * Undefined when there are none — the server then narrows nothing
 * (daemonplacement.ProjectDefaultDaemonID), and so does the picker.
 */
export function installedDaemonIds(
  installs: ReadonlyArray<{ project_id: string; daemon_id: string; install_state: ProjectInstallState }>,
  projectId: string | undefined,
): ReadonlySet<string> | undefined {
  if (!projectId) return undefined;
  const ids = installs
    .filter((row) => row.project_id === projectId && row.install_state === ProjectInstallState.INSTALLED)
    .map((row) => row.daemon_id);
  return ids.length > 0 ? new Set(ids) : undefined;
}

/**
 * The machine default resolution picks for a project
 * (daemonplacement.ProjectDefaultDaemonID, research/
 * CHAT_MACHINE_PLACEMENT.md): among the machines the project is installed on
 * (`installedOn`, when it is installed anywhere) the one default resolution
 * picks — the machine the user made their default (`isDefault`, Settings →
 * Machines), in whatever state; else a connected machine, a self-hosted one
 * first; else one starting or asleep; else any. A new chat is spread over the
 * user's machines instead (hooks/useNewChatMachine); this names its machine
 * only until the server has answered, or when it is too old to.
 *
 * The server breaks a tie between installed machines it cannot rank by oldest
 * install; this ranks by the same default order and cannot see install age,
 * so the two can differ only between machines the default order treats alike.
 */
export function defaultMachineDaemon<
  T extends Pick<DaemonInfo, "status" | "daemonId"> & Partial<Pick<DaemonInfo, "daemonType" | "isDefault">>,
>(daemons: ReadonlyArray<T>, installedOn?: ReadonlySet<string>): T | undefined {
  const narrowed = installedOn ? daemons.filter((d) => installedOn.has(d.daemonId)) : daemons;
  const candidates = narrowed.length > 0 ? narrowed : daemons;
  const connected = candidates.filter(isAwakeMachine);
  return (
    candidates.find((d) => d.isDefault) ??
    connected.find((d) => d.daemonType === "self_hosted") ??
    connected[0] ??
    candidates.find((d) => isStartingMachine(d) || d.status === DaemonStatus.SUSPENDED) ??
    candidates[0]
  );
}

/**
 * Where to offer moving a chat whose machine is offline: another of the user's
 * machines that is connected now and has this project installed (`installedOn`),
 * or undefined when there is none to offer.
 *
 * Offered only for a machine nothing here will bring back — DISCONNECTED or
 * FAILED — never one that is asleep or starting (a send wakes it). The case it
 * exists for: a laptop that registered again as a new machine (prod
 * 2026-12-10, its hostname flipped and it had lost its saved id), leaving its
 * chats pinned to the old identity, which never reconnects, while the laptop
 * itself is online under the new one with the same project.
 *
 * Among several, the one most like the offline machine: the same kind
 * (self-hosted or managed), then the user's default, then by name.
 *
 * `workspaceOwner` is the machine that owns the chat's branch workspace
 * (Worktree.daemon_id), when it is in one: that checkout exists on no other
 * disk, so SetChatDaemon moves such a chat only to its owner
 * (checkWorkspaceMachine). The project's main checkout has no owner — it is on
 * every machine the project is installed on — so a chat there can move to any
 * of them. Refusing every chat with a worktree id hid this offer from main
 * checkout chats, which is nearly all of them (prod 2026-12-16).
 */
export function chatMoveTarget<
  T extends Pick<DaemonInfo, "status" | "daemonId" | "hostname"> &
    Partial<Pick<DaemonInfo, "daemonType" | "isDefault" | "name">>,
>(
  daemons: ReadonlyArray<T>,
  fromDaemonId: string | undefined,
  installedOn: ReadonlySet<string> | undefined,
  workspaceOwner?: string,
): T | undefined {
  if (!fromDaemonId || !installedOn) return undefined;
  const from = daemons.find((d) => d.daemonId === fromDaemonId);
  if (!from || (from.status !== DaemonStatus.DISCONNECTED && from.status !== DaemonStatus.FAILED)) return undefined;
  const rank = (d: T) => (d.daemonType === from.daemonType ? 0 : 2) + (d.isDefault ? 0 : 1);
  return daemons
    .filter((d) => d.daemonId !== fromDaemonId && installedOn.has(d.daemonId) && isAwakeMachine(d))
    .filter((d) => !workspaceOwner || d.daemonId === workspaceOwner)
    .sort((a, b) => rank(a) - rank(b) || daemonLabel(a, a.daemonId).localeCompare(daemonLabel(b, b.daemonId)))[0];
}

/**
 * Why a chat whose machine is offline cannot move although another of the
 * user's machines is connected. Undefined when it can (chatMoveTarget), when
 * no other machine is connected, and when nothing is known to stop it.
 *
 *   - `workspace`: its branch workspace is on `owner` alone.
 *   - `not_installed`: the project is on none of the `connected` machines.
 */
export type ChatMoveBlock<T> = { reason: "workspace"; owner: T | undefined } | { reason: "not_installed"; connected: T[] };

export function chatMoveBlock<
  T extends Pick<DaemonInfo, "status" | "daemonId" | "hostname"> &
    Partial<Pick<DaemonInfo, "daemonType" | "isDefault" | "name">>,
>(
  daemons: ReadonlyArray<T>,
  fromDaemonId: string | undefined,
  installedOn: ReadonlySet<string> | undefined,
  workspaceOwner?: string,
): ChatMoveBlock<T> | undefined {
  const from = daemons.find((d) => d.daemonId === fromDaemonId);
  if (!from || (from.status !== DaemonStatus.DISCONNECTED && from.status !== DaemonStatus.FAILED)) return undefined;
  const connected = daemons.filter((d) => d.daemonId !== fromDaemonId && isAwakeMachine(d));
  if (connected.length === 0 || chatMoveTarget(daemons, fromDaemonId, installedOn, workspaceOwner)) return undefined;
  if (workspaceOwner) return { reason: "workspace", owner: daemons.find((d) => d.daemonId === workspaceOwner) };
  // Installed nowhere on record: not known to be missing from these.
  return installedOn ? { reason: "not_installed", connected } : undefined;
}

export interface DefaultChatMachineInput {
  daemons: ReadonlyArray<Pick<DaemonInfo, "status">>;
  /** The daemon list has not loaded yet. */
  loading: boolean;
  /**
   * The desktop app's bundled daemon has not registered yet
   * (useBundledDaemonPending): an empty list is not yet "no machine".
   */
  awaitingBundledDaemon?: boolean;
  surface?: "desktop" | "mobile";
  /** The project has no checkout (Project.no_checkout): its chats always run with no machine. */
  noCheckout?: boolean;
}

/**
 * The machine a new chat starts on when the user has not picked one, or
 * undefined while that cannot be known yet (the list is loading, or the
 * desktop app's own daemon is still registering).
 *
 * Desktop (§2.1): the user's machine whenever they have one, in whatever
 * state, and No machine only when they have none at all (hasMachine).
 * Mobile (§2.5): No machine unless one of their machines is awake or starting
 * by itself, because waking one from a phone is an explicit choice; the
 * picker still offers every machine. A project with no checkout is always
 * No machine: the server refuses any other.
 */
export function defaultChatMachine({
  daemons,
  loading,
  awaitingBundledDaemon = false,
  surface = "desktop",
  noCheckout = false,
}: DefaultChatMachineInput): ChatMachineChoice | undefined {
  if (noCheckout) return NO_MACHINE;
  if (loading || awaitingBundledDaemon) return undefined;
  if (surface === "mobile") {
    return daemons.some((d) => isAwakeMachine(d) || isStartingMachine(d)) ? DEFAULT_MACHINE : NO_MACHINE;
  }
  return hasMachine(daemons) ? DEFAULT_MACHINE : NO_MACHINE;
}

export interface ChatMachineOption {
  value: ChatMachineChoice;
  label: string;
  /** Status in words, e.g. "online", "suspended". Empty for No machine. */
  statusLabel: string;
  /** The machine can run a chat now or after a wake. */
  usable: boolean;
}

const STATUS_RANK: Partial<Record<DaemonStatus, number>> = {
  [DaemonStatus.ACTIVE]: 0,
  [DaemonStatus.IDLE]: 1,
  [DaemonStatus.SUSPENDED]: 2,
  [DaemonStatus.PENDING]: 3,
  [DaemonStatus.DISCONNECTED]: 4,
  [DaemonStatus.FAILED]: 5,
};

/** The user's machines, usable first and online before asleep, by name. */
export function chatMachineOptions(
  daemons: ReadonlyArray<
    Pick<DaemonInfo, "daemonId" | "hostname" | "status"> & Partial<Pick<DaemonInfo, "name" | "daemonType">>
  >,
): ChatMachineOption[] {
  return [...daemons]
    .sort((a, b) => {
      const byStatus = (STATUS_RANK[a.status] ?? 6) - (STATUS_RANK[b.status] ?? 6);
      if (byStatus !== 0) return byStatus;
      return daemonLabel(a, a.daemonId).localeCompare(daemonLabel(b, b.daemonId));
    })
    .map((daemon) => ({
      value: daemon.daemonId,
      label: daemonLabel(daemon, daemon.daemonId),
      statusLabel: daemonStatusLabel(daemon.status),
      usable: isUsableMachineForChat(daemon),
    }));
}

/** What StartChat sends for a choice. */
export function startOptionsForMachine(choice: ChatMachineChoice): {
  daemon_id?: string;
  no_machine?: boolean;
  least_busy_machine?: boolean;
} {
  if (choice === NO_MACHINE) return { no_machine: true };
  if (choice === LEAST_BUSY_MACHINE) return { least_busy_machine: true };
  if (choice === DEFAULT_MACHINE) return {};
  return { daemon_id: choice };
}

/** Copy, kept in one place so the pill, header and hints agree. */
export const NO_MACHINE_PILL = "No machine · web & integrations";
export const NO_MACHINE_EXPLAINER = "No machine: can't read or change files in this project";
export const NO_MACHINE_COMPOSER_HINT =
  "No machine — this chat can use the web and your integrations, not the files in this project.";

/**
 * Where "Continue without machine" branches from: the chat's latest message on
 * its main thread that the server has stored. An optimistic message (a send
 * still in flight) has no row yet, and a sub-agent's message would branch that
 * sub-agent's thread rather than the conversation.
 */
export function continueBranchPoint(
  messages: ReadonlyArray<{ id: string; thread?: string }>,
  mainThreadId: string | undefined,
): string | undefined {
  for (let i = messages.length - 1; i >= 0; i--) {
    const message = messages[i]!;
    if (message.id.startsWith("optimistic-")) continue;
    if (mainThreadId && message.thread && message.thread !== mainThreadId) continue;
    return message.id;
  }
  return undefined;
}
