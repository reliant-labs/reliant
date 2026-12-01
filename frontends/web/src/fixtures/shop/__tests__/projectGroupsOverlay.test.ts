// Copyright (c) 2026 Reliant Labs
import { createClient } from "@connectrpc/connect";
import { describe, expect, it } from "vitest";

import { ProjectService } from "@/gen/reliant/v1/project_pb";
import { ResourceVisibility } from "@/gen/reliant/v1/common_pb";
import { ProjectGroupMembership, ProjectGroupService } from "@/gen/reliant/v1/project_group_pb";

import { createFixtureTransport, defineFixturePack } from "../../transport";
import { shopAppPack } from "../app";
import { SHOP_READ_ONLY_MESSAGE } from "../index";
import { SHOP_OVERLAYS } from "../overlays";
import { demoNow } from "../shopStory";

describe("the project-groups overlay (fixtures)", () => {
  it("answers the catalog, the groups and the tags", async () => {
    // Read-only, over the app pack, as the hosted preview serves it: every read the shell makes answers.
    const pack = defineFixturePack({ name: "test", extends: [shopAppPack({ now: demoNow() }), SHOP_OVERLAYS["project-groups"]()] });
    const transport = createFixtureTransport({ pack, now: demoNow, readOnly: true, readOnlyMessage: SHOP_READ_ONLY_MESSAGE });
    const projects = createClient(ProjectService, transport);
    const catalog = await projects.listProjectsWithApps({});
    expect(catalog.projects.map((row) => row.project?.name)).toContain("control-plane");
    const list = await projects.listProjects({});
    expect(list.projects.find((p) => p.name === "taskapp")?.tags).toEqual(["team:mobile", "tier:prod"]);
    const groups = await createClient(ProjectGroupService, transport).listProjectGroups({});
    expect(groups.groups.map((g) => g.name)).toEqual(["Platform", "Mobile", "Web"]);
    expect(groups.groups[1].memberProjectIds).toEqual(["grp-proj-taskapp", "grp-proj-taskapp-2"]);
    const tags = await projects.listProjectTags({});
    expect(tags.tags.find((t) => t.tag === "team:platform")?.projectCount).toBe(3);
  });

  it("answers a new chat: every project checked out, and a group the editor creates is listed", async () => {
    const pack = defineFixturePack({ name: "test", extends: [shopAppPack({ now: demoNow() }), SHOP_OVERLAYS["project-groups-new-chat"]()] });
    const transport = createFixtureTransport({ pack, now: demoNow, readOnly: true, readOnlyMessage: SHOP_READ_ONLY_MESSAGE });
    const installs = await createClient(ProjectService, transport).listProjectDaemons({});
    expect(installs.projectDaemons.map((row) => row.projectId)).toContain("grp-proj-forge");
    const groups = createClient(ProjectGroupService, transport);
    const created = await groups.createProjectGroup({
      name: "Payments",
      visibility: ResourceVisibility.PRIVATE,
      membership: ProjectGroupMembership.EXPLICIT,
      memberProjectIds: ["grp-proj-reliant", "grp-proj-growth"],
    });
    expect(created.group?.memberProjectIds).toEqual(["grp-proj-reliant", "grp-proj-growth"]);
    const listed = await groups.listProjectGroups({});
    expect(listed.groups.map((g) => g.name)).toEqual(["Platform", "Mobile", "Web", "Payments"]);
  });
});
