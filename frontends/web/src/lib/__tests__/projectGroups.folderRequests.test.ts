// Copyright (c) 2026 Reliant Labs

/**
 * What the folder screens send. `folder_rules` must be on every request, or
 * the server falls back to the old group rules, and wherever a request may say
 * anything about it, `share_added_projects: false`. No edit changes who sees a
 * folder; only sharing from it does. All of them are built by folderRequest,
 * and the scan below keeps it that way.
 */

import { readdirSync, readFileSync } from "node:fs";
import { join, relative } from "node:path";
import { describe, expect, it } from "vitest";

import { ResourceVisibility } from "@/gen/reliant/v1/common_pb";
import { ProjectGroupMembership } from "@/gen/reliant/v1/project_group_pb";

import { folderRequest, type ScopeGroup } from "../projectGroups";

const folder: ScopeGroup = {
  id: "g1",
  name: "Platform",
  orgId: "org",
  createdBy: "me",
  visibility: "org",
  membership: "explicit",
  tagRule: [],
  memberIds: ["api", "web"],
  canEdit: true,
};
const mine: ScopeGroup = { ...folder, visibility: "private" };
const noOrg: ScopeGroup = { ...mine, orgId: null };

const created = folderRequest({ kind: "create", orgId: "org", name: " Platform ", memberIds: ["api"] });
const edits = {
  "a rename": folderRequest({ kind: "edit", group: folder, name: "Infra", memberIds: folder.memberIds }),
  "a save with nothing changed": folderRequest({ kind: "edit", group: folder, name: folder.name, memberIds: folder.memberIds }),
  "adding one project": folderRequest({ kind: "edit", group: folder, name: folder.name, memberIds: ["api", "web", "docs"] }),
  "adding one's own to someone else's folder": folderRequest({ kind: "members", group: folder, memberIds: ["api", "web", "docs"] }),
  "sharing its projects": folderRequest({ kind: "share", group: folder, projectIds: ["api"] }),
};
const privateEdits = {
  "a rename": folderRequest({ kind: "edit", group: mine, name: "Infra", memberIds: mine.memberIds }),
  "adding a project": folderRequest({ kind: "edit", group: mine, name: mine.name, memberIds: ["api", "web", "docs"] }),
  "taking one out": folderRequest({ kind: "edit", group: mine, name: mine.name, memberIds: ["api"] }),
  "a new order": folderRequest({ kind: "edit", group: mine, name: mine.name, memberIds: ["web", "api"] }),
};

/** One of every change the screens can make. */
const everyRequest: [string, { folderRules: boolean }][] = [
  ["a new folder", created],
  ...Object.entries(edits),
  ...Object.entries(privateEdits).map(([change, request]): [string, { folderRules: boolean }] => [`${change} in a private folder`, request]),
  ["sharing from a private folder", folderRequest({ kind: "share", group: mine, projectIds: ["api"] })],
];

describe("folderRequest", () => {
  it.each(everyRequest)("opts into folder rules for %s", (_, request) => {
    expect(request.folderRules).toBe(true);
  });

  it.each(Object.entries(privateEdits))("keeps a private folder private on %s", (_, request) => {
    expect(request.visibility).toBeUndefined();
    expect(request.shareAddedProjects).toBe(false);
    expect(request.shareProjectIds).toEqual([]);
  });

  it("sends ORG when projects are shared from a private folder: showing it is what was chosen", () => {
    expect(folderRequest({ kind: "share", group: mine, projectIds: ["api"] })).toMatchObject({
      visibility: ResourceVisibility.ORG,
      shareProjectIds: ["api"],
      shareAddedProjects: false,
    });
  });

  it("creates an org folder that never shares what is added to it", () => {
    expect(created).toMatchObject({
      orgId: "org",
      name: "Platform",
      visibility: ResourceVisibility.ORG,
      membership: ProjectGroupMembership.EXPLICIT,
      memberProjectIds: ["api"],
      tagRule: [],
      shareProjectIds: [],
      shareAddedProjects: false,
    });
  });

  it("creates a private folder where there are no organizations: the server refuses an org one", () => {
    const request = folderRequest({ kind: "create", orgId: null, name: "Mine", memberIds: ["api"] });
    expect(request.visibility).toBe(ResourceVisibility.PRIVATE);
    expect(request.orgId).toBeUndefined();
  });

  it.each(Object.entries(edits).filter(([change]) => change !== "adding one's own to someone else's folder"))(
    "turns off sharing what is added, on %s",
    (_, request) => {
      expect(request).toMatchObject({ visibility: ResourceVisibility.ORG, shareAddedProjects: false });
    },
  );

  it("sends the members alone for someone who can't edit the folder: anything else is refused", () => {
    const request = edits["adding one's own to someone else's folder"];
    expect(request).toMatchObject({ groupId: "g1", members: { projectIds: ["api", "web", "docs"] }, shareProjectIds: [] });
    for (const field of ["name", "visibility", "shareAddedProjects", "membership", "tagRule"] as const) {
      expect((request as Record<string, unknown>)[field]).toBeUndefined();
    }
  });

  it("sends a name and a member list only when they changed", () => {
    expect(edits["a rename"]).toMatchObject({ name: "Infra" });
    expect("members" in edits["a rename"] ? edits["a rename"].members : undefined).toBeUndefined();
    const added = edits["adding one project"];
    expect("name" in added ? added.name : undefined).toBeUndefined();
    expect("members" in added ? added.members?.projectIds : undefined).toEqual(["api", "web", "docs"]);
  });

  it("never lists members for a folder an older client made by tag rule", () => {
    const request = folderRequest({ kind: "edit", group: { ...folder, membership: "tag_rule", tagRule: ["team:web"] }, name: "Web", memberIds: [] });
    expect(request.members).toBeUndefined();
    expect(request.tagRule).toBeUndefined();
    expect(request.membership).toBeUndefined();
  });

  it("shares exactly the ticked projects", () => {
    expect(edits["sharing its projects"]).toMatchObject({ groupId: "g1", shareProjectIds: ["api"] });
    expect(edits["sharing its projects"].members).toBeUndefined();
  });

  it("asks no visibility of a folder with no organization", () => {
    expect(folderRequest({ kind: "edit", group: noOrg, name: "Infra", memberIds: noOrg.memberIds }).visibility).toBeUndefined();
  });
});

// ── Nothing else builds these requests ──────────────────────────────────────

const SRC = join(__dirname, "../..");

/** The app's own sources: not generated code, fixtures or tests. */
function sources(dir: string = SRC): string[] {
  return readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
    const path = join(dir, entry.name);
    if (entry.isDirectory()) return ["gen", "fixtures", "__tests__"].includes(entry.name) ? [] : sources(path);
    return /\.tsx?$/.test(entry.name) && !/\.test\.tsx?$|_gen\.ts$/.test(entry.name) ? [path] : [];
  });
}

const files = sources().map((path) => ({ path: relative(SRC, path), code: readFileSync(path, "utf8") }));

describe("every folder request is folderRequest's", () => {
  it("only lib/projectGroups.ts names the request messages, and nothing calls the rpcs directly", () => {
    const naming = files.filter((f) => /\b(Create|Update)ProjectGroupRequestSchema\b/.test(f.code)).map((f) => f.path);
    expect(naming).toEqual(["lib/projectGroups.ts"]);
    expect(files.filter((f) => /\.(create|update)ProjectGroup\(/.test(f.code)).map((f) => f.path)).toEqual([]);
  });

  it("every create and update the screens send is folderRequest's", () => {
    const sends: string[] = [];
    for (const { path, code } of files) {
      for (const [, mutation] of code.matchAll(/const (\w+) = use(?:Create|Update)ProjectGroup\(/g)) {
        for (const [, argument] of code.matchAll(new RegExp(`\\b${mutation}\\.mutate(?:Async)?\\(\\s*(\\w+)`, "g"))) {
          const built = argument === "folderRequest" || new RegExp(`const ${argument} =[^;]*\\bfolderRequest\\(`).test(code);
          expect(built, `${path}: ${mutation}.mutate(${argument}…) is not a folderRequest`).toBe(true);
          sends.push(path);
        }
      }
    }
    // The scan found the screens there are; a new one joins this list by using folderRequest.
    expect([...new Set(sends)].sort()).toEqual(["components/Layout/scope/GroupEditor.tsx", "components/Sharing/FolderShare.tsx"]);
  });
});
