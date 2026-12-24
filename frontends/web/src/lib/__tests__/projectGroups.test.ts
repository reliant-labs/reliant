// Copyright (c) 2026 Reliant Labs

import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { ResourceVisibility } from "@/gen/reliant/v1/common_pb";
import { ProjectGroupMembership, ProjectGroupSchema } from "@/gen/reliant/v1/project_group_pb";

import {
  createGroupRequest,
  draftOfGroup,
  emptyGroupDraft,
  foldUngrouped,
  groupNamesOf,
  hasErrors,
  projectsTagged,
  resolveLens,
  scopeGroupFromProto,
  tagCountsOf,
  updateGroupRequest,
  validateGroupDraft,
  type GroupDraft,
  type ScopeGroup,
  type ScopeProject,
} from "../projectGroups";

const projects: ScopeProject[] = [
  { id: "forge", name: "forge", tags: ["team:platform"] },
  { id: "reliant", name: "reliant", tags: ["team:platform", "tier:prod"] },
  { id: "taskapp-2", name: "taskapp-2", tags: ["kind:expo"] },
  { id: "taskapp", name: "taskapp", tags: ["team:mobile"] },
  { id: "temp", name: "temp" },
];

const group = (fields: Partial<ScopeGroup> & Pick<ScopeGroup, "id" | "name">): ScopeGroup => ({
  visibility: "org",
  membership: "explicit",
  tagRule: [],
  memberIds: [],
  canEdit: true,
  ...fields,
});

const platform = group({ id: "g-platform", name: "Platform", memberIds: ["forge", "reliant", "gone"] });
const mobile = group({ id: "g-mobile", name: "Mobile", membership: "tag_rule", tagRule: ["team:mobile", "kind:expo"], memberIds: ["taskapp", "taskapp-2"] });

describe("a group as the UI reads it", () => {
  it("maps the wire group, an unset visibility read as private", () => {
    const wire = create(ProjectGroupSchema, {
      id: "g",
      name: "Mobile",
      visibility: ResourceVisibility.UNSPECIFIED,
      membership: ProjectGroupMembership.TAG_RULE,
      tagRule: ["team:mobile"],
      memberProjectIds: ["taskapp"],
      canEdit: false,
    });
    expect(scopeGroupFromProto(wire)).toEqual({
      id: "g",
      name: "Mobile",
      visibility: "private",
      membership: "tag_rule",
      tagRule: ["team:mobile"],
      memberIds: ["taskapp"],
      canEdit: false,
      shareAddedProjects: false,
      hasUnreadableMembers: false,
    });
  });
});

describe("resolveLens: the projects a group or a tag shows", () => {
  it("a group shows its members in group order, narrowed to the projects listed", () => {
    expect(resolveLens({ kind: "group", groupId: "g-platform" }, [platform, mobile], projects)).toMatchObject({
      ids: ["forge", "reliant"],
      name: "Platform",
      ready: true,
      missing: false,
    });
  });

  it("a group's members stand as the server resolved them until the project list loads", () => {
    expect(resolveLens({ kind: "group", groupId: "g-platform" }, [platform], undefined).ids).toEqual(["forge", "reliant", "gone"]);
  });

  it("an unknown group is missing once the groups load; waiting before", () => {
    expect(resolveLens({ kind: "group", groupId: "nope" }, [platform], projects)).toMatchObject({ ids: [], missing: true, ready: true });
    expect(resolveLens({ kind: "group", groupId: "g-platform" }, undefined, projects)).toMatchObject({ ready: false, missing: false });
  });

  it("a tag shows every listed project carrying any of its tags, by name", () => {
    expect(resolveLens({ kind: "tag", tags: ["team:mobile", "kind:expo"] }, [], projects)).toMatchObject({
      ids: ["taskapp", "taskapp-2"],
      name: "team:mobile or kind:expo",
      ready: true,
    });
    expect(resolveLens({ kind: "tag", tags: ["team:mobile"] }, [], undefined).ready).toBe(false);
    expect(projectsTagged(projects, ["nobody:has"])).toEqual([]);
  });
});

describe("the switcher's list", () => {
  it("folds the projects in no group, keeping the ones asked for", () => {
    const { listed, folded } = foldUngrouped(projects, [platform, mobile], { keep: ["temp"] });
    expect(listed.map((p) => p.id)).toEqual(["forge", "reliant", "taskapp-2", "taskapp", "temp"]);
    expect(folded).toEqual([]);
    expect(foldUngrouped(projects, [platform]).folded.map((p) => p.id)).toEqual(["taskapp-2", "taskapp", "temp"]);
  });

  it("folds nothing with no groups, or when the person shows ungrouped projects", () => {
    expect(foldUngrouped(projects, []).folded).toEqual([]);
    expect(foldUngrouped(projects, [platform], { showUngrouped: true }).folded).toEqual([]);
  });

  it("names a project's groups and counts the tags", () => {
    expect(groupNamesOf("reliant", [platform, mobile])).toEqual(["Platform"]);
    expect(tagCountsOf(projects)[0]).toEqual({ tag: "team:platform", count: 2 });
  });
});

describe("the group editor's rules", () => {
  const draft = (patch: Partial<GroupDraft>): GroupDraft => ({ ...emptyGroupDraft(), name: "Web", memberIds: ["forge"], ...patch });

  it("a new group starts explicit and private", () => {
    expect(emptyGroupDraft()).toEqual({ name: "", membership: "explicit", memberIds: [], tagRule: [], visibility: "private" });
  });

  it("needs a name, unique among the viewer's groups", () => {
    expect(validateGroupDraft(draft({ name: "  " }), { isAdmin: true }).name).toBe("Give the group a name.");
    expect(validateGroupDraft(draft({ name: "x".repeat(101) }), { isAdmin: true }).name).toMatch(/At most 100/);
    expect(validateGroupDraft(draft({ name: "platform" }), { isAdmin: true, otherNames: ["Platform"] }).name).toMatch(/already have/);
    expect(hasErrors(validateGroupDraft(draft({}), { isAdmin: false }))).toBe(false);
  });

  it("an explicit group needs a project; a tag rule needs a well-formed tag", () => {
    expect(validateGroupDraft(draft({ memberIds: [] }), { isAdmin: true }).members).toBe("Pick at least one project.");
    expect(validateGroupDraft(draft({ membership: "tag_rule", tagRule: [] }), { isAdmin: true }).tagRule).toBe("Add at least one tag.");
    expect(validateGroupDraft(draft({ membership: "tag_rule", tagRule: ["Team:Mobile"] }), { isAdmin: true }).tagRule).toMatch(/key:value/);
    // The other kind's list does not count.
    expect(validateGroupDraft(draft({ membership: "tag_rule", tagRule: ["team:mobile"], memberIds: [] }), { isAdmin: true })).toEqual({});
  });

  it("only an org owner or admin shares a group with the org", () => {
    expect(validateGroupDraft(draft({ visibility: "org" }), { isAdmin: false }).visibility).toMatch(/owner or admin/);
    expect(validateGroupDraft(draft({ visibility: "org" }), { isAdmin: true }).visibility).toBeUndefined();
    // An org group someone may already edit stays shared.
    expect(validateGroupDraft(draft({ visibility: "org" }), { isAdmin: false, wasOrg: true }).visibility).toBeUndefined();
  });

  it("creates with the kind's own list only", () => {
    const req = createGroupRequest({ name: " Mobile ", membership: "tag_rule", memberIds: ["forge"], tagRule: ["team:mobile"], visibility: "org" }, "org-1");
    expect(req).toMatchObject({
      orgId: "org-1",
      name: "Mobile",
      visibility: ResourceVisibility.ORG,
      membership: ProjectGroupMembership.TAG_RULE,
      memberProjectIds: [],
      tagRule: ["team:mobile"],
    });
  });

  it("updates only what changed", () => {
    const unchanged = updateGroupRequest(platform, draftOfGroup(platform));
    expect(unchanged.groupId).toBe("g-platform");
    for (const field of ["name", "visibility", "membership", "members", "tagRule"] as const) expect(unchanged[field]).toBeUndefined();
    const renamed = updateGroupRequest(platform, { ...draftOfGroup(platform), name: "Infra", memberIds: ["forge"] });
    expect(renamed.name).toBe("Infra");
    expect(renamed.members?.projectIds).toEqual(["forge"]);
    const toRule = updateGroupRequest(platform, { ...draftOfGroup(platform), membership: "tag_rule", tagRule: ["team:platform"] });
    expect(toRule.membership).toBe(ProjectGroupMembership.TAG_RULE);
    expect(toRule.tagRule?.tags).toEqual(["team:platform"]);
    expect(toRule.members).toBeUndefined();
  });
});
