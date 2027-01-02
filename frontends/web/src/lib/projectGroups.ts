// Copyright (c) 2026 Reliant Labs

/**
 * FOLDERS AND TAGS AS SCOPES (owner, 2026-11-29): the pure model under the
 * scope switcher, the breadcrumb, the folder editor and folder sharing. A
 * folder is the API's ProjectGroup; the screens only ever say "folder".
 *
 *   ScopeGroup      a ProjectGroup as the UI reads it (ListProjectGroups: its
 *                   members already resolved for the viewer, server-side);
 *   resolveLens     a URL lens (`?group=`, `?tag=`) to the project ids it
 *                   shows: a group's members, or every listed project
 *                   carrying one of the tags (a tag rule is an OR, by name);
 *   foldUngrouped   which projects the switcher lists and which it folds;
 *   GroupDraft      the editor's form and validateGroupDraft its rules;
 *   folderRequest   the ONE builder of every create and update the folder
 *                   screens send (projectGroups.folderRequests.test.ts holds
 *                   every screen to it).
 *
 * A group never widens access: the server resolves members per viewer, and
 * this model only ever narrows them further to the projects listed.
 *
 * Pure: no React, no RPCs.
 */

import { create } from "@bufbuild/protobuf";

import { ResourceVisibility } from "@/gen/reliant/v1/common_pb";
import {
  CreateProjectGroupRequestSchema,
  ProjectGroupMembersSchema,
  ProjectGroupMembership,
  UpdateProjectGroupRequestSchema,
  type CreateProjectGroupRequest,
  type ProjectGroup,
  type UpdateProjectGroupRequest,
} from "@/gen/reliant/v1/project_group_pb";

import type { ScopeLens } from "./urlState/shellScope";

export type GroupMembership = "explicit" | "tag_rule";

export interface ScopeGroup {
  id: string;
  name: string;
  /** The org it belongs to; null in a deployment with no organizations. */
  orgId: string | null;
  /** Who made it: shown when two folders have one name. */
  createdBy: string;
  /**
   * "private": only its creator sees it. There is no setting for it: a folder
   * made here is the org's, and a private one stays private until its owner
   * shares projects from it.
   */
  visibility: "private" | "org";
  /** "tag_rule" (deprecated) only for a folder an older client made one. */
  membership: GroupMembership;
  /** A tag rule's tags (an OR); [] for an explicit group. */
  tagRule: string[];
  /** The members the viewer may read, in group order. */
  memberIds: string[];
  /**
   * Whether the viewer may rename or delete it (the server decides: its
   * creator, or an org admin). Anyone who sees a folder may still add and take
   * out their own projects.
   */
  canEdit: boolean;
}

export function scopeGroupFromProto(group: ProjectGroup): ScopeGroup {
  return {
    id: group.id,
    name: group.name,
    orgId: group.orgId || null,
    createdBy: group.createdByUserId,
    // Unset reads as private: nothing is widened on a guess.
    visibility: group.visibility === ResourceVisibility.ORG ? "org" : "private",
    membership: group.membership === ProjectGroupMembership.TAG_RULE ? "tag_rule" : "explicit",
    tagRule: [...group.tagRule],
    memberIds: [...group.memberProjectIds],
    canEdit: group.canEdit,
  };
}

/** What the model needs of a project. */
export interface ScopeProject {
  id: string;
  name: string;
  tags?: readonly string[];
}

/** Whether `project` carries any of `tags`. */
export function carriesAnyTag(project: ScopeProject, tags: readonly string[]): boolean {
  return !!project.tags?.some((tag) => tags.includes(tag));
}

const byName = (a: ScopeProject, b: ScopeProject) => a.name.localeCompare(b.name);

/** The listed projects carrying any of `tags`, by name (a tag rule's order). */
export function projectsTagged(projects: readonly ScopeProject[], tags: readonly string[]): ScopeProject[] {
  return projects.filter((project) => carriesAnyTag(project, tags)).sort(byName);
}

/** A tag rule as a person reads it: `team:mobile or kind:expo`. */
export function tagRuleLabel(tags: readonly string[]): string {
  return tags.join(" or ");
}

export interface ResolvedLens {
  /** The projects the lens shows, in its order. */
  ids: string[];
  /** Its name: the group's, or its tags. Null for a group not (yet) known. */
  name: string | null;
  /** The group, for a group lens that is known. */
  group: ScopeGroup | null;
  /** False while what it needs has not loaded; a group that is not listed once loaded is `missing`. */
  ready: boolean;
  missing: boolean;
}

/**
 * The projects `lens` shows. `groups` undefined: still loading. `projects`
 * undefined: the list has not loaded, so a group's members are taken as the
 * server resolved them; once it has, only those listed remain. A tag needs
 * the list (tags live on the projects).
 */
export function resolveLens(
  lens: ScopeLens,
  groups: readonly ScopeGroup[] | undefined,
  projects: readonly ScopeProject[] | undefined,
): ResolvedLens {
  if (lens.kind === "tag") {
    const name = tagRuleLabel(lens.tags);
    if (!projects) return { ids: [], name, group: null, ready: false, missing: false };
    return { ids: projectsTagged(projects, lens.tags).map((p) => p.id), name, group: null, ready: true, missing: false };
  }
  if (!groups) return { ids: [], name: null, group: null, ready: false, missing: false };
  const group = groups.find((candidate) => candidate.id === lens.groupId) ?? null;
  if (!group) return { ids: [], name: null, group: null, ready: true, missing: true };
  const listed = projects ? new Set(projects.map((p) => p.id)) : null;
  // The server resolved the members for the viewer: they stand until the list says which of them are listed here.
  return { ids: group.memberIds.filter((id) => !listed || listed.has(id)), name: group.name, group, ready: true, missing: false };
}

/** The names of the groups `projectId` is in, in the groups' order. */
export function groupNamesOf(projectId: string, groups: readonly ScopeGroup[]): string[] {
  return groups.filter((group) => group.memberIds.includes(projectId)).map((group) => group.name);
}

/**
 * The switcher's project list: the projects in some group (or pinned, or the
 * one in view) are listed; the rest are folded under "N ungrouped" unless the
 * person asked to see them (`showUngrouped`), or there are no groups at all,
 * when nothing is folded.
 */
export function foldUngrouped<T>(
  projects: readonly T[],
  groups: readonly ScopeGroup[],
  {
    keep = [],
    showUngrouped = false,
    idOf = (project) => (project as { id: string }).id,
  }: { keep?: readonly string[]; showUngrouped?: boolean; idOf?: (project: T) => string } = {},
): { listed: T[]; folded: T[] } {
  if (showUngrouped || groups.length === 0) return { listed: [...projects], folded: [] };
  const grouped = new Set(groups.flatMap((group) => group.memberIds));
  const listed: T[] = [];
  const folded: T[] = [];
  for (const project of projects) {
    const id = idOf(project);
    if (grouped.has(id) || keep.includes(id)) listed.push(project);
    else folded.push(project);
  }
  return { listed, folded };
}

/** Every tag the listed projects carry, with how many carry it: most first, then by name. */
export function tagCountsOf(projects: readonly ScopeProject[]): { tag: string; count: number }[] {
  const counts = new Map<string, number>();
  for (const project of projects) for (const tag of new Set(project.tags ?? [])) counts.set(tag, (counts.get(tag) ?? 0) + 1);
  return [...counts].map(([tag, count]) => ({ tag, count })).sort((a, b) => b.count - a.count || a.tag.localeCompare(b.tag));
}

// ── The folder editor ───────────────────────────────────────────────────────

/** CreateProjectGroupRequest's limits. */
export const GROUP_NAME_MAX = 100;
export const GROUP_MEMBERS_MAX = 200;

export interface GroupDraft {
  name: string;
  /** Its projects, in order. */
  memberIds: string[];
}

export type GroupDraftField = "name" | "members";
export type GroupDraftErrors = Partial<Record<GroupDraftField, string>>;

export function emptyGroupDraft(): GroupDraft {
  return { name: "", memberIds: [] };
}

export function draftOfGroup(group: ScopeGroup): GroupDraft {
  return { name: group.name, memberIds: [...group.memberIds] };
}

/**
 * What stops `draft` from being saved, by field. `otherNames`: the names of
 * the viewer's other folders (a second "Platform" of their own would be two
 * switcher rows with nothing to tell them apart). A tag-rule folder lists no
 * projects to check.
 */
export function validateGroupDraft(
  draft: GroupDraft,
  { otherNames = [], membership = "explicit" }: { otherNames?: readonly string[]; membership?: GroupMembership } = {},
): GroupDraftErrors {
  const errors: GroupDraftErrors = {};
  const name = draft.name.trim();
  if (!name) errors.name = "Give the folder a name.";
  else if (name.length > GROUP_NAME_MAX) errors.name = `At most ${GROUP_NAME_MAX} characters.`;
  else if (otherNames.some((other) => other.trim().toLowerCase() === name.toLowerCase())) errors.name = "You already have a folder with this name.";
  if (membership === "explicit") {
    if (draft.memberIds.length === 0) errors.members = "Pick at least one project.";
    else if (draft.memberIds.length > GROUP_MEMBERS_MAX) errors.members = `At most ${GROUP_MEMBERS_MAX} projects.`;
  }
  return errors;
}

export function hasErrors(errors: GroupDraftErrors): boolean {
  return Object.keys(errors).length > 0;
}

// ── What the folder screens send ────────────────────────────────────────────

export interface NewFolder {
  kind: "create";
  orgId: string | null | undefined;
  name: string;
  memberIds: readonly string[];
}

export type FolderEdit =
  /** Its name and projects, from someone who may edit it. */
  | { kind: "edit"; group: ScopeGroup; name: string; memberIds: readonly string[] }
  /** The viewer adding or taking out their own projects in a folder they may not edit. */
  | { kind: "members"; group: ScopeGroup; memberIds: readonly string[] }
  /** Sharing the viewer's own projects in it, in a folder they may edit. */
  | { kind: "share"; group: ScopeGroup; projectIds: readonly string[] };

/**
 * The request for one change to a folder. Every folder screen builds its
 * request here, because two things must be on all of them:
 *
 *   folder_rules          the opt-in for a folder's rules (owners pick, one
 *                         folder each). Without it the server uses the old
 *                         group rules.
 *   share_added_projects  false: a folder never shares what is added to it,
 *                         and one that had that on has it turned off.
 *
 * A new folder is the org's, seen by those who can open a project in it
 * (PRIVATE where there are no organizations, which refuses ORG). Editing never
 * changes who sees a folder: visibility left out keeps a private one private.
 * Sharing projects from a folder is its owner's choice to show it, so that
 * sends ORG. Someone who may not edit it sends their member change alone: the
 * server refuses anything else from them.
 */
export function folderRequest(change: NewFolder): CreateProjectGroupRequest;
export function folderRequest(change: FolderEdit): UpdateProjectGroupRequest;
export function folderRequest(change: NewFolder | FolderEdit): CreateProjectGroupRequest | UpdateProjectGroupRequest {
  if (change.kind === "create") {
    return create(CreateProjectGroupRequestSchema, {
      orgId: change.orgId ?? undefined,
      name: change.name.trim(),
      visibility: change.orgId ? ResourceVisibility.ORG : ResourceVisibility.PRIVATE,
      membership: ProjectGroupMembership.EXPLICIT,
      memberProjectIds: [...change.memberIds],
      shareAddedProjects: false,
      folderRules: true,
    });
  }
  const { group } = change;
  const base = { groupId: group.id, folderRules: true };
  const members = (ids: readonly string[]) => create(ProjectGroupMembersSchema, { projectIds: [...ids] });
  if (change.kind === "members") return create(UpdateProjectGroupRequestSchema, { ...base, members: members(change.memberIds) });

  if (change.kind === "share") {
    return create(UpdateProjectGroupRequestSchema, { ...base, visibility: ResourceVisibility.ORG, shareAddedProjects: false, shareProjectIds: [...change.projectIds] });
  }

  const name = change.name.trim();
  const sameMembers = change.memberIds.length === group.memberIds.length && change.memberIds.every((id, i) => id === group.memberIds[i]);
  return create(UpdateProjectGroupRequestSchema, {
    ...base,
    visibility: group.visibility === "org" ? ResourceVisibility.ORG : undefined,
    shareAddedProjects: false,
    name: name !== group.name ? name : undefined,
    members: group.membership === "explicit" && !sameMembers ? members(change.memberIds) : undefined,
  });
}

/**
 * Who made each folder whose name another one has too ("by you", "by Sam"),
 * by folder id: what tells the two apart in a list. Folders with a name of
 * their own have no entry.
 */
export function creatorsOfNamesakes(
  groups: readonly ScopeGroup[],
  names: ReadonlyMap<string, string>,
  selfId: string | null | undefined,
): Map<string, string> {
  const key = (group: ScopeGroup) => group.name.trim().toLowerCase();
  const count = new Map<string, number>();
  for (const group of groups) count.set(key(group), (count.get(key(group)) ?? 0) + 1);
  return new Map(
    groups
      .filter((group) => (count.get(key(group)) ?? 0) > 1)
      .map((group) => [group.id, group.createdBy === selfId ? "by you" : `by ${names.get(group.createdBy) ?? "a member"}`]),
  );
}
