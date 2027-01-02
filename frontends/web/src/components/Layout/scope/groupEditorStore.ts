// Copyright (c) 2026 Reliant Labs

/**
 * Which folder the editor is open on, if any: the switcher's New folder and
 * pencil, the nav's and the breadcrumb's Edit folder all open the one editor
 * (GroupEditor.tsx), mounted once with the nav.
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
  /** `onCreated`: the asking surface selects the new folder itself (else the shell opens it). */
  | { mode: "new"; onCreated?: (groupId: string) => void }
  | { mode: "edit"; group: ScopeGroup };

export const useGroupEditorStore = create<{ target: GroupEditorTarget | null }>(() => ({ target: null }));

export function openGroupEditor(target: GroupEditorTarget): void {
  useGroupEditorStore.setState({ target });
}

export function closeGroupEditor(): void {
  useGroupEditorStore.setState({ target: null });
}


/** Answer "+ New folder" requests from surfaces that do not own the editor; returns the unlisten. */
export function listenForGroupEditorRequests(): () => void {
  if (typeof window === "undefined") return () => {};
  const onRequest = (event: Event) => {
    event.preventDefault();
    openGroupEditor({ mode: "new", onCreated: groupEditorRequestOf(event).onCreated });
  };
  window.addEventListener(OPEN_GROUP_EDITOR_EVENT, onRequest);
  return () => window.removeEventListener(OPEN_GROUP_EDITOR_EVENT, onRequest);
}
