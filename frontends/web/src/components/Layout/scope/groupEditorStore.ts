// Copyright (c) 2026 Reliant Labs

/**
 * Which group the editor is open on, if any: the switcher's New group and
 * pencil, the breadcrumb's Edit group and Settings all open the one editor
 * (GroupEditor.tsx), mounted once with the nav.
 *
 * A surface that does not own the editor (the new chat's scope picker, which
 * cannot import the shell) asks for it with a window event,
 * OPEN_GROUP_EDITOR_EVENT, whose `detail.onCreated` gets the new group's id;
 * the mounted editor answers with preventDefault() (listenForGroupEditorRequests).
 */

import { create } from "zustand";

import type { ScopeGroup } from "@/lib/projectGroups";

export type GroupEditorTarget =
  /** `onCreated`: the asking surface selects the new group itself (else the shell opens it). */
  | { mode: "new"; onCreated?: (groupId: string) => void }
  | { mode: "edit"; group: ScopeGroup };

export const useGroupEditorStore = create<{ target: GroupEditorTarget | null }>(() => ({ target: null }));

export function openGroupEditor(target: GroupEditorTarget): void {
  useGroupEditorStore.setState({ target });
}

export function closeGroupEditor(): void {
  useGroupEditorStore.setState({ target: null });
}

/** The request event's name: lib/groupEditorRequest.ts (the new chat's picker) dispatches it. */
export const OPEN_GROUP_EDITOR_EVENT = "reliant:open-group-editor";

/** Answer "+ New group" requests from surfaces that do not own the editor; returns the unlisten. */
export function listenForGroupEditorRequests(): () => void {
  if (typeof window === "undefined") return () => {};
  const onRequest = (event: Event) => {
    const detail = (event as CustomEvent<{ onCreated?: (groupId: string) => void } | null>).detail;
    event.preventDefault();
    openGroupEditor({ mode: "new", onCreated: typeof detail?.onCreated === "function" ? detail.onCreated : undefined });
  };
  window.addEventListener(OPEN_GROUP_EDITOR_EVENT, onRequest);
  return () => window.removeEventListener(OPEN_GROUP_EDITOR_EVENT, onRequest);
}
