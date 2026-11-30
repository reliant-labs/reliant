// Copyright (c) 2026 Reliant Labs

/**
 * The `project-groups` overlay: an org whose projects are grouped and tagged,
 * for the scope switcher, the breadcrumb's levels, the group editor and the
 * default-scope setting (lib/projectGroups.ts, Layout/scope/).
 *
 * Ten projects, three groups:
 *
 *   Platform  explicit, the org's:   forge, reliant, control-plane
 *   Mobile    a tag rule, the org's: team:mobile or kind:expo
 *   Web       explicit, Alex's own:  landing-page, reliant
 *
 * and six projects in no group (reliant-labs, growth, ranger, temp, taskapp,
 * taskapp-2), folded in the switcher. Each project deploys one app named for
 * it, whose workloads ListWorkloads answers, so a project zooms to its
 * services. An overlay, never the base pack: the base is the Acme shop story,
 * and these names are not its.
 */

import { create } from "@bufbuild/protobuf";

import { ChatService } from "@/gen/reliant/v1/chat_pb";
import { ResourceVisibility } from "@/gen/reliant/v1/common_pb";
import { WorktreeStatus, WorktreeSummarySchema } from "@/gen/reliant/v1/worktree_pb";

import {
  ListProjectsWithAppsResponseSchema,
  ProjectSchema,
  ProjectService,
  ListProjectsResponseSchema,
  ProjectInstallState,
  ProjectTagCountSchema,
} from "@/gen/reliant/v1/project_pb";
import { ProjectGroupMembership, ProjectGroupSchema, ProjectGroupService, type ProjectGroup } from "@/gen/reliant/v1/project_group_pb";
import {
  ObservabilityService,
  WorkloadHealth,
  WorkloadSchema,
} from "@/gen/controlplane/services/observability/v1/observability_pb";
import { WorkloadKind } from "@/gen/controlplane/controlplane/v1/deploy_pb";

import { defineFixturePack, type FixturePack } from "../../transport";
import { consoleScenarioHandlers } from "../handlers/console";
import { SAVED_SETTINGS, setting } from "../handlers/reliant/settings";
import { SettingsService } from "@/gen/reliant/v1/settings_pb";
import { serve } from "../handlers/serve";
import type { MockHandlers } from "@reliantlabs/forge-web-runtime/mock-transport";
import { DATA_ANCHOR, packJson } from "../packJson";
import { DEMO_ORG } from "../shopStory";
import { APP_USER, DAEMON_IDS, DAEMON_NAMES } from "../workspace";

const HOUR = 3_600_000;
const DAY = 24 * HOUR;
const at = (ago: number) => new Date(DATA_ANCHOR - ago).toISOString();

interface GroupedProject {
  name: string;
  tags: string[];
  /** The app's workloads (its services), in prod. */
  services: string[];
  activeAgo: number;
}

const PROJECTS: readonly GroupedProject[] = [
  { name: "forge", tags: ["team:platform", "lang:go"], services: ["api", "worker"], activeAgo: 20 * 60_000 },
  { name: "reliant", tags: ["team:platform", "lang:go", "tier:prod"], services: ["api-server", "worker", "gateway", "web"], activeAgo: 40 * 60_000 },
  {
    name: "control-plane",
    tags: ["team:platform", "lang:go", "tier:prod"],
    services: ["admin-server", "operator", "daemon-gateway", "llm-gateway", "billing-worker", "migrate"],
    activeAgo: 2 * HOUR,
  },
  { name: "landing-page", tags: ["team:web", "kind:site", "tier:prod"], services: ["site"], activeAgo: 5 * HOUR },
  { name: "reliant-labs", tags: [], services: [], activeAgo: 3 * DAY },
  { name: "growth", tags: ["team:web"], services: ["api"], activeAgo: 4 * DAY },
  { name: "ranger", tags: [], services: ["worker"], activeAgo: 6 * DAY },
  { name: "temp", tags: [], services: [], activeAgo: 9 * DAY },
  { name: "taskapp", tags: ["team:mobile", "tier:prod"], services: ["api"], activeAgo: DAY },
  { name: "taskapp-2", tags: ["kind:expo", "team:mobile"], services: ["api"], activeAgo: 2 * DAY },
];

export const GROUPED_PROJECT_ID = (name: string) => `grp-proj-${name}`;
const id = GROUPED_PROJECT_ID;

function project(p: GroupedProject) {
  return {
    id: id(p.name),
    userId: APP_USER.id,
    name: p.name,
    path: `/home/alex/code/${p.name}`,
    isGitRepo: true,
    defaultBranch: "main",
    createdAt: at(60 * DAY),
    updatedAt: at(p.activeAgo),
    lastActive: at(p.activeAgo),
    remoteUrl: `https://github.com/reliant-labs/${p.name}.git`,
    isForge: p.services.length > 0,
    ...(p.services.length > 0 ? { forgeProjectName: p.name } : {}),
    orgId: DEMO_ORG,
    tags: [...p.tags].sort(),
  };
}

function catalogRow(p: GroupedProject) {
  return {
    project: { ...project(p), viewerAccess: false },
    repos: [{ id: `r-${p.name}`, name: p.name, relativePath: "", remote: `github.com/reliant-labs/${p.name}` }],
    apps:
      p.services.length > 0
        ? [
            {
              name: p.name,
              repoId: `r-${p.name}`,
              subpath: "",
              link: "PROJECT_APP_LINK_SOURCE",
              hosted: {
                name: p.name,
                createdAt: at(50 * DAY),
                environments: ["prod", "staging"],
                hasStaticSite: p.name === "landing-page",
                lastDeployedAt: at(p.activeAgo + HOUR),
                sources: [{ remote: `github.com/reliant-labs/${p.name}`, subpath: "", commit: "9c2e41d07a3f", lastSeenAt: at(p.activeAgo) }],
                warning: "",
              },
            },
          ]
        : [],
    checkouts: [{ daemonId: DAEMON_IDS.cloud, daemonName: DAEMON_NAMES.cloud, installState: "PROJECT_INSTALL_STATE_INSTALLED" }],
  };
}

const catalog = () =>
  packJson(ListProjectsWithAppsResponseSchema, { orgId: DEMO_ORG, hostedAppsState: "HOSTED_APPS_STATE_OK", projects: PROJECTS.map(catalogRow), unlinkedApps: [] });

const projects = () => packJson(ListProjectsResponseSchema, { projects: PROJECTS.map(project), total: PROJECTS.length });

const tagged = (tags: readonly string[]) => PROJECTS.filter((p) => p.tags.some((tag) => tags.includes(tag))).sort((a, b) => a.name.localeCompare(b.name));

function group(fields: {
  id: string;
  name: string;
  visibility: ResourceVisibility;
  members?: string[];
  tagRule?: string[];
  canEdit: boolean;
}): ProjectGroup {
  const memberProjectIds = fields.tagRule ? tagged(fields.tagRule).map((p) => id(p.name)) : (fields.members ?? []).map(id);
  return create(ProjectGroupSchema, {
    id: fields.id,
    orgId: DEMO_ORG,
    createdByUserId: APP_USER.id,
    name: fields.name,
    visibility: fields.visibility,
    membership: fields.tagRule ? ProjectGroupMembership.TAG_RULE : ProjectGroupMembership.EXPLICIT,
    tagRule: fields.tagRule ?? [],
    memberProjectIds,
    memberCount: memberProjectIds.length,
    canEdit: fields.canEdit,
    createdAt: at(30 * DAY),
    updatedAt: at(2 * DAY),
  });
}

export const FIXTURE_GROUP_IDS = { platform: "grp-platform", mobile: "grp-mobile", web: "grp-web" } as const;

const groups = (): ProjectGroup[] => [
  group({ id: FIXTURE_GROUP_IDS.platform, name: "Platform", visibility: ResourceVisibility.ORG, members: ["forge", "reliant", "control-plane"], canEdit: true }),
  group({ id: FIXTURE_GROUP_IDS.mobile, name: "Mobile", visibility: ResourceVisibility.ORG, tagRule: ["team:mobile", "kind:expo"], canEdit: true }),
  group({ id: FIXTURE_GROUP_IDS.web, name: "Web", visibility: ResourceVisibility.PRIVATE, members: ["landing-page", "reliant"], canEdit: true }),
];

function tagCounts() {
  const counts = new Map<string, number>();
  for (const p of PROJECTS) for (const tag of p.tags) counts.set(tag, (counts.get(tag) ?? 0) + 1);
  return [...counts].sort((a, b) => a[0].localeCompare(b[0])).map(([tag, projectCount]) => create(ProjectTagCountSchema, { tag, projectCount }));
}

function workloads(app: string | undefined) {
  const p = PROJECTS.find((candidate) => candidate.name === app);
  return (p?.services ?? []).map((workload, i) =>
    create(WorkloadSchema, {
      envId: "env-prod",
      envName: "prod",
      workload,
      namespace: `${p?.name}-prod`,
      serviceVersion: "v1.18.0",
      replicasObserved: workload === "migrate" ? 0 : 2 + (i % 2),
      kind: workload === "migrate" ? WorkloadKind.JOB : WorkloadKind.DEPLOYMENT,
      health: p?.name === "reliant" && workload === "gateway" ? WorkloadHealth.DEGRADED : WorkloadHealth.HEALTHY,
      releaseVersion: "v1.18.0",
    }),
  );
}

/**
 * The deploy reads a console page names its project in: each of these
 * projects' apps answers with the shop's environments under its own name, so
 * a workload page of control-plane has prod, staging and dev like shop's.
 */
const ROUTED_BY_PROJECT = ["controlplane.v1.DeployService/GetLiveView", "controlplane.v1.DeployService/ListEnvironments"] as const;

function routedByProject(): MockHandlers {
  const base = consoleScenarioHandlers();
  const byApp = new Map<string, MockHandlers>();
  const forApp = (app: string) => {
    let handlers = byApp.get(app);
    if (!handlers) byApp.set(app, (handlers = consoleScenarioHandlers({ app, org: DEMO_ORG })));
    return handlers;
  };
  const apps = new Set(PROJECTS.filter((p) => p.services.length > 0).map((p) => p.name));
  return Object.fromEntries(
    ROUTED_BY_PROJECT.map((key) => [key, (req: { project?: string }) => (req.project && apps.has(req.project) ? forApp(req.project) : base)[key](req)]),
  );
}

export function projectGroupsOverlay(): FixturePack {
  const project = (req: { projectId: string }) => {
    const p = PROJECTS.find((candidate) => id(candidate.name) === req.projectId);
    return p ? { project: create(ProjectSchema, catalog().projects.find((row) => row.project?.id === req.projectId)?.project ?? {}) } : undefined;
  };
  return defineFixturePack({
    name: "project-groups",
    scenario: {
      ...serve(ProjectService, {
        listProjectsWithApps: catalog,
        listProjects: projects,
        getProject: (req, defaults) => project(req) ?? defaults.getProject(req),
        listProjectTags: () => ({ tags: tagCounts() }),
      }),
      ...serve(ProjectGroupService, {
        listProjectGroups: () => ({ groups: groups() }),
        getProjectGroup: (req) => ({ group: groups().find((g) => g.id === req.groupId) }),
      }),
      ...routedByProject(),
      ...serve(ObservabilityService, {
        listWorkloads: (req) => ({ workloads: workloads(req.scope?.projectId), jobs: [], truncated: false }),
      }),
    },
  });
}

/**
 * `project-groups-default-scope`: the same org, with Alex's "Always open in"
 * set to forge (Settings → Navigation & scope; lib/sidebarProjectPrefs.ts
 * `default_scope`). A fresh tab on `/` opens forge.
 */
export function projectGroupsDefaultScopeOverlay(): FixturePack {
  const saved: [string, string][] = [...SAVED_SETTINGS, ["sidebar.projects", JSON.stringify({ [DEMO_ORG]: { default_scope: `project:${id("forge")}` } })]];
  return defineFixturePack({
    name: "project-groups-default-scope",
    extends: [projectGroupsOverlay()],
    scenario: serve(SettingsService, { listSettings: () => ({ settings: saved.map(([key, value]) => setting(key, value)), total: saved.length }) }),
  });
}

/**
 * `project-groups-new-chat`: the same org as a new chat on it sees it
 * (Chat/NewChatScopeChip, mockups-nav/new-chat-scope.png): every project
 * checked out on the cloud machine, as the catalog says, and the group
 * editor's CreateProjectGroup answered, the new group listed from then on, so
 * the chat picker's "+ New group" creates a group and starts on it. The one
 * write it answers is the group's, held in this page's pack alone. Each
 * project's main workspace rides the chat list, as the server sends it, so
 * the sidebar heads each project of the scope.
 */
function mainWorktree(p: GroupedProject) {
  return create(WorktreeSummarySchema, {
    id: `grp-wt-${p.name}`,
    name: p.name,
    branch: "main",
    path: `/home/alex/code/${p.name}`,
    isMain: true,
    status: WorktreeStatus.ACTIVE,
    projectId: id(p.name),
  });
}

export function projectGroupsNewChatOverlay(): FixturePack {
  const created: ProjectGroup[] = [];
  return defineFixturePack({
    name: "project-groups-new-chat",
    extends: [projectGroupsOverlay()],
    answers: [ProjectGroupService.method.createProjectGroup],
    scenario: {
      ...serve(ChatService, {
        listChats: async (req, defaults) => {
          const res = await defaults.listChats(req);
          const wanted = new Set([req.projectId, ...req.projectIds].filter(Boolean));
          const mains = PROJECTS.map((p) => mainWorktree(p)).filter((w) => !wanted.size || wanted.has(w.projectId));
          return { ...res, mainWorktrees: [...res.mainWorktrees, ...mains] };
        },
      }),
      ...serve(ProjectService, {
        listProjectDaemons: () => ({
          projectDaemons: PROJECTS.map((p) => ({
            projectId: id(p.name),
            daemonId: DAEMON_IDS.cloud,
            path: `/home/alex/code/${p.name}`,
            defaultBranch: "main",
            clonedAt: at(30 * DAY),
            installState: ProjectInstallState.INSTALLED,
            installError: "",
            verifiedAt: at(3 * HOUR),
            daemonName: DAEMON_NAMES.cloud,
            nestedRepos: [],
          })),
        }),
      }),
      ...serve(ProjectGroupService, {
        listProjectGroups: () => ({ groups: [...groups(), ...created] }),
        getProjectGroup: (req) => ({ group: [...groups(), ...created].find((g) => g.id === req.groupId) }),
        createProjectGroup: (req) => {
          const tagRule = req.membership === ProjectGroupMembership.TAG_RULE ? [...req.tagRule] : [];
          const memberProjectIds = tagRule.length > 0 ? tagged(tagRule).map((p) => id(p.name)) : [...req.memberProjectIds];
          const group = create(ProjectGroupSchema, {
            id: `grp-new-${created.length + 1}`,
            orgId: DEMO_ORG,
            createdByUserId: APP_USER.id,
            name: req.name,
            visibility: req.visibility,
            membership: tagRule.length > 0 ? ProjectGroupMembership.TAG_RULE : ProjectGroupMembership.EXPLICIT,
            tagRule,
            memberProjectIds,
            memberCount: memberProjectIds.length,
            canEdit: true,
            createdAt: at(0),
            updatedAt: at(0),
          });
          created.push(group);
          return { group };
        },
      }),
    },
  });
}
