// Copyright (c) 2026 Reliant Labs

/**
 * "+ New folder" from a surface that does not own the folder editor (the new
 * chat's scope picker, which cannot import the shell): a request, answered
 * by the editor the nav mounts (components/Layout/scope/GroupEditor.tsx,
 * listenForGroupEditorRequests in groupEditorStore.ts).
 *
 * The asker dispatches OPEN_GROUP_EDITOR_EVENT; the mounted editor opens on a
 * new group and calls `preventDefault()` to say it did. Once the group is
 * saved, `onCreated` gets its id, so the asking surface selects it itself
 * (else the shell opens the new group).
 */

export const OPEN_GROUP_EDITOR_EVENT = "reliant:open-group-editor";

export interface GroupEditorRequest {
  /** Called with the new group's id once it is saved. */
  onCreated?: (groupId: string) => void;
}

/** Ask the mounted group editor to open on a new group; false when none answered (no nav on screen). */
export function requestGroupEditor(request: GroupEditorRequest = {}): boolean {
  if (typeof window === "undefined") return false;
  const event = new CustomEvent<GroupEditorRequest>(OPEN_GROUP_EDITOR_EVENT, { detail: request, cancelable: true });
  window.dispatchEvent(event);
  return event.defaultPrevented;
}

/** The request an OPEN_GROUP_EDITOR_EVENT carries, read defensively (any window script can dispatch it). */
export function groupEditorRequestOf(event: Event): GroupEditorRequest {
  const detail = (event as CustomEvent<GroupEditorRequest | null>).detail;
  return { onCreated: typeof detail?.onCreated === "function" ? detail.onCreated : undefined };
}
