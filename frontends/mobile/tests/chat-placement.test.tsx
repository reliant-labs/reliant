import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, beforeEach, expect, it, jest } from "@jest/globals";
import { chatPlacementAction, moveTarget } from "@reliantlabs/app-core/chat-placement";
import { QueryClientProvider, type QueryClient } from "@tanstack/react-query";
import { useEffect } from "react";
import { act, create } from "react-test-renderer";
import { Switch } from "react-native";

import { ChatNoticeBar } from "../src/components/chat-notice-bar";
import { ChatActivity, ChatState, type Chat } from "../src/gen/reliant/v1/chat_pb";
import { ProjectInstallState } from "../src/gen/reliant/v1/project_pb";
import { WorktreeStatus } from "../src/gen/reliant/v1/worktree_pb";
import { chats, projects, repos, settings, worktrees } from "../src/lib/chats";
import { createQueryClient } from "../src/lib/query-client";
import { useChatCommands } from "../src/lib/use-chat-commands";

jest.mock("../src/lib/chats", () => ({
  chats: {
    getChat: jest.fn(),
    branchChat: jest.fn(),
    moveChatToProject: jest.fn(),
    continueChatInProject: jest.fn(),
  },
  projects: { listProjects: jest.fn(), listProjectDaemons: jest.fn() },
  repos: { listRepos: jest.fn() },
  settings: { getPreferences: jest.fn() },
  worktrees: {
    createWorktree: jest.fn(),
    getWorktree: jest.fn(),
    listWorktrees: jest.fn(),
    getWorktreeGitStatus: jest.fn(),
  },
}));
let mockIds = 0;
jest.mock("expo-crypto", () => ({ randomUUID: () => `id-${++mockIds}` }));
jest.mock("../src/components/native-icon", () => ({ NativeIcon: () => null }));
jest.mock("react-native-safe-area-context", () => ({
  SafeAreaProvider: ({ children }: { children: React.ReactNode }) => children,
  SafeAreaView: ({ children }: { children: React.ReactNode }) => children,
}));

const server = {
  chats: jest.mocked(chats),
  projects: jest.mocked(projects),
  repos: jest.mocked(repos),
  settings: jest.mocked(settings),
  worktrees: jest.mocked(worktrees),
};
const source = {
  id: "c1",
  title: "Invoices",
  projectId: "p1",
  worktreeId: "wt-fix",
  worktree: { id: "wt-fix", name: "fix", branch: "fix", isMain: false },
  state: ChatState.IDLE,
  activity: ChatActivity.IDLE,
  activeDaemonId: "laptop",
} as Chat;
const general = {
  id: "g1",
  title: "Ideas",
  generalChat: true,
  state: ChatState.IDLE,
  activity: ChatActivity.IDLE,
} as Chat;
const workspace = {
  id: "wt-new",
  name: "try-it",
  projectId: "p1",
  status: WorktreeStatus.ACTIVE,
  failureReason: "",
};

let client: QueryClient;
let tree: ReturnType<typeof create>;
let commands: ReturnType<typeof useChatCommands>;
let onScreen: string | undefined;
const show = jest.fn((chat: Chat) => {
  onScreen = chat.id;
});

function Harness() {
  const current = useChatCommands({
    orgId: "o1",
    isOpen: (id) => onScreen === id,
    place: () => onScreen ?? "",
    leave: () => {},
    show,
  });
  useEffect(() => {
    commands = current;
  });
  return (
    <>
      {current.sheets}
      {current.notice ? (
        <ChatNoticeBar notice={current.notice} onDismiss={current.dismissNotice} />
      ) : null}
    </>
  );
}

async function flush(ms = 0) {
  await act(async () => {
    await jest.advanceTimersByTimeAsync(ms);
  });
}
const text = () => {
  const words: string[] = [];
  const walk = (node: unknown) => {
    if (typeof node === "string") words.push(node);
    else if (Array.isArray(node)) node.forEach(walk);
    else if (node) walk((node as { children?: unknown }).children);
  };
  walk(tree.toJSON());
  return words.join("");
};
const button = (label: string) =>
  tree.root.findAll(
    (node) =>
      typeof node.props.onPress === "function" &&
      !!node.props.accessibilityRole &&
      (node.props.accessibilityLabel === label ||
        node.findAll((inner) => inner.props.children === label).length > 0),
  )[0];
async function press(label: string) {
  const target = button(label);
  if (!target) throw new Error(`No button “${label}” in: ${text()}`);
  if (target.props.disabled) throw new Error(`“${label}” is disabled`);
  await act(async () => target.props.onPress());
  await flush();
}
async function open(action: () => void) {
  await act(async () => action());
  await flush();
}
const place = (chat: Chat, label: string) =>
  open(() => {
    const item = commands.manageItems(chat).find((row) => row.label === label);
    if (!item) throw new Error(`No row ${label}`);
    item.onPress();
  });
async function nameWorkspace(name: string) {
  await press("Branch to new workspace");
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Workspace name" }).props.onChangeText(name),
  );
}

beforeEach(async () => {
  jest.useFakeTimers();
  // Not resetAllMocks, which would also empty React Native's own.
  for (const service of Object.values(server))
    for (const call of Object.values(service)) (call as jest.Mock).mockReset();
  show.mockReset();
  show.mockImplementation((chat) => {
    onScreen = chat.id;
  });
  mockIds = 0;
  onScreen = "c1";
  server.chats.getChat.mockImplementation((async ({ chatId }: { chatId: string }) => ({
    chat: chatId === "g1" ? general : source,
  })) as never);
  server.chats.branchChat.mockResolvedValue({ chat: { ...source, id: "branch" } } as never);
  server.projects.listProjects.mockResolvedValue({
    projects: [
      { id: "p1", name: "billing", isGitRepo: true },
      { id: "p2", name: "properties", isGitRepo: true },
      { id: "p3", name: "cloning", isGitRepo: true },
      { id: "p4", name: "shared", viewerAccess: true },
      { id: "p0", name: "general", systemGeneralChat: true },
    ],
  } as never);
  server.projects.listProjectDaemons.mockResolvedValue({
    projectDaemons: [
      { projectId: "p2", daemonId: "laptop", installState: ProjectInstallState.INSTALLED },
      { projectId: "p3", daemonId: "laptop", installState: ProjectInstallState.INSTALLING },
    ],
  } as never);
  server.repos.listRepos.mockResolvedValue({ repos: [{ id: "r1", relativePath: "" }] } as never);
  server.settings.getPreferences.mockResolvedValue({
    branchCopyUncommittedFilesDefault: false,
  } as never);
  server.worktrees.getWorktreeGitStatus.mockResolvedValue({
    branch: "fix",
    modifiedFiles: ["a.go"],
    stagedFiles: ["a.go"],
    untrackedFiles: ["b.go"],
  } as never);
  server.worktrees.createWorktree.mockResolvedValue({ worktree: workspace } as never);
  server.worktrees.getWorktree.mockResolvedValue({ worktree: workspace } as never);
  client = createQueryClient();
  await act(async () => {
    tree = create(
      <QueryClientProvider client={client}>
        <Harness />
      </QueryClientProvider>,
    );
  });
});
afterEach(() => {
  act(() => tree.unmount());
  client.clear();
  jest.useRealTimers();
});

it("chooses the owner's row by web's rule", () => {
  const labels = (chat: Chat) => commands.manageItems(chat).map(({ label }) => label);
  expect(labels(source)).toContain("Move to project…");
  expect(labels(general)).toContain("Continue in a project…");
  const archived = labels({ ...source, state: ChatState.ARCHIVED });
  expect(archived).not.toContain("Move to project…");
  expect(chatPlacementAction({ ...source, viewerAccess: true })).toBeUndefined();
  expect(moveTarget([], "p", { noMachine: true }).hint).toBe("Stays without a machine");
});

it("branches in place from the sheet", async () => {
  await open(() => commands.branch(source, "m1"));
  await press("Branch in place");
  expect(server.chats.branchChat).toHaveBeenCalledWith({ chatId: "c1", messageId: "m1" });
  expect(show).toHaveBeenCalledTimes(1);
  expect(text()).toContain("You’re in a new branch");
});

it("branches in place at once where a project has no workspaces", async () => {
  client.setQueryData(["projects"], { projects: [{ id: "p1", noCheckout: true }] });
  await open(() => commands.branch(source, "m1"));
  expect(server.chats.branchChat).toHaveBeenCalledWith({ chatId: "c1", messageId: "m1" });
});

it("makes a workspace from the chat's own, then branches into it", async () => {
  await open(() => commands.branch(source, "m1"));
  await nameWorkspace(" try  it ");
  expect(text()).toContain("Its git branch will be “try-it”.");
  expect(text()).toContain("It starts from “fix”.");
  await act(async () => tree.root.findByType(Switch).props.onValueChange(true));
  await press("Create and branch");
  expect(server.worktrees.createWorktree).toHaveBeenCalledWith({
    projectId: "p1",
    name: "try-it",
    branch: "try-it",
    baseBranch: "fix",
    chatId: "c1",
    sourceWorktreeId: "wt-fix",
    copyFiles: [".env", ".env.local", "a.go", "b.go"],
    force: false,
    idempotencyKey: "id-1",
  });
  expect(server.chats.branchChat).toHaveBeenCalledWith({
    chatId: "c1",
    messageId: "m1",
    worktreeId: "wt-new",
  });
  expect(onScreen).toBe("branch");
  expect(text()).toContain("new branch in workspace “try-it”");
});

it("leaves uncommitted files behind unless asked, as the preference says", async () => {
  await open(() => commands.branch(source, "m1"));
  await nameWorkspace("try-it");
  expect(tree.root.findByType(Switch).props.value).toBe(false);
  await press("Create and branch");
  expect(server.worktrees.createWorktree.mock.calls[0][0].copyFiles).toEqual([
    ".env",
    ".env.local",
  ]);
});

it("reads each repository's files from the workspace root, and names no common base", async () => {
  server.repos.listRepos.mockResolvedValue({
    repos: [
      { id: "r1", relativePath: "api" },
      { id: "r2", relativePath: "web" },
    ],
  } as never);
  server.settings.getPreferences.mockResolvedValue({
    branchCopyUncommittedFilesDefault: true,
  } as never);
  server.worktrees.getWorktreeGitStatus.mockImplementation((async ({
    repoId,
  }: {
    repoId: string;
  }) => {
    if (repoId === "r2") throw new ConnectError("offline", Code.Unavailable);
    return { branch: "fix", modifiedFiles: ["a.go"], stagedFiles: [], untrackedFiles: [] };
  }) as never);
  await open(() => commands.branch(source, "m1"));
  await nameWorkspace("try-it");
  expect(text()).toContain("each repository’s default branch");
  expect(text()).toContain("Couldn’t check all of this chat’s workspace");
  await press("Create and branch");
  expect(server.worktrees.createWorktree.mock.calls[0][0]).toMatchObject({
    baseBranch: undefined,
    copyFiles: [".env", ".env.local", "api/a.go"],
  });
});

it("reuses the workspace when only the branch failed", async () => {
  server.chats.branchChat.mockRejectedValueOnce(
    new ConnectError("this chat is held", Code.FailedPrecondition),
  );
  await open(() => commands.branch(source, "m1"));
  await nameWorkspace("try-it");
  await press("Create and branch");
  expect(text()).toContain("Workspace “try-it” was created, but the chat wasn’t branched into it.");
  expect(text()).toContain("this chat is held");
  expect(show).not.toHaveBeenCalled();
  await press("Try branching again");
  expect(server.worktrees.createWorktree).toHaveBeenCalledTimes(1);
  expect(server.chats.branchChat).toHaveBeenLastCalledWith({
    chatId: "c1",
    messageId: "m1",
    worktreeId: "wt-new",
  });
  expect(onScreen).toBe("branch");
});

it("reuses the workspace even after the sheet was closed and opened again", async () => {
  server.chats.branchChat.mockRejectedValueOnce(new Error("offline"));
  await open(() => commands.branch(source, "m1"));
  await nameWorkspace("try-it");
  await press("Create and branch");
  await press("Cancel");
  // A workspace that is there does not need the chat's own to be read again.
  server.repos.listRepos.mockRejectedValueOnce(new Error("offline"));
  await open(() => commands.branch(source, "m1"));
  await press("Branch to new workspace");
  expect(text()).toContain("Workspace “try-it” was created earlier");
  expect(text()).not.toContain("Couldn’t read this chat’s workspace");
  await press("Try branching again");
  expect(server.worktrees.createWorktree).toHaveBeenCalledTimes(1);
  expect(onScreen).toBe("branch");
});

it("keeps one key when a create goes unanswered, and a new one once it failed for good", async () => {
  server.worktrees.createWorktree
    .mockRejectedValueOnce(new Error("network"))
    .mockResolvedValueOnce({ worktree: { ...workspace, status: WorktreeStatus.FAILED } } as never);
  await open(() => commands.branch(source, "m1"));
  await nameWorkspace("try-it");
  await press("Create and branch");
  expect(text()).toContain("Couldn’t create the workspace. Try again.");
  await press("Create and branch");
  const keys = server.worktrees.createWorktree.mock.calls.map(([call]) => call.idempotencyKey);
  expect(keys).toEqual(["id-1", "id-1", "id-2"]);
  expect(server.chats.branchChat).toHaveBeenCalledTimes(1);
});

it("lets the person rename when the made workspace is gone and its name is taken", async () => {
  server.chats.branchChat.mockRejectedValueOnce(new Error("offline"));
  await open(() => commands.branch(source, "m1"));
  await nameWorkspace("try-it");
  await press("Create and branch");
  server.worktrees.getWorktree.mockRejectedValueOnce(new ConnectError("gone", Code.NotFound));
  server.worktrees.createWorktree.mockRejectedValueOnce(
    new ConnectError("taken", Code.AlreadyExists),
  );
  await press("Try branching again");
  expect(text()).toContain("A workspace named “try-it” already exists.");
  expect(tree.root.findByProps({ accessibilityLabel: "Workspace name" }).props.editable).toBe(true);
  expect(button("Create and branch")).toBeTruthy();
});

it("says when the workspace of a new branch is still being set up, and how that ended", async () => {
  const creating = { ...workspace, status: WorktreeStatus.CREATING };
  server.worktrees.createWorktree.mockResolvedValue({ worktree: creating } as never);
  server.worktrees.getWorktree
    .mockResolvedValueOnce({ worktree: creating } as never)
    .mockRejectedValueOnce(new Error("offline"))
    .mockResolvedValueOnce({
      worktree: {
        ...workspace,
        status: WorktreeStatus.FAILED,
        failureReason: "base branch 'x' doesn't exist.",
      },
    } as never);
  await open(() => commands.branch(source, "m1"));
  await nameWorkspace("try-it");
  await press("Create and branch");
  expect(text()).toContain("still being set up");
  await flush(6_000);
  expect(text()).toContain("still being set up");
  await flush(3_000);
  expect(text()).toContain(
    "Couldn’t create workspace “try-it”: base branch 'x' doesn't exist. The",
  );
  await flush(30_000);
  expect(server.worktrees.getWorktree).toHaveBeenCalledTimes(3);
});

it("tells a person who left when the workspace is ready, still with the way in", async () => {
  const creating = { ...workspace, status: WorktreeStatus.CREATING };
  const made = Promise.withResolvers<never>();
  server.worktrees.createWorktree.mockReturnValueOnce(made.promise);
  await open(() => commands.branch(source, "m1"));
  await nameWorkspace("try-it");
  await press("Create and branch");
  await press("Done");
  onScreen = "other";
  await act(async () => made.resolve({ worktree: creating } as never));
  await flush();
  expect(text()).toContain("still being set up. Wait before you send.");
  await flush(3_000);
  expect(text()).toContain("Workspace “try-it” is ready.");
  expect(onScreen).toBe("other");
  await press("Open");
  expect(onScreen).toBe("branch");
});

it("does not guess where a new workspace starts when the chat's own can't be read", async () => {
  server.repos.listRepos.mockRejectedValueOnce(new Error("offline"));
  await open(() => commands.branch(source, "m1"));
  await nameWorkspace("try-it");
  expect(text()).toContain("Couldn’t read this chat’s workspace");
  expect(button("Create and branch").props.disabled).toBe(true);
  await press("Check again");
  expect(text()).toContain("It starts from “fix”.");
  expect(button("Create and branch").props.disabled).toBe(false);
});

it("does not pull back a person who left while the branch was made", async () => {
  const made = Promise.withResolvers<never>();
  server.worktrees.createWorktree.mockReturnValueOnce(made.promise);
  await open(() => commands.branch(source, "m1"));
  await nameWorkspace("try-it");
  await press("Create and branch");
  await press("Done");
  expect(text()).toContain("Creating the workspace…");
  onScreen = "other";
  await act(async () => made.resolve({ worktree: workspace } as never));
  await flush();
  expect(show).not.toHaveBeenCalled();
  expect(text()).toContain("Branch created in workspace “try-it”");
  await press("Open");
  expect(onScreen).toBe("branch");
});

it("offers the project's other live workspaces, with loading, failed and empty states", async () => {
  server.worktrees.listWorktrees.mockRejectedValueOnce(new Error("offline"));
  await open(() => commands.branch(source, "m1"));
  await press("Branch to existing workspace");
  expect(text()).toContain("Workspaces couldn’t load.");
  const row = { lastActive: "", status: WorktreeStatus.ACTIVE };
  server.worktrees.listWorktrees.mockResolvedValue({
    worktrees: [
      { ...row, id: "wt-main", name: "main", branch: "main", isMain: true },
      { ...row, id: "wt-fix", name: "fix", branch: "fix" },
      { ...row, id: "wt-old", name: "old", branch: "old", deletedAt: "2026-01-01" },
      { ...row, id: "wt-bad", name: "bad", branch: "bad", status: WorktreeStatus.FAILED },
      { ...row, id: "wt-two", name: "two", branch: "two" },
    ],
  } as never);
  await press("Retry");
  const rows = tree.root.findAll(
    (node) => node.props.accessibilityRole === "radio" && !!node.props.onPress,
  );
  expect([...new Set(rows.map((node) => node.props.accessibilityLabel))]).toEqual([
    "Main workspace, main",
    "two, two",
  ]);
  expect(button("Branch chat").props.disabled).toBe(true);
  await press("two, two");
  await press("Branch chat");
  expect(server.chats.branchChat).toHaveBeenCalledWith({
    chatId: "c1",
    messageId: "m1",
    worktreeId: "wt-two",
  });
  expect(onScreen).toBe("branch");
});

it("says when there is no other workspace", async () => {
  server.worktrees.listWorktrees.mockResolvedValue({ worktrees: [] } as never);
  await open(() => commands.branch(source, "m1"));
  await press("Branch to existing workspace");
  expect(text()).toContain("This project has no other workspaces.");
  expect(button("Branch chat")).toBeUndefined();
});

it("moves a chat, saying first that it leaves its workspace", async () => {
  const moved = { ...source, projectId: "p2" };
  server.chats.moveChatToProject
    .mockRejectedValueOnce(new ConnectError("this chat is paused", Code.FailedPrecondition))
    .mockRejectedValueOnce(new ConnectError("secret detail", Code.Internal))
    .mockResolvedValueOnce({ chat: moved } as never);
  const refreshed: unknown[] = [];
  const invalidate = client.invalidateQueries.bind(client);
  client.invalidateQueries = (filters, options) => {
    refreshed.push(filters?.queryKey?.[0]);
    return invalidate(filters, options);
  };
  await place(source, "Move to project…");
  expect(text()).toContain("This chat runs in workspace “fix”, which stays with billing.");
  expect(text()).not.toContain("shared");
  expect(text()).not.toContain("general");
  const cloning = "cloning, Not set up on any of your machines yet";
  expect(button(cloning).props.disabled).toBe(true);
  await press("properties, On this chat's machine");
  await press("Leave workspace and move");
  expect(text()).toContain("this chat is paused");
  await press("Leave workspace and move");
  expect(text()).toContain("Couldn’t move the chat. Try again.");
  expect(text()).not.toContain("secret detail");
  expect(text()).not.toContain("Moved to");
  await press("Leave workspace and move");
  expect(server.chats.moveChatToProject).toHaveBeenLastCalledWith({
    chatId: "c1",
    projectId: "p2",
    leaveWorkspace: true,
  });
  expect(show.mock.calls[0][0].projectId).toBe("p2");
  expect(text()).toBe("Moved to properties");
  for (const key of ["recent-chats", "archived-chats", "search-chats", "chat-inbox", "chat-detail"])
    expect(refreshed).toContain(key);
});

it("does not ask to leave the main workspace", async () => {
  const main = { ...source, worktree: { ...source.worktree, isMain: true } } as Chat;
  server.chats.getChat.mockResolvedValue({ chat: main } as never);
  server.chats.moveChatToProject.mockResolvedValue({ chat: main } as never);
  await place(main, "Move to project…");
  await press("properties, On this chat's machine");
  await press("Move");
  expect(server.chats.moveChatToProject.mock.calls[0][0].leaveWorkspace).toBe(false);
});

it("does not move a chat that has started working since it was listed", async () => {
  server.chats.getChat.mockResolvedValueOnce({
    chat: { ...source, activity: ChatActivity.RUNNING },
  } as never);
  await place(source, "Move to project…");
  expect(text()).toContain("This chat is busy.");
  await press("properties, On this chat's machine");
  expect(button("Leave workspace and move").props.disabled).toBe(true);
  await flush(5_100);
  expect(text()).not.toContain("This chat is busy.");
  expect(button("Leave workspace and move").props.disabled).toBe(false);
});

it("can retry when projects do not load", async () => {
  server.projects.listProjects.mockRejectedValueOnce(new Error("offline"));
  await place(source, "Move to project…");
  expect(text()).toContain("Your projects couldn’t load.");
  await press("Retry");
  expect(text()).toContain("properties");
});

it("continues a chat in a project with one id across retries", async () => {
  onScreen = "g1";
  server.chats.continueChatInProject
    .mockRejectedValueOnce(new Error("network"))
    .mockResolvedValueOnce({ chat: { id: "next", projectId: "p2" } } as never);
  await place(general, "Continue in a project…");
  expect(text()).toContain("Attachments and tool activity are not copied.");
  expect(text()).toContain("nothing runs until you send a message");
  await press("properties");
  await press("Create project chat");
  expect(text()).toContain("Couldn’t continue in this project. Try again.");
  // Closing the sheet does not lose the try.
  await press("Cancel");
  await place(general, "Continue in a project…");
  await press("properties");
  await press("Create project chat");
  const calls = server.chats.continueChatInProject.mock.calls.map(([call]) => call);
  expect(calls[0]).toEqual({ chatId: "g1", projectId: "p2", continuationId: "id-1" });
  expect(calls[1]).toEqual(calls[0]);
  expect(onScreen).toBe("next");
  expect(text()).toContain("Nothing runs until you send.");
});
