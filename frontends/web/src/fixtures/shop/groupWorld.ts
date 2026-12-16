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

interface WorldProject {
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

function catalogRow(p: WorldProject) {
  return {
    project: { ...project(p), viewerAccess: false },
    repos: [{ id: `r-${p.name}`, name: p.name, relativePath: "", remote: `github.com/acme/${p.name}` }],
    apps: [
      {
        name: p.name,
        repoId: `r-${p.name}`,
        subpath: "",
        link: "PROJECT_APP_LINK_SOURCE",
        ...(p.deployedAgo === null
          ? {}
          : {
              hosted: {
                name: p.name,
                createdAt: at(50 * DAY),
                environments: ["dev", "staging", "prod"],
                hasStaticSite: p.name === "shop",
                lastDeployedAt: at(p.deployedAgo * HOUR),
                sources: [{ remote: `github.com/acme/${p.name}`, subpath: "", commit: "9c2e41d07a3f", lastSeenAt: at(p.deployedAgo * HOUR) }],
                warning: "",
              },
            }),
      },
    ],
    checkouts: [],
  };
}

const catalog = () => packJson(ListProjectsWithAppsResponseSchema, { orgId: DEMO_ORG, hostedAppsState: "HOSTED_APPS_STATE_OK", projects: GROUP_WORLD_PROJECTS.map(catalogRow), unlinkedApps: [] });

function group() {
  const memberProjectIds = GROUP_WORLD_PROJECTS.map((p) => groupWorldProjectId(p.name));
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
export function groupCatalogOverlay(): FixturePack {
  return defineFixturePack({
    name: "group-world-catalog",
    scenario: {
      ...serve(ProjectService, {
        listProjectsWithApps: catalog,
        listProjects: () => packJson(ListProjectsResponseSchema, { projects: GROUP_WORLD_PROJECTS.map(project), total: GROUP_WORLD_PROJECTS.length }),
        getProject: (req, defaults) => {
          const p = GROUP_WORLD_PROJECTS.find((candidate) => groupWorldProjectId(candidate.name) === req.projectId);
          return p ? { project: catalog().projects.find((row) => row.project?.id === req.projectId)?.project } : defaults.getProject(req);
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
        listProjectGroups: () => ({ groups: [group()] }),
        getProjectGroup: () => ({ group: group() }),
      }),
    },
  });
}

/**
 * shop, billing and search deployed, ledger not, in the group Storefront.
 * `split`: shop's three services told one per app (multiApp.ts SPLIT_KEEP).
 */
export function groupWorldPack({ split = false }: { split?: boolean } = {}): FixturePack {
  return defineFixturePack({
    name: split ? "group-world-split" : "group-world",
    extends: [
      shopAppPack({ org: DEMO_ORG }),
      defineFixturePack({ name: "group-world-console", scenario: () => multiAppScenario(undefined, undefined, { split }) }),
      groupCatalogOverlay(),
      ...groupSectionOverlays({ split }),
    ],
  });
}
