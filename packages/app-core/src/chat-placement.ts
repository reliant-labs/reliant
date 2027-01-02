/**
 * Where a chat lives, and what its owner may do about it: move a project's
 * chat to another project, or continue a chat that has no project in one.
 */

import { CHAT_ACTIVITY } from "./chat-visibility";

/** ChatState.ARCHIVED (chat.proto). */
const ARCHIVED = 3;

export const CONTINUE_IN_PROJECT_LABEL = "Continue in a project…";

/** All entry points distinguish a regular-chat copy from an in-place project move. */
export function chatPlacementAction(
  chat: { generalChat?: boolean; viewerAccess?: boolean; state?: number } | undefined,
) {
  if (!chat || chat.viewerAccess || chat.state === ARCHIVED) return undefined;
  return chat.generalChat
    ? { kind: "continue", label: CONTINUE_IN_PROJECT_LABEL } as const
    : { kind: "move", label: "Move to project…" } as const;
}

/** The chat may move now: idle, or stopped on an error. */
export function canMoveNow(activity: number | undefined): boolean {
  return (
    activity === undefined || activity === CHAT_ACTIVITY.IDLE || activity === CHAT_ACTIVITY.ERROR
  );
}

/** Where the chat would run in a project, for one row of the picker. */
export interface MoveTarget {
  /** The server would accept the move. */
  movable: boolean;
  hint: string;
}

/** A project on a machine; `installed` once its checkout is there. */
export interface ProjectInstall {
  projectId: string;
  daemonId: string;
  installed: boolean;
}

/**
 * The machine a project's row promises, by the server's rule: the chat's own
 * machine when it has the project (or the project is installed nowhere, so any
 * machine is accepted), else one that has it, else none — a project still
 * being set up everywhere cannot take the chat yet.
 */
export function moveTarget(
  installs: readonly ProjectInstall[],
  projectId: string,
  chat: { activeDaemonId?: string; noMachine?: boolean },
): MoveTarget {
  if (chat.noMachine) return { movable: true, hint: "Stays without a machine" };
  const rows = installs.filter((row) => row.projectId === projectId);
  if (rows.length === 0) return { movable: true, hint: "Not set up on a machine yet" };
  const ready = rows.filter((row) => row.installed);
  if (chat.activeDaemonId && ready.some((row) => row.daemonId === chat.activeDaemonId)) {
    return { movable: true, hint: "On this chat's machine" };
  }
  if (ready.length > 0) return { movable: true, hint: "Moves to a machine that has it" };
  return { movable: false, hint: "Not set up on any of your machines yet" };
}
