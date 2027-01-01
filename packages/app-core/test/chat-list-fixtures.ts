// One chat list, run by both frontends through their real list components: how
// it is ordered under each sort, grouped by project and workspace, and narrowed
// by the machine filter. A chat's title is its id.
//
// Native offers no sort choice: its Recent list draws `needs_attention_first`,
// and its search screen keeps the server's order. The other sorts are still run
// from here on both sides.

/** Minutes after the fixture's start. */
const at = (minute: number) =>
  new Date(Date.UTC(2027, 0, 1, 0, minute)).toISOString();

export interface FixtureWorkspace {
  id: string;
  projectId: string;
  name: string;
  isMain: boolean;
  /** A branch workspace's machine, which its unpinned chats run on. */
  daemonId?: string;
}

export const fixtureProjects = [
  { id: "app", name: "Project app" },
  { id: "lib", name: "Project lib" },
];

export const fixtureWorkspaces: FixtureWorkspace[] = [
  { id: "app-main", projectId: "app", name: "app main", isMain: true },
  {
    id: "app-feature",
    projectId: "app",
    name: "app feature",
    isMain: false,
    daemonId: "box",
  },
  { id: "lib-main", projectId: "lib", name: "lib main", isMain: true },
];

/** "laptop" is the default machine. */
export const fixtureMachines = ["laptop", "box"];

export interface FixtureChat {
  id: string;
  projectId: string;
  /** Absent: the project's main workspace. */
  worktreeId?: string;
  createdAt: string;
  lastMessageAt: string;
  generalChat?: boolean;
  activeDaemonId?: string;
  noMachine?: boolean;
  unread?: boolean;
  awaitingInput?: boolean;
}

const chat = (
  id: string,
  projectId: string,
  created: number,
  extra: Partial<FixtureChat> = {},
): FixtureChat => ({
  id,
  projectId,
  createdAt: at(created),
  lastMessageAt: at(created),
  ...extra,
});

/** As the server lists them: no sort here is this order. */
export const fixtureChats: FixtureChat[] = [
  chat("general-old", "system", 1, { generalChat: true }),
  // Same times as tie-a, listed first: only the id decides their order.
  chat("tie-b", "app", 4),
  chat("tie-a", "app", 4),
  // The oldest branch chat, the latest to speak, and unread.
  chat("feature-old", "app", 2, {
    worktreeId: "app-feature",
    lastMessageAt: at(9),
    unread: true,
  }),
  chat("feature-new", "app", 6, { worktreeId: "app-feature" }),
  chat("lib-blocked", "lib", 3, { awaitingInput: true, activeDaemonId: "box" }),
  chat("lib-idle", "lib", 7),
  chat("lib-nomachine", "lib", 0, { noMachine: true }),
  chat("general-new", "system", 5, { generalChat: true }),
];

/** One project's chats, in the order drawn, workspace by workspace. */
export type FixtureSection = [
  projectId: string,
  workspaces: Array<[workspaceId: string, chats: string[]]>,
];

export interface FixtureOrder {
  general: string[];
  projects: FixtureSection[];
}

export const fixtureOrders: Record<
  "newest_first" | "recent_activity" | "needs_attention_first",
  FixtureOrder
> = {
  newest_first: {
    general: ["general-new", "general-old"],
    projects: [
      ["lib", [["lib-main", ["lib-idle", "lib-blocked", "lib-nomachine"]]]],
      [
        "app",
        [
          ["app-feature", ["feature-new", "feature-old"]],
          ["app-main", ["tie-a", "tie-b"]],
        ],
      ],
    ],
  },
  recent_activity: {
    general: ["general-new", "general-old"],
    projects: [
      [
        "app",
        [
          ["app-feature", ["feature-old", "feature-new"]],
          ["app-main", ["tie-a", "tie-b"]],
        ],
      ],
      ["lib", [["lib-main", ["lib-idle", "lib-blocked", "lib-nomachine"]]]],
    ],
  },
  needs_attention_first: {
    general: ["general-new", "general-old"],
    projects: [
      [
        "app",
        [
          ["app-feature", ["feature-old", "feature-new"]],
          ["app-main", ["tie-a", "tie-b"]],
        ],
      ],
      ["lib", [["lib-main", ["lib-blocked", "lib-idle", "lib-nomachine"]]]],
    ],
  },
};

/** The `newest_first` list under each machine selection. General chats always show. */
export const fixtureMachineFilters: Array<{
  name: string;
  filter: string[];
  projects: FixtureSection[];
  /** The same selection under `needs_attention_first`, where that differs. */
  attentionFirst?: FixtureSection[];
}> = [
  {
    name: "a branch workspace's machine and a pinned chat's",
    filter: ["box"],
    projects: [
      ["app", [["app-feature", ["feature-new", "feature-old"]]]],
      ["lib", [["lib-main", ["lib-blocked"]]]],
    ],
    attentionFirst: [
      ["app", [["app-feature", ["feature-old", "feature-new"]]]],
      ["lib", [["lib-main", ["lib-blocked"]]]],
    ],
  },
  {
    name: "the default machine, for chats that name none",
    filter: ["laptop"],
    projects: [
      ["lib", [["lib-main", ["lib-idle"]]]],
      ["app", [["app-main", ["tie-a", "tie-b"]]]],
    ],
  },
  {
    name: "chats with no machine",
    filter: ["__no_machine__"],
    projects: [["lib", [["lib-main", ["lib-nomachine"]]]]],
  },
];

export const chatIds = (projects: FixtureSection[]) =>
  projects.map(
    ([projectId, workspaces]) =>
      [projectId, workspaces.flatMap(([, ids]) => ids)] as const,
  );
