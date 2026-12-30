// Copyright (c) 2025 Reliant Labs

/** Web adapters for the shared, DOM-free sidebar machine filter policy. */
import type { DaemonInfo } from "@/gen/reliant/v1/daemon_registry_pb";
import { ProjectInstallState } from "@/gen/reliant/v1/project_pb";
import {
  filterProjectsByMachine as filterProjects,
  machineResolver as resolveMachines,
  type ChatMachineContext,
  type MachineFilter,
} from "@reliantlabs/app-core/machine-filter";
import { defaultMachineDaemon } from "./chatMachine";

export {
  NO_MACHINE,
  chatMachineId,
  effectiveMachineFilter,
  chatMatchesMachineFilter,
  filterChatsByMachine,
  isMachineShown,
  toggleMachine,
  onlyMachine,
  countByMachine,
} from "@reliantlabs/app-core/machine-filter";
export type {
  MachineFilter,
  MachineFilterableChat,
  ChatMachineContext,
} from "@reliantlabs/app-core/machine-filter";

export type FilterableMachine = Pick<DaemonInfo, "daemonId" | "status"> &
  Partial<Pick<DaemonInfo, "daemonType" | "isDefault">>;

export function machineResolver(
  machines: ReadonlyArray<FilterableMachine>,
  workspaces: ReadonlyArray<{
    id: string;
    is_main: boolean;
    daemon_id?: string;
  }> = [],
): ChatMachineContext {
  return resolveMachines(defaultMachineDaemon(machines)?.daemonId, workspaces);
}

export interface MachineFilterableCheckout {
  project_id: string;
  daemon_id: string;
  install_state: ProjectInstallState;
}

export function filterProjectsByMachine<T extends { id: string }>(
  projects: T[],
  filter: MachineFilter,
  checkouts: ReadonlyArray<MachineFilterableCheckout> | undefined,
  listedChats: ReadonlyArray<{ projectId?: string }>,
): T[] {
  return filterProjects(
    projects,
    filter,
    checkouts,
    listedChats,
    (checkout) => checkout.install_state === ProjectInstallState.FAILED,
  );
}
