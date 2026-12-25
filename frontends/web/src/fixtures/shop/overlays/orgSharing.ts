// Copyright (c) 2026 Reliant Labs

/**
 * The `org-sharing` overlay: the project-groups org (overlays/projectGroups.ts)
 * as the owner found it (org-sharing, 2026-12-22): Alex's projects are
 * private, so the org's group "Reliant Labs" looks empty to teammates.
 *
 *   control-plane, forge, reliant, landing-page   Alex's, private
 *   growth                                        Alex's, shared with the org
 *   design-system                                 Sam's, shared with Alex (a viewer)
 *
 *   Reliant Labs  explicit, the org's, Alex edits it: Alex's four private
 *                 projects, and one of Sam's Alex cannot read (never named)
 *   Design        explicit, the org's, Alex may not edit it: only projects
 *                 private to other people, so it resolves to nothing for Alex
 *
 * For Settings › Projects, the Projects page, a project's header, the group
 * editor's share prompt and a teammate's empty group. Read-only, like every
 * overlay: the screens open their dialogs, nothing is written.
 */

import { create } from "@bufbuild/protobuf";

import { ResourceVisibility } from "@/gen/reliant/v1/common_pb";
import { ListProjectsResponseSchema, ListProjectsWithAppsResponseSchema, ProjectSchema, ProjectService } from "@/gen/reliant/v1/project_pb";
import { ProjectGroupMembership, ProjectGroupSchema, ProjectGroupService, type ProjectGroup } from "@/gen/reliant/v1/project_group_pb";

import { defineFixturePack, type FixturePack } from "../../transport";
import { serve } from "../handlers/serve";
import { DATA_ANCHOR, packJson } from "../packJson";
import { DEMO_ORG } from "../shopStory";
import { APP_USER, DAEMON_IDS, DAEMON_NAMES } from "../workspace";
import { projectGroupsOverlay } from "./projectGroups";

const HOUR = 3_600_000;
const DAY = 24 * HOUR;
const at = (ago: number) => new Date(DATA_ANCHOR - ago).toISOString();

interface SharedProject {
  name: string;
  owner: "alex" | "sam";
  shared: boolean;
  activeAgo: number;
}

const PROJECTS: readonly SharedProject[] = [
  { name: "control-plane", owner: "alex", shared: false, activeAgo: 20 * 60_000 },
  { name: "forge", owner: "alex", shared: false, activeAgo: HOUR },
  { name: "reliant", owner: "alex", shared: false, activeAgo: 2 * HOUR },
  { name: "landing-page", owner: "alex", shared: false, activeAgo: 5 * HOUR },
  { name: "growth", owner: "alex", shared: true, activeAgo: 2 * DAY },
  { name: "design-system", owner: "sam", shared: true, activeAgo: 3 * DAY },
];

export const ORG_SHARING_IDS = {
  project: (name: string) => `osh-proj-${name}`,
  reliantLabs: "osh-grp-reliant-labs",
  design: "osh-grp-design",
} as const;
const id = ORG_SHARING_IDS.project;
const SAM = "user-sam";

function project(p: SharedProject) {
  const mine = p.owner === "alex";
  return {
    id: id(p.name),
    userId: mine ? APP_USER.id : SAM,
    name: p.name,
    path: mine ? `/home/alex/code/${p.name}` : "",
    isGitRepo: true,
    defaultBranch: "main",
    createdAt: at(60 * DAY),
    updatedAt: at(p.activeAgo),
    lastActive: at(p.activeAgo),
    remoteUrl: mine ? `https://github.com/reliant-labs/${p.name}.git` : "",
    orgId: DEMO_ORG,
    viewerAccess: !mine,
    ...(p.shared ? { visibility: "RESOURCE_VISIBILITY_ORG", sharedAt: at(7 * DAY) } : {}),
  };
}

const catalog = () =>
  packJson(ListProjectsWithAppsResponseSchema, {
    orgId: DEMO_ORG,
    hostedAppsState: "HOSTED_APPS_STATE_OK",
    projects: PROJECTS.map((p) => ({
      project: project(p),
      repos: [{ id: `r-${p.name}`, name: p.name, relativePath: "", remote: p.owner === "alex" ? `github.com/reliant-labs/${p.name}` : "" }],
      apps: [],
      checkouts: p.owner === "alex" ? [{ daemonId: DAEMON_IDS.cloud, daemonName: DAEMON_NAMES.cloud, installState: "PROJECT_INSTALL_STATE_INSTALLED" }] : [],
    })),
    unlinkedApps: [],
  });

// ListProjects answers the caller's own projects only (internal/handlers/project ListProjects).
const own = PROJECTS.filter((p) => p.owner === "alex");
const projects = () => packJson(ListProjectsResponseSchema, { projects: own.map(project), total: own.length });

function group(fields: { id: string; name: string; members: string[]; canEdit: boolean; hidden: boolean }): ProjectGroup {
  const memberProjectIds = fields.members.map(id);
  return create(ProjectGroupSchema, {
    id: fields.id,
    orgId: DEMO_ORG,
    createdByUserId: APP_USER.id,
    name: fields.name,
    visibility: ResourceVisibility.ORG,
    membership: ProjectGroupMembership.EXPLICIT,
    memberProjectIds,
    memberCount: memberProjectIds.length,
    canEdit: fields.canEdit,
    hasUnreadableMembers: fields.hidden,
    createdAt: at(30 * DAY),
    updatedAt: at(2 * DAY),
  });
}

const groups = (): ProjectGroup[] => [
  group({ id: ORG_SHARING_IDS.reliantLabs, name: "Reliant Labs", members: ["control-plane", "forge", "landing-page", "reliant"], canEdit: true, hidden: true }),
  group({ id: ORG_SHARING_IDS.design, name: "Design", members: [], canEdit: false, hidden: true }),
];

export function orgSharingOverlay(): FixturePack {
  return defineFixturePack({
    name: "org-sharing",
    extends: [projectGroupsOverlay()],
    scenario: {
      ...serve(ProjectService, {
        listProjectsWithApps: catalog,
        listProjects: projects,
        getProject: (req, defaults) => {
          const p = PROJECTS.find((candidate) => id(candidate.name) === req.projectId);
          return p ? { project: create(ProjectSchema, catalog().projects.find((row) => row.project?.id === req.projectId)?.project ?? {}) } : defaults.getProject(req);
        },
      }),
      ...serve(ProjectGroupService, {
        listProjectGroups: () => ({ groups: groups() }),
        getProjectGroup: (req) => ({ group: groups().find((g) => g.id === req.groupId) }),
      }),
    },
  });
}
