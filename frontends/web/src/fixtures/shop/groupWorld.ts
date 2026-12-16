// Copyright (c) 2026 Reliant Labs

/**
 * The GROUP world: the app pack (app.ts) with the console's reads answered
 * for three deployed apps, `shop`, `billing` and `search` (multiApp.ts), and
 * an org whose project catalog lists them with a fourth project, `ledger`,
 * that is not deployed, all in the group "Storefront" (`?group=grp-storefront`).
 *
 *   shop      the shop story: prod failing its health gate, OrdersErrorRateHigh firing
 *   billing   a deploy in flight (staging, v1.8.4), otherwise quiet
 *   search    busy, its worker crash-looping in prod
 *   ledger    a forge project nothing has been deployed from yet (so the
 *             group is four projects, three of them deployed apps)
 *
 * Layers, last wins per method: the app pack, the multi-app console scenario,
 * the catalog and groups. Used by the group console preview
 * (components/Forge/Console/__preview__/GroupConsolePreview.tsx) and nothing else.
 */

import { create } from "@bufbuild/protobuf";

import { ChatSchema, ChatService } from "@/gen/reliant/v1/chat_pb";
import { ResourceVisibility } from "@/gen/reliant/v1/common_pb";
import { ProjectGroupMembership, ProjectGroupSchema, ProjectGroupService } from "@/gen/reliant/v1/project_group_pb";
import { ListProjectsResponseSchema, ListProjectsWithAppsResponseSchema, ProjectService } from "@/gen/reliant/v1/project_pb";

import { defineFixturePack, type FixturePack } from "../transport";
import { shopAppPack } from "./app";
import { serve } from "./handlers/serve";
import { multiAppScenario } from "./multiApp";
import { groupSectionOverlays } from "./group";
import { DATA_ANCHOR, packJson } from "./packJson";
import { DAY, DEMO_ORG, demoNow, HOUR } from "./shopStory";
import { APP_USER } from "./workspace";

export const GROUP_WORLD_GROUP_ID = "grp-storefront";
export const groupWorldProjectId = (name: string) => `gc-proj-${name}`;

export interface WorldProject {
  name: string;
  tags: string[];
  /** Hours since its newest deploy, or null: never deployed. */
  deployedAgo: number | null;
}

/** The group's projects, in the shell's order. */
export const GROUP_WORLD_PROJECTS: readonly WorldProject[] = [
  { name: "shop", tags: ["team:storefront"], deployedAgo: 0.3 },
  { name: "billing", tags: ["team:storefront"], deployedAgo: 0.1 },
  { name: "search", tags: ["team:storefront"], deployedAgo: 5 },
  { name: "ledger", tags: ["team:storefront"], deployedAgo: null },
];

const at = (ago: number) => new Date(DATA_ANCHOR - ago).toISOString();

function project(p: WorldProject) {
  return {
    id: groupWorldProjectId(p.name),
    userId: APP_USER.id,
    name: p.name,
    path: `/home/alex/code/${p.name}`,
    isGitRepo: true,
    defaultBranch: "main",
    createdAt: at(60 * DAY),
    updatedAt: at(HOUR),
    lastActive: at((p.deployedAgo ?? 30) * HOUR),
    remoteUrl: `https://github.com/acme/${p.name}.git`,
    isForge: true,
    forgeProjectName: p.name,
    orgId: DEMO_ORG,
    tags: [...p.tags],
  };
}

/** The org's app of a world project, as ListProjectsWithApps sends it (`hosted`); never deployed: no lastDeployedAt. */
export function worldHostedApp(name: string, deployedAgo: number | null) {
  return {
    name,
    createdAt: at(50 * DAY),
    environments: deployedAgo === null ? [] : ["dev", "staging", "prod"],
    hasStaticSite: name === "shop",
    ...(deployedAgo === null ? {} : { lastDeployedAt: at(deployedAgo * HOUR) }),
    sources: deployedAgo === null ? [] : [{ remote: `github.com/acme/${name}`, subpath: "", commit: "9c2e41d07a3f", lastSeenAt: at(deployedAgo * HOUR) }],
    warning: "",
  };
}

/** A world project's catalog row (ListProjectsWithApps JSON): its app is deployed from its own code (SOURCE), never deployed or not. */
export function worldCatalogRow(p: WorldProject) {
  return {
    project: { ...project(p), viewerAccess: false },
    repos: [{ id: `r-${p.name}`, name: p.name, relativePath: "", remote: `github.com/acme/${p.name}` }],
    apps: [{ name: p.name, repoId: `r-${p.name}`, subpath: "", link: "PROJECT_APP_LINK_SOURCE", hosted: worldHostedApp(p.name, p.deployedAgo) }],
    checkouts: [],
  };
}

/** The catalog's JSON (ListProjectsWithApps), before it is packed: what a test's `catalog` option rewrites. */
export interface WorldCatalogJson {
  orgId: string;
  hostedAppsState: string;
  projects: { project: { id: string; name: string } & Record<string, unknown>; repos: unknown[]; apps: unknown[]; checkouts: unknown[] }[];
  unlinkedApps: unknown[];
}

/** How a test grows the world (additive; the default world is the four projects above). */
export interface GroupWorldOptions {
  /** Extra deployed apps `app-01`…, each its project's own, deployed 10h, 11h… ago: a world past the cap. */
  extraApps?: number;
  /** Rewrites the catalog (add rows of any shape); every project it lists is in the group. */
  catalog?: (json: WorldCatalogJson) => WorldCatalogJson;
}

/** The world's projects with `extraApps` more. */
export function worldProjects({ extraApps = 0 }: GroupWorldOptions = {}): WorldProject[] {
  const extra = Array.from({ length: extraApps }, (_, i): WorldProject => ({ name: `app-${String(i + 1).padStart(2, "0")}`, tags: ["team:storefront"], deployedAgo: 10 + i }));
  return [...GROUP_WORLD_PROJECTS, ...extra];
}

function catalogJson(options: GroupWorldOptions): WorldCatalogJson {
  const json: WorldCatalogJson = { orgId: DEMO_ORG, hostedAppsState: "HOSTED_APPS_STATE_OK", projects: worldProjects(options).map(worldCatalogRow), unlinkedApps: [] };
  return options.catalog ? options.catalog(json) : json;
}

function group(options: GroupWorldOptions = {}) {
  const memberProjectIds = catalogJson(options).projects.map((row) => row.project.id);
  return create(ProjectGroupSchema, {
    id: GROUP_WORLD_GROUP_ID,
    orgId: DEMO_ORG,
    createdByUserId: APP_USER.id,
    name: "Storefront",
    visibility: ResourceVisibility.ORG,
    membership: ProjectGroupMembership.EXPLICIT,
    memberProjectIds,
    memberCount: memberProjectIds.length,
    canEdit: true,
    createdAt: at(30 * DAY),
    updatedAt: at(2 * DAY),
  });
}

/** Each project's chats (none for ledger): the Overview's Chats card. */
const CHATS: Readonly<Record<string, readonly { title: string; ago: number }[]>> = {
  shop: [
    { title: "Why is OrdersErrorRateHigh firing?", ago: 0.4 },
    { title: "Add a retry budget to the payment call", ago: 26 },
  ],
  billing: [{ title: "Roll out v1.8.4 to staging", ago: 0.1 }],
  search: [{ title: "Fix the reindex mapping conflict on sku", ago: 4 }],
};

function chatsOf(projectIds: readonly string[]) {
  // Relative to the story's now (shopStory.ts), as its deploys are, so "20m ago" reads as the story does.
  const ago = (hours: number) => new Date(demoNow() - hours * HOUR).toISOString();
  const wanted = new Set(projectIds);
  return GROUP_WORLD_PROJECTS.filter((p) => wanted.size === 0 || wanted.has(groupWorldProjectId(p.name))).flatMap((p) =>
    (CHATS[p.name] ?? []).map((chat, i) =>
      create(ChatSchema, {
      id: `gc-chat-${p.name}-${i}`,
      userId: APP_USER.id,
      title: chat.title,
      projectId: groupWorldProjectId(p.name),
      createdAt: ago(chat.ago),
      updatedAt: ago(chat.ago),
      lastActive: ago(chat.ago),
      }),
    ),
  );
}

/** The org's catalog, project list and the Storefront group: the shell's scope reads. */
export function groupCatalogOverlay(options: GroupWorldOptions = {}): FixturePack {
  const catalog = () => packJson(ListProjectsWithAppsResponseSchema, catalogJson(options));
  const projects = () => catalogJson(options).projects.map((row) => row.project);
  return defineFixturePack({
    name: "group-world-catalog",
    scenario: {
      ...serve(ProjectService, {
        listProjectsWithApps: catalog,
        listProjects: () => packJson(ListProjectsResponseSchema, { projects: projects(), total: projects().length }),
        getProject: (req, defaults) => {
          const known = projects().some((p) => p.id === req.projectId);
          return known ? { project: catalog().projects.find((row) => row.project?.id === req.projectId)?.project } : defaults.getProject(req);
        },
        listProjectTags: () => ({ tags: [] }),
      }),
      ...serve(ChatService, {
        listChats: async (req, defaults) => {
          const res = await defaults.listChats(req);
          const chats = chatsOf([req.projectId, ...req.projectIds].filter(Boolean));
          return { ...res, chats: [...res.chats, ...chats], total: res.total + chats.length };
        },
      }),
      ...serve(ProjectGroupService, {
        listProjectGroups: () => ({ groups: [group(options)] }),
        getProjectGroup: () => ({ group: group(options) }),
      }),
    },
  });
}

/**
 * shop, billing and search deployed, ledger not, in the group Storefront.
 * `split`: shop's three services told one per app (multiApp.ts SPLIT_KEEP).
 * `extraApps`, `catalog`: a grown world (GroupWorldOptions); the extra apps'
 * console reads answer empty (multiApp.ts tells only GROUP_APPS).
 */
export function groupWorldPack({ split = false, ...world }: { split?: boolean } & GroupWorldOptions = {}): FixturePack {
  const grown = !!world.extraApps || !!world.catalog;
  return defineFixturePack({
    name: `${split ? "group-world-split" : "group-world"}${grown ? "-grown" : ""}`,
    extends: [
      shopAppPack({ org: DEMO_ORG }),
      defineFixturePack({ name: "group-world-console", scenario: () => multiAppScenario(undefined, undefined, { split }) }),
      groupCatalogOverlay(world),
      ...groupSectionOverlays({ split }),
    ],
  });
}
