// Copyright (c) 2026 Reliant Labs

/**
 * PROJECT GROUPS AND TAGS AS SCOPES (owner, 2026-11-29): the pure model under
 * the scope switcher, the breadcrumb and the group editor.
 *
 *   ScopeGroup      a ProjectGroup as the UI reads it (ListProjectGroups: its
 *                   members already resolved for the viewer, server-side);
 *   resolveLens     a URL lens (`?group=`, `?tag=`) to the project ids it
 *                   shows: a group's members, or every listed project
 *                   carrying one of the tags (a tag rule is an OR, by name);
 *   foldUngrouped   which projects the switcher lists and which it folds;
 *   GroupDraft      the editor's form, validateGroupDraft its rules, and the
 *                   create / update requests it sends.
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
  ProjectGroupTagRuleSchema,
  UpdateProjectGroupRequestSchema,
  type CreateProjectGroupRequest,
  type ProjectGroup,
  type UpdateProjectGroupRequest,
} from "@/gen/reliant/v1/project_group_pb";

import { normalizeTag, type ScopeLens } from "./urlState/shellScope";

export type GroupVisibility = "private" | "org";
export type GroupMembership = "explicit" | "tag_rule";

export interface ScopeGroup {
  id: string;
  name: string;
  visibility: GroupVisibility;
  membership: GroupMembership;
  /** A tag rule's tags (an OR); [] for an explicit group. */
  tagRule: string[];
  /** The members the viewer may read, in group order. */
  memberIds: string[];
  /** Whether the viewer may change or delete it (the server decides: its creator, or an org admin for an org group). */
  canEdit: boolean;
  /** An explicit org group shares each project its editor adds that they own (ProjectGroup.share_added_projects). */
  shareAddedProjects?: boolean;
  /**
   * The group lists projects the viewer may not read: other people's private
   * projects (ProjectGroup.has_unreadable_members). Never which, or how many.
   */
  hasUnreadableMembers?: boolean;
}

export function scopeGroupFromProto(group: ProjectGroup): ScopeGroup {
  return {
    id: group.id,
    name: group.name,
    // A server that predates sharing reads as private.
    visibility: group.visibility === ResourceVisibility.ORG ? "org" : "private",
    membership: group.membership === ProjectGroupMembership.TAG_RULE ? "tag_rule" : "explicit",
    tagRule: [...group.tagRule],
    memberIds: [...group.memberProjectIds],
    canEdit: group.canEdit,
    shareAddedProjects: group.shareAddedProjects,
    hasUnreadableMembers: group.hasUnreadableMembers,
  };
}

/**
 * Whether an org group resolves to nothing for the viewer only because its
 * projects are private to other people: it says so, rather than look empty
 * or broken. Never how many there are, or which.
 */
/** What an org group whose projects are not shared with the viewer says in place of its members. */
export const NOT_SHARED_WITH_YOU = "Its projects aren’t shared with you yet";

export function groupNotSharedWithViewer(group: Pick<ScopeGroup, "visibility" | "memberIds" | "hasUnreadableMembers">): boolean {
  return group.visibility === "org" && group.memberIds.length === 0 && !!group.hasUnreadableMembers;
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

// ── The group editor ────────────────────────────────────────────────────────

/** CreateProjectGroupRequest's limits. */
export const GROUP_NAME_MAX = 100;
export const GROUP_MEMBERS_MAX = 200;
export const GROUP_TAGS_MAX = 20;

export interface GroupDraft {
  name: string;
  membership: GroupMembership;
  /** Explicit members, in order. */
  memberIds: string[];
  /** The tag rule (an OR). */
  tagRule: string[];
  visibility: GroupVisibility;
  /** "Share projects added to this group later" (an explicit org group's only). */
  shareAddedProjects?: boolean;
}

export type GroupDraftField = "name" | "members" | "tagRule" | "visibility";
export type GroupDraftErrors = Partial<Record<GroupDraftField, string>>;

/** A new group's form: explicit, just me (anyone may make one; sharing it is an admin's). */
export function emptyGroupDraft(): GroupDraft {
  return { name: "", membership: "explicit", memberIds: [], tagRule: [], visibility: "private" };
}

export function draftOfGroup(group: ScopeGroup): GroupDraft {
  return {
    name: group.name,
    membership: group.membership,
    memberIds: [...group.memberIds],
    tagRule: [...group.tagRule],
    visibility: group.visibility,
    shareAddedProjects: !!group.shareAddedProjects,
  };
}

/** Whether `draft` keeps "share projects added later" on: only an explicit org group can. */
export function sharesAddedProjects(draft: GroupDraft): boolean {
  return !!draft.shareAddedProjects && draft.visibility === "org" && draft.membership === "explicit";
}

/** What the group editor needs of a project to offer sharing it. */
export interface ShareableScopeProject extends ScopeProject {
  /** The viewer owns it and may share it (components/Sharing canShareProject). */
  shareable: boolean;
  /** Already shared with the org. */
  shared: boolean;
}

/**
 * The projects of `draft` (its picked members, or what its tag rule matches
 * now) the viewer could share with the org: their own, still private, in the
 * group's order. Empty unless the draft is an org group. Another person's
 * project is never among them: only its owner shares it.
 */
export function privateOwnMembers(draft: GroupDraft, projects: readonly ShareableScopeProject[]): ShareableScopeProject[] {
  if (draft.visibility !== "org") return [];
  const members =
    draft.membership === "explicit"
      ? draft.memberIds.flatMap((id) => projects.find((p) => p.id === id) ?? [])
      : (projectsTagged(projects, draft.tagRule) as ShareableScopeProject[]);
  return members.filter((p) => p.shareable && !p.shared);
}

/**
 * What stops `draft` from being saved, by field. `isAdmin`: the viewer is an
 * owner or admin of the org (only they may share a group with the org).
 * `otherNames`: the names of the viewer's other groups (a second "Platform"
 * would be two switcher rows nobody can tell apart).
 */
export function validateGroupDraft(
  draft: GroupDraft,
  { isAdmin, otherNames = [], wasOrg = false }: { isAdmin: boolean; otherNames?: readonly string[]; wasOrg?: boolean },
): GroupDraftErrors {
  const errors: GroupDraftErrors = {};
  const name = draft.name.trim();
  if (!name) errors.name = "Give the group a name.";
  else if (name.length > GROUP_NAME_MAX) errors.name = `At most ${GROUP_NAME_MAX} characters.`;
  else if (otherNames.some((other) => other.trim().toLowerCase() === name.toLowerCase())) errors.name = "You already have a group with this name.";
  if (draft.membership === "explicit") {
    if (draft.memberIds.length === 0) errors.members = "Pick at least one project.";
    else if (draft.memberIds.length > GROUP_MEMBERS_MAX) errors.members = `At most ${GROUP_MEMBERS_MAX} projects.`;
  } else if (draft.tagRule.length === 0) errors.tagRule = "Add at least one tag.";
  else if (draft.tagRule.length > GROUP_TAGS_MAX) errors.tagRule = `At most ${GROUP_TAGS_MAX} tags.`;
  else if (draft.tagRule.some((tag) => normalizeTag(tag) !== tag)) errors.tagRule = "Tags are key:value, like team:mobile.";
  // Sharing with the org is an admin's; an org group an admin made stays shared when someone else may edit it.
  if (draft.visibility === "org" && !isAdmin && !wasOrg) errors.visibility = "Only an org owner or admin can share a group with everyone.";
  return errors;
}

export function hasErrors(errors: GroupDraftErrors): boolean {
  return Object.keys(errors).length > 0;
}

const VISIBILITY: Record<GroupVisibility, ResourceVisibility> = { private: ResourceVisibility.PRIVATE, org: ResourceVisibility.ORG };
const MEMBERSHIP: Record<GroupMembership, ProjectGroupMembership> = {
  explicit: ProjectGroupMembership.EXPLICIT,
  tag_rule: ProjectGroupMembership.TAG_RULE,
};

/**
 * `shareProjectIds`: the viewer's own private members to share with the org in
 * the same call (privateOwnMembers), for an org group only.
 */
export function createGroupRequest(draft: GroupDraft, orgId: string | null | undefined, shareProjectIds: readonly string[] = []): CreateProjectGroupRequest {
  const explicit = draft.membership === "explicit";
  return create(CreateProjectGroupRequestSchema, {
    orgId: orgId ?? undefined,
    name: draft.name.trim(),
    visibility: VISIBILITY[draft.visibility],
    membership: MEMBERSHIP[draft.membership],
    memberProjectIds: explicit ? draft.memberIds : [],
    tagRule: explicit ? [] : draft.tagRule,
    shareProjectIds: draft.visibility === "org" ? [...shareProjectIds] : [],
    shareAddedProjects: sharesAddedProjects(draft),
  });
}

/**
 * The fields `draft` changes from `group`: unset fields are left alone
 * (UpdateProjectGroupRequest). `shareProjectIds` as createGroupRequest's;
 * `keepPrivateProjectIds` are the projects the person left unticked, which
 * the server must not share even while the group shares what is added.
 */
export function updateGroupRequest(
  group: ScopeGroup,
  draft: GroupDraft,
  shareProjectIds: readonly string[] = [],
  keepPrivateProjectIds: readonly string[] = [],
): UpdateProjectGroupRequest {
  const name = draft.name.trim();
  const explicit = draft.membership === "explicit";
  const sameList = (a: readonly string[], b: readonly string[]) => a.length === b.length && a.every((x, i) => x === b[i]);
  return create(UpdateProjectGroupRequestSchema, {
    groupId: group.id,
    name: name !== group.name ? name : undefined,
    visibility: draft.visibility !== group.visibility ? VISIBILITY[draft.visibility] : undefined,
    membership: draft.membership !== group.membership ? MEMBERSHIP[draft.membership] : undefined,
    members:
      explicit && (draft.membership !== group.membership || !sameList(draft.memberIds, group.memberIds))
        ? create(ProjectGroupMembersSchema, { projectIds: draft.memberIds })
        : undefined,
    tagRule:
      !explicit && (draft.membership !== group.membership || !sameList(draft.tagRule, group.tagRule))
        ? create(ProjectGroupTagRuleSchema, { tags: draft.tagRule })
        : undefined,
    shareProjectIds: draft.visibility === "org" ? [...shareProjectIds] : [],
    keepPrivateProjectIds: [...keepPrivateProjectIds],
    // Only an explicit org group carries it; making the group private or a tag rule clears it on the server.
    shareAddedProjects:
      draft.visibility === "org" && draft.membership === "explicit" && sharesAddedProjects(draft) !== !!group.shareAddedProjects
        ? sharesAddedProjects(draft)
        : undefined,
  });
}
