// Copyright (c) 2026 Reliant Labs

/**
 * New folder / Edit folder (project groups, owner 2026-11-29): a name and the
 * projects in it, and Delete. A folder only tidies projects: it has no access
 * setting (its Share button shares the projects in it, ShareDialog). Editing
 * one never changes who sees it; one only its owner sees says so.
 *
 * A project is in one folder and its owner picks it, so the list offers the
 * person's own projects and says which folder one would move out of. Someone
 * who may rename the folder (ProjectGroup.can_edit) also sees other people's
 * projects that are in it, and may take them out. Anyone else who sees the
 * folder may only add or take out their own.
 *
 * Every request is lib/projectGroups.ts folderRequest's. The server's refusal
 * (a name in use, an agent's login, an older server that keeps org folders to
 * admins) shows in the dialog; a folder that changed underneath is read again
 * before the person tries once more.
 *
 * A folder an older client made by tag rule keeps its rule: it can be renamed
 * or deleted, and the app no longer makes or changes one.
 *
 * The editor is mounted once, with the nav (ProjectSwitcher.tsx); opening it is
 * groupEditorStore's (openGroupEditor), and another surface's
 * `reliant:open-group-editor` (the new chat's scope picker) opens a new folder
 * and is told it was heard.
 */

import { useEffect, useId, useMemo, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";
import { Search } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Input from "@/components/forge-ui/input";
import Modal from "@/components/forge-ui/modal";
import {
  projectGroupServiceKeys,
  useCreateProjectGroup,
  useDeleteProjectGroup,
  useUpdateProjectGroup,
} from "@/hooks/project-group-service-hooks_gen";
import { useFolderCreators } from "@/hooks/useFolderCreators";
import { useOrgScope } from "@/lib/orgScope";
import {
  draftOfGroup,
  emptyGroupDraft,
  folderRequest,
  hasErrors,
  tagRuleLabel,
  validateGroupDraft,
  type GroupDraft,
  type ScopeGroup,
} from "@/lib/projectGroups";
import { latestPathname } from "@/lib/chatRoute";
import type { ProjectCatalogRow } from "@/services/projects/catalog";
import { useAuthStore } from "@/store/authStore";

import { useSelectorCatalog } from "../../Projects/ProjectSelector";
import { FOLDER_NAME_NOTE } from "../../Sharing/FolderShare";
import { ProjectMark } from "../ProjectMark";
import { closeGroupEditor, listenForGroupEditorRequests, useGroupEditorStore } from "./groupEditorStore";
import { GroupMark } from "./ScopeMarks";
import { useScopeActions, useScopeGroups, useScopeNow } from "./scopeActions";

/** Mounted once, with the nav: the editor for the target the store names, and the answer to other surfaces' requests. */
export function GroupEditor() {
  const target = useGroupEditorStore((state) => state.target);
  useEffect(() => listenForGroupEditorRequests(), []);
  if (!target) return null;
  // A new key per target: the form starts from it.
  return (
    <GroupEditorDialog
      key={target.mode === "edit" ? target.group.id : "new"}
      group={target.mode === "edit" ? target.group : null}
      onCreated={target.mode === "new" ? target.onCreated : undefined}
      onClose={closeGroupEditor}
    />
  );
}

function errorText(error: unknown): string {
  if (error instanceof ConnectError && error.code === Code.Aborted) {
    return "The folder changed while you were editing it. It has been read again: check it and save once more.";
  }
  return error instanceof Error && error.message ? error.message.replace(/^\[[a-z_]+\]\s*/, "") : "Something went wrong. Try again.";
}

export function GroupEditorDialog({
  group: opened,
  onClose,
  onCreated,
}: {
  group: ScopeGroup | null;
  onClose: () => void;
  /** A new folder's id, for the surface that asked for it (it selects it); without one the shell opens the folder. */
  onCreated?: (groupId: string) => void;
}) {
  const ids = { name: useId(), members: useId() };
  const { catalog } = useSelectorCatalog(undefined);
  const { groups } = useScopeGroups();
  // The folder as it is now.
  const group = opened ? (groups.find((candidate) => candidate.id === opened.id) ?? opened) : null;
  const { orgId } = useOrgScope();
  const selfId = useAuthStore((state) => state.user?.id);
  const creators = useFolderCreators(groups);
  const now = useScopeNow();
  const actions = useScopeActions(latestPathname());
  const [draft, setDraft] = useState<GroupDraft>(() => (opened ? draftOfGroup(opened) : emptyGroupDraft()));
  const [memberBaseline, setMemberBaseline] = useState(() => opened?.memberIds ?? []);
  const [tried, setTried] = useState(false);
  const [memberQuery, setMemberQuery] = useState("");
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [reread, setReread] = useState(false);
  const queryClient = useQueryClient();
  const create = useCreateProjectGroup({ meta: { silenceErrorToast: true } });
  const update = useUpdateProjectGroup({ meta: { silenceErrorToast: true } });
  const remove = useDeleteProjectGroup({ meta: { silenceErrorToast: true } });
  const busy = create.isPending || update.isPending || remove.isPending;
  const failure = create.error ?? update.error ?? remove.error;

  const canEdit = !group || group.canEdit;
  const byTag = group?.membership === "tag_rule";
  const folderOrg = group ? group.orgId : orgId;

  const rows = useMemo(
    () => (catalog?.rows ?? []).filter((row): row is ProjectCatalogRow => row.kind === "project").sort((a, b) => a.name.localeCompare(b.name)),
    [catalog],
  );
  const storedIds = group?.memberIds;
  // What can be ticked: the person's own projects, and, for an editor, whoever else's are in the folder.
  const offered = useMemo(
    () => rows.filter((row) => !row.shared || (canEdit && !!storedIds?.includes(row.project.id))),
    [rows, canEdit, storedIds],
  );
  const alsoHere = canEdit ? [] : rows.filter((row) => row.shared && storedIds?.includes(row.project.id));
  const otherGroups = useMemo(() => groups.filter((candidate) => candidate.id !== group?.id), [groups, group?.id]);
  const namesakesOf = group ? group.createdBy : selfId;
  const errors = canEdit
    ? validateGroupDraft(draft, {
        membership: group?.membership,
        otherNames: draft.name.trim() === group?.name ? [] : otherGroups.filter((g) => g.createdBy === namesakesOf).map((g) => g.name),
      })
    : {};
  const shown = tried ? errors : {};

  const set = (patch: Partial<GroupDraft>) => setDraft((prev) => ({ ...prev, ...patch }));
  const toggleMember = (id: string) =>
    set({ memberIds: draft.memberIds.includes(id) ? draft.memberIds.filter((x) => x !== id) : [...draft.memberIds, id] });

  const listed = useMemo(() => {
    const q = memberQuery.trim().toLowerCase();
    const filtered = q ? offered.filter((row) => row.name.toLowerCase().includes(q)) : offered;
    // The picked first, in the order picked; then the rest by name.
    const picked = draft.memberIds.flatMap((id) => filtered.find((row) => row.project.id === id) ?? []);
    return [...picked, ...filtered.filter((row) => !draft.memberIds.includes(row.project.id))];
    // Re-sorting on every check would move the row under the pointer: the order is fixed while the list is open.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [offered, memberQuery]);

  useEffect(() => setConfirmDelete(false), [draft]);

  // Read again after "the folder changed while you were editing it": start from what it is now.
  useEffect(() => {
    if (!reread) return;
    setReread(false);
    if (group) {
      setDraft(draftOfGroup(group));
      setMemberBaseline(group.memberIds);
    }
  }, [reread, group]);

  const onError = (error: unknown) => {
    if (error instanceof ConnectError && error.code === Code.Aborted) {
      void queryClient.invalidateQueries({ queryKey: projectGroupServiceKeys.all }).then(() => setReread(true));
    }
  };

  const save = () => {
    setTried(true);
    if (hasErrors(errors) || busy) return;
    if (group) {
      // Apply only the person's additions/removals to the latest membership.
      // A query refresh must not turn a rename into a stale replacement, or
      // discard a teammate's additions when the person edits other members.
      const removed = new Set(memberBaseline.filter((id) => !draft.memberIds.includes(id)));
      const added = draft.memberIds.filter((id) => !memberBaseline.includes(id));
      const memberIds = [...new Set([...group.memberIds.filter((id) => !removed.has(id)), ...added])];
      if (!canEdit && removed.size === 0 && added.length === 0) {
        onClose();
        return;
      }
      const request = canEdit
        ? folderRequest({ kind: "edit", group, name: draft.name, memberIds })
        : folderRequest({ kind: "members", group, memberIds });
      update.mutate(request, { onSuccess: onClose, onError });
      return;
    }
    create.mutate(folderRequest({ kind: "create", orgId, name: draft.name, memberIds: draft.memberIds }), {
      onSuccess: (res) => {
        onClose();
        const id = res.group?.id;
        if (!id) return;
        // The surface that asked selects it; else the new folder opens in the shell.
        if (onCreated) onCreated(id);
        else actions.goLens({ kind: "group", groupId: id });
      },
      onError,
    });
  };

  const del = () => {
    if (!group) return;
    if (!confirmDelete) {
      setConfirmDelete(true);
      return;
    }
    remove.mutate(
      { groupId: group.id },
      {
        onSuccess: () => {
          onClose();
          if (now.lens?.kind === "group" && now.lens.groupId === group.id) actions.goAll();
        },
      },
    );
  };

  /** The other folders a project is in, by name (two of one name by their creators). */
  const foldersOf = (projectId: string) =>
    otherGroups
      .filter((other) => other.memberIds.includes(projectId))
      .map((other) => (creators.has(other.id) ? `${other.name} (${creators.get(other.id)})` : other.name))
      .join(", ");

  return (
    <Modal
      open
      onClose={onClose}
      size="md"
      title={
        <span className="flex items-center gap-2.5">
          <GroupMark className="size-6" />
          {!group ? "New folder" : canEdit ? "Edit folder" : `Your projects in ${group.name}`}
        </span>
      }
      footer={
        <div className="flex w-full items-center gap-2">
          {group?.canEdit ? (
            <Button variant="ghost" className="mr-auto text-destructive-ink" onClick={del} disabled={busy} data-testid="group-editor-delete">
              {confirmDelete ? `Delete ${group.name}?` : "Delete folder"}
            </Button>
          ) : (
            <span className="mr-auto" />
          )}
          <Button variant="outline" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" loading={create.isPending || update.isPending} onClick={save} data-testid="group-editor-save">
            {group ? "Save changes" : "Create folder"}
          </Button>
        </div>
      }
    >
      <form
        className="space-y-5"
        onSubmit={(e) => {
          e.preventDefault();
          save();
        }}
        data-testid="group-editor"
      >
        {canEdit && (
          <div className="space-y-1.5">
            <label htmlFor={ids.name} className="block text-ui font-medium text-foreground">
              Name
            </label>
            <Input
              id={ids.name}
              value={draft.name}
              autoFocus
              maxLength={120}
              invalid={!!shown.name}
              placeholder="Platform"
              onChange={(e) => set({ name: e.target.value })}
              data-testid="group-editor-name"
            />
            {shown.name ? <p className="text-meta text-destructive-ink">{shown.name}</p> : null}
          </div>
        )}

        <div className="space-y-2">
          <div className="flex items-center justify-between gap-2">
            <span id={ids.members} className="text-ui font-medium text-foreground">
              Projects
            </span>
            {!byTag && <span className="shrink-0 text-meta text-muted-foreground">{draft.memberIds.length} selected</span>}
          </div>

          {byTag ? (
            <p className="rounded-lg border border-border px-3 py-2 text-meta text-muted-foreground" data-testid="group-editor-by-tag">
              Its {group.memberIds.length === 1 ? "project is" : `${group.memberIds.length} projects are`} chosen by tag (
              {tagRuleLabel(group.tagRule)}), which can no longer be changed here. To pick them yourself, delete this folder and make a new one.
            </p>
          ) : (
            <>
              <div className="flex h-9 items-center gap-2 rounded-lg border border-border px-3">
                <Search className="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
                <input
                  value={memberQuery}
                  onChange={(e) => setMemberQuery(e.target.value)}
                  placeholder={`Search ${offered.length} projects`}
                  aria-label="Search projects"
                  className="min-w-0 flex-1 bg-transparent text-ui text-foreground placeholder:text-muted-foreground focus:outline-none"
                />
              </div>
              <ul className="max-h-60 overflow-y-auto rounded-lg border border-border" aria-labelledby={ids.members} data-testid="group-editor-members">
                {listed.map((row) => {
                  const checked = draft.memberIds.includes(row.project.id);
                  const inFolder = !!storedIds?.includes(row.project.id);
                  const elsewhere = foldersOf(row.project.id);
                  const note = elsewhere
                    ? checked
                      ? inFolder
                        ? `Also in ${elsewhere}`
                        : `Moves out of ${elsewhere}`
                      : `In ${elsewhere}`
                    : row.shared
                      ? "Someone else’s"
                      : null;
                  return (
                    <li key={row.project.id} className="[&+&]:border-t [&+&]:border-border-subtle">
                      <label className="flex min-h-9 cursor-pointer flex-wrap items-center gap-x-2.5 px-3 py-1.5 hover:bg-foreground/5">
                        <input type="checkbox" className="size-4 accent-primary" checked={checked} onChange={() => toggleMember(row.project.id)} />
                        <ProjectMark name={row.name} id={row.project.id} className="size-5 text-meta" />
                        <span className="min-w-0 flex-1 truncate text-ui text-foreground">{row.name}</span>
                        {note ? (
                          <span className="min-w-0 truncate text-meta text-muted-foreground" data-testid={`group-editor-note-${row.project.id}`}>
                            {note}
                          </span>
                        ) : null}
                      </label>
                    </li>
                  );
                })}
                {listed.length === 0 ? (
                  <li className="px-3 py-2 text-meta text-muted-foreground">
                    {offered.length === 0 ? "You have no projects to add." : "No project matches."}
                  </li>
                ) : null}
              </ul>
              {shown.members ? <p className="text-meta text-destructive-ink">{shown.members}</p> : null}
              {alsoHere.length > 0 ? (
                <p className="text-meta text-muted-foreground" data-testid="group-editor-also-here">
                  Also in this folder: {alsoHere.map((row) => row.name).join(", ")}.
                </p>
              ) : null}
            </>
          )}
          <p className="text-meta text-muted-foreground" data-testid="group-editor-about">
            Only a project’s owner can put it in a folder, and it is in one folder at a time.
            {group?.visibility === "private" ? " Only you see this folder." : folderOrg ? ` ${FOLDER_NAME_NOTE}` : ""}
          </p>
        </div>

        {failure ? (
          <p role="alert" className="rounded-md border border-destructive/40 bg-background px-3 py-2 text-ui text-destructive-ink" data-testid="group-editor-error">
            {errorText(failure)}
          </p>
        ) : null}
      </form>
    </Modal>
  );
}
