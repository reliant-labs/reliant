// Copyright (c) 2026 Reliant Labs

import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { ResourceVisibility } from "@/gen/reliant/v1/common_pb";
import { ProjectGroupMembership, ProjectGroupSchema } from "@/gen/reliant/v1/project_group_pb";

import {
  creatorsOfNamesakes,
  draftOfGroup,
  emptyGroupDraft,
  foldUngrouped,
  groupNamesOf,
  hasErrors,
  projectsTagged,
  resolveLens,
  scopeGroupFromProto,
  tagCountsOf,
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
  orgId: "org",
  createdBy: "me",
  visibility: "org",
  membership: "explicit",
  tagRule: [],
  memberIds: [],
  canEdit: true,
  ...fields,
});

const platform = group({ id: "g-platform", name: "Platform", memberIds: ["forge", "reliant", "gone"] });
const mobile = group({ id: "g-mobile", name: "Mobile", membership: "tag_rule", tagRule: ["team:mobile", "kind:expo"], memberIds: ["taskapp", "taskapp-2"] });

describe("a folder as the UI reads it", () => {
  it("reads an unset visibility as private: nothing is widened on a guess", () => {
    expect(scopeGroupFromProto(create(ProjectGroupSchema, { id: "g", name: "Old" })).visibility).toBe("private");
  });

  it("maps the wire group, leaving out the settings the screens no longer have", () => {
    const wire = create(ProjectGroupSchema, {
      id: "g",
      orgId: "org",
      createdByUserId: "sam",
      name: "Mobile",
      visibility: ResourceVisibility.PRIVATE,
      shareAddedProjects: true,
      membership: ProjectGroupMembership.TAG_RULE,
      tagRule: ["team:mobile"],
      memberProjectIds: ["taskapp"],
      canEdit: false,
    });
    expect(scopeGroupFromProto(wire)).toEqual({
      id: "g",
      name: "Mobile",
      orgId: "org",
      createdBy: "sam",
      visibility: "private",
      membership: "tag_rule",
      tagRule: ["team:mobile"],
      memberIds: ["taskapp"],
      canEdit: false,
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

  it("folds nothing with no folders, or when the person shows the projects not in one", () => {
    expect(foldUngrouped(projects, []).folded).toEqual([]);
    expect(foldUngrouped(projects, [platform], { showUngrouped: true }).folded).toEqual([]);
  });

  it("names a project's groups and counts the tags", () => {
    expect(groupNamesOf("reliant", [platform, mobile])).toEqual(["Platform"]);
    expect(tagCountsOf(projects)[0]).toEqual({ tag: "team:platform", count: 2 });
  });
});

describe("the folder editor's rules", () => {
  const draft = (patch: Partial<GroupDraft>): GroupDraft => ({ ...emptyGroupDraft(), name: "Web", memberIds: ["forge"], ...patch });

  it("a new folder starts empty, and a folder's draft is its name and projects", () => {
    expect(emptyGroupDraft()).toEqual({ name: "", memberIds: [] });
    expect(draftOfGroup(platform)).toEqual({ name: "Platform", memberIds: ["forge", "reliant", "gone"] });
  });

  it("needs a name, unique among the viewer's own folders", () => {
    expect(validateGroupDraft(draft({ name: "  " })).name).toBe("Give the folder a name.");
    expect(validateGroupDraft(draft({ name: "x".repeat(101) })).name).toMatch(/At most 100/);
    expect(validateGroupDraft(draft({ name: "platform" }), { otherNames: ["Platform"] }).name).toBe("You already have a folder with this name.");
    expect(hasErrors(validateGroupDraft(draft({})))).toBe(false);
  });

  it("needs a project, except where a tag rule chooses them", () => {
    expect(validateGroupDraft(draft({ memberIds: [] })).members).toBe("Pick at least one project.");
    expect(validateGroupDraft(draft({ memberIds: [] }), { membership: "tag_rule" })).toEqual({});
  });
});

describe("two folders with one name", () => {
  it("say who made each, and folders with a name of their own say nothing", () => {
    const folders = [
      group({ id: "mine", name: "Platform" }),
      group({ id: "sams", name: "platform ", createdBy: "sam" }),
      group({ id: "unknown", name: "Platform", createdBy: "gone" }),
      group({ id: "web", name: "Web", createdBy: "sam" }),
    ];
    expect([...creatorsOfNamesakes(folders, new Map([["sam", "Sam"]]), "me")]).toEqual([
      ["mine", "by you"],
      ["sams", "by Sam"],
      ["unknown", "by a member"],
    ]);
  });
});
