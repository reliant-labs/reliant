// Copyright (c) 2025 Reliant Labs

export {
  isManagedMachine,
  machineDisplayName,
  machineDisplayNameOr,
  type NameableMachine,
} from "./machine-name";

/**
 * Shared policy for the chat sidebar and keyboard navigation. A chat resolves
 * to its explicit no-machine choice, its pin, its cached branch workspace's
 * machine, or the caller's default, in that order. An unknown or removed
 * machine isn't the same as a chat deliberately running without one.
 *
 * A null selection means All machines. The effective selection drops machines
 * no longer in the registry; project sections stay visible until checkout
 * data is available. Each frontend supplies its own enum adapters and data.
 */

/** The choice for a chat that deliberately has no machine. */
export const NO_MACHINE = "__no_machine__";

export function machineOrgId(
  daemonId: string,
  orgByMachine: ReadonlyMap<string, string> | undefined,
  defaultOrgId: string,
): string | undefined {
  const org = orgByMachine?.get(daemonId);
  return org === undefined ? undefined : org || defaultOrgId || undefined;
}

export function machinesInOrg<T extends { daemonId: string }>(
  machines: readonly T[],
  orgByMachine: ReadonlyMap<string, string> | undefined,
  activeOrgId: string | null,
  defaultOrgId: string,
  keep: ReadonlyArray<string | null | undefined> = [],
): T[] {
  if (!activeOrgId || !orgByMachine) return [...machines];
  return machines.filter((m) => {
    if (keep.includes(m.daemonId)) return true;
    const org = machineOrgId(m.daemonId, orgByMachine, defaultOrgId);
    return org === undefined || org === activeOrgId;
  });
}

export type MachineFilter = readonly string[] | null;
export interface MachineFilterableChat {
  noMachine?: boolean;
  activeDaemonId?: string;
  worktreeId?: string;
}
export interface ChatMachineContext {
  defaultMachineId: string | undefined;
  workspaceMachines: ReadonlyMap<string, string>;
}

/** Rank the original objects so callers retain their complete machine type. */
export function defaultMachineDaemon<
  T extends { daemonId: string; daemonType?: string; isDefault?: boolean },
>(
  daemons: ReadonlyArray<T>,
  isAwake: (daemon: T) => boolean,
  isStartingOrSuspended: (daemon: T) => boolean,
  installedOn?: ReadonlySet<string>,
): T | undefined {
  const narrowed = installedOn
    ? daemons.filter((d) => installedOn.has(d.daemonId))
    : daemons;
  const candidates = narrowed.length > 0 ? narrowed : daemons;
  const connected = candidates.filter(isAwake);
  return (
    candidates.find((d) => d.isDefault) ??
    connected.find((d) => d.daemonType === "self_hosted") ??
    connected[0] ??
    candidates.find(isStartingOrSuspended) ??
    candidates[0]
  );
}

export function machineResolver(
  defaultMachineId: string | undefined,
  workspaces: ReadonlyArray<{
    id: string;
    is_main: boolean;
    daemon_id?: string;
  }> = [],
): ChatMachineContext {
  const workspaceMachines = new Map<string, string>();
  for (const workspace of workspaces) {
    if (!workspace.is_main && workspace.daemon_id)
      workspaceMachines.set(workspace.id, workspace.daemon_id);
  }
  return { defaultMachineId, workspaceMachines };
}

export function chatMachineId(
  chat: MachineFilterableChat,
  context: ChatMachineContext,
): string | undefined {
  if (chat.noMachine) return NO_MACHINE;
  if (chat.activeDaemonId) return chat.activeDaemonId;
  const workspaceMachine = chat.worktreeId
    ? context.workspaceMachines.get(chat.worktreeId)
    : undefined;
  return workspaceMachine ?? context.defaultMachineId;
}

export function effectiveMachineFilter(
  persisted: MachineFilter | undefined,
  machines: ReadonlyArray<{ daemonId: string }>,
): MachineFilter {
  if (!Array.isArray(persisted) || machines.length < 2) return null;
  const known = new Set(machines.map((m) => m.daemonId));
  const kept = persisted.filter((id) => id === NO_MACHINE || known.has(id));
  return kept.length > 0 ? kept : null;
}

export function chatMatchesMachineFilter(
  chat: MachineFilterableChat,
  filter: MachineFilter,
  context: ChatMachineContext,
): boolean {
  if (!filter) return true;
  const machineId = chatMachineId(chat, context);
  return machineId !== undefined && filter.includes(machineId);
}

export function filterChatsByMachine<T extends MachineFilterableChat>(
  chats: T[],
  filter: MachineFilter,
  context: ChatMachineContext,
): T[] {
  if (!filter) return chats;
  return chats.filter((chat) =>
    chatMatchesMachineFilter(chat, filter, context),
  );
}

export interface MachineFilterableCheckout {
  project_id: string;
  daemon_id: string;
}

/** Unknown checkouts leave the project list untouched, as does All machines. */
export function filterProjectsByMachine<
  T extends { id: string },
  C extends MachineFilterableCheckout,
>(
  projects: T[],
  filter: MachineFilter,
  checkouts: ReadonlyArray<C> | undefined,
  listedChats: ReadonlyArray<{ projectId?: string }>,
  isFailed: (checkout: C) => boolean,
): T[] {
  if (!filter || !checkouts) return projects;
  const shown = new Set<string>();
  for (const checkout of checkouts) {
    if (!isFailed(checkout) && filter.includes(checkout.daemon_id))
      shown.add(checkout.project_id);
  }
  for (const chat of listedChats) if (chat.projectId) shown.add(chat.projectId);
  return projects.filter((project) => shown.has(project.id));
}

export function isMachineShown(filter: MachineFilter, id: string): boolean {
  return !filter || filter.includes(id);
}

export function toggleMachine(
  filter: MachineFilter,
  id: string,
  options: readonly string[],
): MachineFilter {
  const shown = filter ?? options;
  const next = shown.includes(id)
    ? shown.filter((x) => x !== id)
    : [...shown, id];
  if (next.length === 0) return filter;
  return options.every((option) => next.includes(option)) ? null : next;
}

export function onlyMachine(
  id: string,
  options: readonly string[],
): MachineFilter {
  return options.length <= 1 ? null : [id];
}

export function countByMachine<T extends MachineFilterableChat>(
  chats: readonly T[],
  context: ChatMachineContext,
  include: (chat: T) => boolean,
): Map<string, number> {
  const counts = new Map<string, number>();
  for (const chat of chats) {
    if (!include(chat)) continue;
    const machineId = chatMachineId(chat, context);
    if (machineId === undefined) continue;
    counts.set(machineId, (counts.get(machineId) ?? 0) + 1);
  }
  return counts;
}
