// Copyright (c) 2026 Reliant Labs

/**
 * Project groups, for a new chat's scope picker (Chat/NewChatScopeChip) and a
 * group chat's composer (mockups-nav/new-chat-scope.png):
 *
 *   - Alex has four more projects, reliant, forge, control-plane and
 *     landing-page, and two the Mobile group's tag rule picks, expo-app and
 *     ios-widgets. All but landing-page and the mobile two are checked out on
 *     the cloud machine; those are on the laptop only.
 *   - Three groups: Platform (forge, reliant, control-plane), Web
 *     (landing-page, reliant) and Mobile (the rule `team:mobile`).
 *   - THE fixture chat (cart totals) was started on Platform: its projects
 *     are the ones snapshotted from it.
 *
 * An overlay (../overlays.ts `chat-scope`), so the pack's own world (and
 * every baseline drawn from it) does not move.
 */
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";

import { ChatKindFilter, ChatService } from "@/gen/reliant/v1/chat_pb";
import { ProjectGroupMembership, ProjectGroupService } from "@/gen/reliant/v1/project_group_pb";
import { ProjectInstallState, ProjectSchema, ProjectService, ProjectWithAppsSchema, type Project } from "@/gen/reliant/v1/project_pb";
import { ResourceVisibility } from "@/gen/reliant/v1/common_pb";

import { serve } from "../handlers/serve";
import { DAY, HOUR, MINUTE } from "../shopStory";
import { projectCatalog } from "../handlers/reliant/projects";
import { APP_USER, CHAT_IDS, chats, DAEMON_IDS, DAEMON_NAMES, isoAgo, projects, worktreeSummary } from "../workspace";

const ID = {
  reliant: "shop-proj-reliant",
  forge: "shop-proj-forge",
  controlPlane: "shop-proj-control-plane",
  landing: "shop-proj-landing-page",
  expo: "shop-proj-expo-app",
  widgets: "shop-proj-ios-widgets",
} as const;

const project = (id: string, name: string): Project =>
  create(ProjectSchema, {
    id, userId: APP_USER.id, name, path: `/home/workspace/projects/${name}`, isGitRepo: true, defaultBranch: "main",
    createdAt: isoAgo(30 * DAY), updatedAt: isoAgo(DAY), lastActive: isoAgo(2 * HOUR), remoteUrl: `https://github.com/acme/${name}.git`,
  });

const scopeProjects = (): Project[] => [
  project(ID.reliant, "reliant"),
  project(ID.forge, "forge"),
  project(ID.controlPlane, "control-plane"),
  project(ID.landing, "landing-page"),
  project(ID.expo, "expo-app"),
  project(ID.widgets, "ios-widgets"),
];

const allProjects = () => [...scopeProjects(), ...projects()];

const ON_CLOUD = [ID.reliant, ID.forge, ID.controlPlane];
const ON_LAPTOP = [ID.landing, ID.expo, ID.widgets];

const install = (p: Project, daemonId: string, daemonName: string) => ({
  projectId: p.id, daemonId, path: p.path, defaultBranch: "main", clonedAt: isoAgo(12 * DAY),
  installState: ProjectInstallState.INSTALLED, installError: "", verifiedAt: isoAgo(3 * HOUR), daemonName, nestedRepos: [],
});

const groupOf = (id: string, name: string, memberProjectIds: string[], extra: { membership?: ProjectGroupMembership; tagRule?: string[] } = {}) => ({
  id, name, memberProjectIds, memberCount: memberProjectIds.length, createdByUserId: APP_USER.id,
  visibility: ResourceVisibility.PRIVATE, membership: extra.membership ?? ProjectGroupMembership.EXPLICIT, tagRule: extra.tagRule ?? [],
  canEdit: true, createdAt: isoAgo(7 * DAY), updatedAt: isoAgo(DAY),
});

export const SCOPE_GROUP_IDS = { platform: "shop-group-platform", web: "shop-group-web", mobile: "shop-group-mobile" } as const;

/** The pack's chats, the fixture chat started on Platform. */
const scopedChats = () =>
  chats().map((chat) => (chat.id === CHAT_IDS.cartTotals ? { ...chat, projectGroupId: SCOPE_GROUP_IDS.platform } : chat));

export function chatScopeHandlers() {
  return {
    ...serve(ProjectService, {
      listProjects: () => {
        const list = allProjects();
        return { projects: list, total: list.length };
      },
      // The sidebar and the selector read the catalog: the new projects are in it, with no apps.
      listProjectsWithApps: () => {
        const catalog = projectCatalog();
        return { ...catalog, projects: [...scopeProjects().map((project) => create(ProjectWithAppsSchema, { project })), ...catalog.projects] };
      },
      listProjectDaemons: () => ({
        projectDaemons: [
          ...projects().map((p) => install(p, DAEMON_IDS.cloud, DAEMON_NAMES.cloud)),
          ...scopeProjects().filter((p) => ON_CLOUD.includes(p.id as never)).map((p) => install(p, DAEMON_IDS.cloud, DAEMON_NAMES.cloud)),
          ...scopeProjects().filter((p) => ON_LAPTOP.includes(p.id as never)).map((p) => install(p, DAEMON_IDS.laptop, DAEMON_NAMES.laptop)),
        ],
      }),
    }),
    ...serve(ProjectGroupService, {
      listProjectGroups: () => ({
        groups: [
          groupOf(SCOPE_GROUP_IDS.platform, "Platform", [ID.forge, ID.reliant, ID.controlPlane]),
          groupOf(SCOPE_GROUP_IDS.web, "Web", [ID.landing, ID.reliant]),
          groupOf(SCOPE_GROUP_IDS.mobile, "Mobile", [ID.expo, ID.widgets], { membership: ProjectGroupMembership.TAG_RULE, tagRule: ["team:mobile"] }),
        ],
      }),
    }),
    ...serve(ChatService, {
      // The list says so too, so the sidebar lists the chat in Platform's own
      // section (ChatShellNav: a group chat lives under its group), whose
      // heading's `+` starts a chat on the group. A group's lens reads its
      // chats by group (ListChatsRequest.project_group_id).
      listChats: (req) => {
        if (req.kind === ChatKindFilter.PHONE) return { chats: [], total: 0, lastUserUpdateSequence: 10n, mainWorktrees: [] };
        const wanted = new Set([req.projectId, ...req.projectIds].filter(Boolean));
        const list = scopedChats().filter((c) =>
          req.projectGroupId ? c.projectGroupId === req.projectGroupId : !wanted.size || wanted.has(c.projectId),
        );
        const mainWorktrees = [worktreeSummary("main"), worktreeSummary("docsMain")].filter((w) => !wanted.size || wanted.has(w.projectId));
        return { chats: list, total: list.length, lastUserUpdateSequence: 10n, mainWorktrees };
      },
      getChat: (req) => {
        const chat = scopedChats().find((c) => c.id === req.chatId);
        if (!chat) throw new ConnectError("chat not found", Code.NotFound);
        return { chat };
      },
      listChatProjects: (req) => {
        if (req.chatId !== CHAT_IDS.cartTotals) return { projects: [] };
        const byId = new Map(scopeProjects().map((p) => [p.id, p]));
        return {
          projects: [ID.forge, ID.reliant, ID.controlPlane].map((id, index) => ({
            projectId: id, name: byId.get(id)!.name, primary: index === 0, daemonId: DAEMON_IDS.cloud, path: byId.get(id)!.path,
            attachedAt: index === 0 ? "" : isoAgo(20 * MINUTE),
          })),
        };
      },
    }),
  };
}
