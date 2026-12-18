// Copyright (c) 2026 Reliant Labs

/**
 * The group a new chat is started on, when it is started on one
 * (lib/chatScope.ts). Null: the chat is started on the current project (the
 * project store's, which openChat already points at the shell's project).
 *
 * The default follows the shell (owner, 2026-11-29): while the shell is on a
 * group, a new chat starts on it, and moving the shell to another group (or
 * off groups) moves the draft with it. A pick in the composer's scope chip
 * holds until the shell moves, or the chat it was for has started.
 *
 * Read and written only through these functions, so its source can move to
 * the URL (`/new?group=`) once lib/urlState/shellScope.ts carries the group
 * param, without touching a caller.
 */

import { create } from "zustand";
import { useShellScopeStore } from "../lib/urlState/shellScopeStore";

interface Draft {
  /** The draft's group; null for the current project. */
  groupId: string | null;
  /** The shell group the draft last followed; undefined before the first. */
  followed: string | null | undefined;
}

const useDraftStore = create<Draft>(() => ({ groupId: null, followed: undefined }));

/** The new chat's group (null: its project). */
export function useNewChatGroupId(): string | null {
  return useDraftStore((draft) => draft.groupId);
}

export function getNewChatGroupId(): string | null {
  return useDraftStore.getState().groupId;
}

/** Start the new chat on `groupId` (null: on the current project). */
export function setNewChatGroup(groupId: string | null): void {
  useDraftStore.setState({ groupId });
}

/** An explicit New chat action starts from the shell's current baseline. */
export function setNewChatGroupForNavigation(groupId: string | null): void {
  const lens = useShellScopeStore.getState().published?.lens;
  const followed = lens?.kind === "group" ? lens.groupId : null;
  useDraftStore.setState({ groupId, followed });
}

/**
 * Follow the shell's group: a change of it becomes the draft's scope. An
 * explicit navigation establishes a fresh baseline, even after an earlier
 * visit followed a different shell group.
 */
export function followShellGroup(shellGroupId: string | null): void {
  const { followed, groupId } = useDraftStore.getState();
  if (followed === shellGroupId) return;
  if (followed === undefined && groupId !== null) {
    useDraftStore.setState({ followed: shellGroupId });
    return;
  }
  useDraftStore.setState({ followed: shellGroupId, groupId: shellGroupId });
}

/** The chat started: the next new chat starts from the shell's scope again. */
export function resetNewChatScope(): void {
  const { followed } = useDraftStore.getState();
  useDraftStore.setState({ groupId: followed ?? null });
}

/** Tests: forget the draft. */
export function resetNewChatScopeForTests(): void {
  useDraftStore.setState({ groupId: null, followed: undefined });
}
