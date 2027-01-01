// Copyright (c) 2026 Reliant Labs

/**
 * Which group the editor is open on, if any: the switcher's New group and
 * pencil, the breadcrumb's Edit group and Settings all open the one editor
 * (GroupEditor.tsx), mounted once with the nav. The switcher's Share opens
 * the share step on its own there (GroupShareDialog).
 *
 * A surface that does not own the editor (the new chat's scope picker, which
 * cannot import the shell) asks for it with lib/groupEditorRequest.ts
 * (requestGroupEditor); the mounted editor answers it
 * (listenForGroupEditorRequests).
 */

import { create } from "zustand";

import { groupEditorRequestOf, OPEN_GROUP_EDITOR_EVENT } from "@/lib/groupEditorRequest";
import type { ScopeGroup } from "@/lib/projectGroups";

export type GroupEditorTarget =
  /** `onCreated`: the asking surface selects the new group itself (else the shell opens it). */
  | { mode: "new"; onCreated?: (groupId: string) => void }
  | { mode: "edit"; group: ScopeGroup }
  /** `candidates`: the group's projects private to the person, as the asking surface listed them. */
  | { mode: "share"; group: ScopeGroup; candidates: { id: string; name: string }[] };

export const useGroupEditorStore = create<{ target: GroupEditorTarget | null }>(() => ({ target: null }));

export function openGroupEditor(target: GroupEditorTarget): void {
  useGroupEditorStore.setState({ target });
}

export function closeGroupEditor(): void {
  useGroupEditorStore.setState({ target: null });
}


/** Answer "+ New group" requests from surfaces that do not own the editor; returns the unlisten. */
export function listenForGroupEditorRequests(): () => void {
  if (typeof window === "undefined") return () => {};
  const onRequest = (event: Event) => {
    event.preventDefault();
    openGroupEditor({ mode: "new", onCreated: groupEditorRequestOf(event).onCreated });
  };
  window.addEventListener(OPEN_GROUP_EDITOR_EVENT, onRequest);
  return () => window.removeEventListener(OPEN_GROUP_EDITOR_EVENT, onRequest);
}
