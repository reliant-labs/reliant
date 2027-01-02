/**
 * A new chat starts on ONE project or ONE project group (lib/chatScope.ts):
 *
 *   - the default is the shell's scope: its group when it is on one, else
 *     the current project;
 *   - a chat on a group sends StartChat.project_group_id, no worktree (the
 *     server picks the primary) and never the deprecated attached_project_ids;
 *   - the scope chip labels each row by what starting there does to the
 *     machine (checked out, or cloned there first), and members that are not
 *     on it are cloned before the start;
 *   - a host without the chip (the workflow editor) owns the chat's project.
 */
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

const startChat = vi.hoisted(() => vi.fn());
const selectChat = vi.hoisted(() => vi.fn());
const toastError = vi.hoisted(() => vi.fn());
const mocks = vi.hoisted(() => ({
  shellGroupId: null as string | null,
  workspaceDaemonId: undefined as string | undefined,
  groups: [] as unknown[],
  groupsAvailable: true,
  projects: [] as Array<{ id: string; name: string; path: string; remote_url?: string }>,
  installs: [] as Array<{ project_id: string; daemon_id: string; install_state: number; install_error?: string }>,
  createProjectFromRepo: vi.fn(),
  openNewChat: vi.fn(async () => undefined),
}));

function storeMock(state: () => any) {
  return Object.assign((selector?: any) => (selector ? selector(state()) : state()), {
    getState: () => state(),
    setState: vi.fn(),
    subscribe: vi.fn(() => () => undefined),
  });
}

const laptop = { daemonId: "d-laptop", hostname: "laptop", status: 1 };

// Where the project is installed decides which machine a new chat names
// (lib/chatMachine defaultMachineDaemon); these suites are not about that.
// "Make default" in the machine picker writes through the query client;
// these tests render no provider and never click it.
vi.mock("@/hooks/useNewChatMachine", () => ({ useNewChatMachine: () => undefined }));
vi.mock("@/hooks/useMakeDefaultMachine", () => ({
  useMakeDefaultMachine: () => ({ makeDefault: vi.fn(), isPending: false }),
}));
vi.mock("@/hooks/project-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/project-queries")>()),
  useProjectDaemonInstalls: () => ({ data: mocks.installs, isLoading: false, refetch: async () => ({ data: mocks.installs }) }),
  useProjects: () => ({ projects: mocks.projects, isLoading: false, error: null, refetch: vi.fn() }),
  getCachedProjects: () => mocks.projects,
  createProjectFromRepo: mocks.createProjectFromRepo,
}));
vi.mock("@/hooks/project-group-queries", () => ({
  useProjectGroups: () => ({ groups: mocks.groups, available: mocks.groupsAvailable }),
}));
vi.mock("@/lib/urlState/shellScopeStore", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/urlState/shellScopeStore")>()),
  useShellGroupId: () => mocks.shellGroupId,
}));
vi.mock("../../../store/openChat", () => ({ openNewChat: mocks.openNewChat }));
vi.mock("../../../hooks/chat-queries", () => ({
  useChatList: () => ({ data: [], isSuccess: true }),
}));
vi.mock("../../../store/chatStore", () => ({
  useChatStore: storeMock(() => ({ hasLoaded: true, chats: new Map(), startChat, selectChat })),
}));
vi.mock("../../../store/worktreeStore", () => ({
  useWorktreeStore: storeMock(() => ({
    currentWorktree: { id: "w-main", branch: "main", name: "main", is_main: true },
    worktrees: [{ id: "w-main", branch: "main", name: "main", is_main: !mocks.workspaceDaemonId, daemon_id: mocks.workspaceDaemonId }],
    switchWorktreeContext: vi.fn(),
    loadWorktrees: vi.fn(),
  })),
}));
// Workspace rows are read through hooks/worktree-queries; answer them from the
// same fixture.
vi.mock("../../../hooks/worktree-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../../hooks/worktree-queries")>()),
  ...(await import("../../../test/worktreeQueriesMock")).worktreeQueriesMock(() => ({
    currentWorktree: { id: "w-main", branch: "main", name: "main", is_main: true },
    worktrees: [{ id: "w-main", branch: "main", name: "main", is_main: !mocks.workspaceDaemonId, daemon_id: mocks.workspaceDaemonId }],
    switchWorktreeContext: vi.fn(),
    loadWorktrees: vi.fn(),
  })),
}));
vi.mock("../../../store/projectStore", () => ({
  useProjectStore: storeMock(() => ({ currentProject: { id: "p1", name: "reliant", default_branch: "main" } })),
}));
vi.mock("../../../store/attachmentStore", () => ({
  useAttachmentStore: storeMock(() => ({ clearAttachments: vi.fn() })),
}));
vi.mock("../../../store/workspaceStateStore", () => ({
  useWorkspaceStateStore: storeMock(() => ({ clearNewChatDraft: vi.fn() })),
}));
vi.mock("../../../store/apiKeySetupStore", () => ({
  useApiKeySetupStore: storeMock(() => ({ ensureApiKeyOrShowModal: vi.fn() })),
}));
vi.mock("../../../store/chatParamsStore", () => ({
  useChatParamsStore: storeMock(() => ({ transferTempToChat: vi.fn() })),
}));
vi.mock("@/hooks/useDaemonStatus", () => ({
  useDaemonStatus: () => ({ activeDaemon: laptop, daemons: [laptop, { daemonId: "d-old-branch", hostname: "old-branch", status: 1 }], loading: false, answered: true, refresh: vi.fn() }),
}));
vi.mock("@/hooks/useDaemonWait", () => ({
  useDaemonWait: () => ({ state: null, retryNow: vi.fn() }),
}));
vi.mock("@/hooks/useBundledDaemonPending", () => ({ useBundledDaemonPending: () => false }));
vi.mock("@/services/controlPlane/capabilities", () => ({ capabilities: { cloudDaemons: true } }));
// The composer: its scope line, a Send button, plus whatever text a prefill last put in it.
vi.mock("../ChatInput", () => ({
  ChatInput: ({
    onSend,
    prefill,
    header,
    placeholder,
    ref,
  }: {
    onSend: (c: string) => Promise<void>;
    prefill?: { text: string; id: number };
    header?: React.ReactNode;
    placeholder?: string;
    ref?: React.Ref<HTMLTextAreaElement>;
  }) => (
    <div>
      {header}
      <textarea ref={ref} aria-label="Chat message" />
      <output data-testid="composer-placeholder">{placeholder ?? ""}</output>
      <output data-testid="composer-prefill">{prefill?.text ?? ""}</output>
      <button type="button" onClick={() => void onSend("refactor the parser").catch(() => undefined)}>
        Send
      </button>
    </div>
  ),
}));
vi.mock("../ResumeDaemonPill", () => ({ ResumeDaemonPill: () => null }));
vi.mock("../OomKillBanner", () => ({ OomKillBanner: () => null }));
vi.mock("../DiskPressureBanner", () => ({ DiskPressureBanner: () => null }));
vi.mock("../MachineHealthBanner", () => ({ MachineHealthBanner: () => null }));
vi.mock("../../DaemonWaitState", () => ({ DaemonWaitState: () => null }));
vi.mock("../../Machines/AddMachineSheet", () => ({ AddMachineSheet: () => null }));
vi.mock("../../Worktrees/CreateWorktreeModal", () => ({ CreateWorktreeModal: () => null }));
vi.mock("../../Worktrees/DiscoverWorktreesModal", () => ({ DiscoverWorktreesModal: () => null }));
vi.mock("../../forge-ui/tooltip", () => ({ default: ({ children }: any) => <>{children}</> }));
vi.mock("../../icons/ReliantIcon", () => ({ ReliantIcon: () => null }));
vi.mock("@/lib/analytics", () => ({ trackEvent: vi.fn() }));
vi.mock("../../../lib/analytics", () => ({ trackEvent: vi.fn() }));
vi.mock("../../../lib/logger", () => ({ logger: { info: vi.fn(), warn: vi.fn(), error: vi.fn() } }));
vi.mock("sonner", () => ({ toast: { error: toastError, success: vi.fn(), info: vi.fn() } }));


import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { ProjectCheckoutMissingSchema, ProjectCheckoutState } from "@/gen/reliant/v1/filesystem_pb";
import { ProjectInstallState } from "@/gen/reliant/v1/project_pb";
import { listenForGroupEditorRequests, useGroupEditorStore } from "@/components/Layout/scope/groupEditorStore";
import { resetNewChatScopeForTests } from "../../../store/newChatScopeStore";
// The "connect an AI" prompt reads provider statuses; it has its own suite
// (OnboardingFlow/__tests__/ConnectAiPrompt.test.tsx).
vi.mock("../../OnboardingFlow/PendingProviderBanner", () => ({ ConnectAiPrompt: () => null }));

import { NewChatView } from "../NewChatView";

const INSTALLED = ProjectInstallState.INSTALLED;
const FAILED = ProjectInstallState.FAILED;

const group = (id: string, name: string, memberIds: string[], extra: Record<string, unknown> = {}) => ({
  id,
  name,
  orgId: "org",
  createdBy: "me",
  visibility: "private",
  memberIds,
  membership: "explicit",
  tagRule: [],
  canEdit: true,
  ...extra,
});

beforeEach(() => {
  startChat.mockReset();
  selectChat.mockReset();
  toastError.mockReset();
  mocks.createProjectFromRepo.mockReset();
  mocks.openNewChat.mockClear();
  startChat.mockResolvedValue({ id: "chat-new" });
  resetNewChatScopeForTests();
  mocks.shellGroupId = null;
  mocks.workspaceDaemonId = undefined;
  mocks.groupsAvailable = true;
  useGroupEditorStore.setState({ target: null });
  mocks.projects = [
    { id: "p1", name: "reliant", path: "/w/reliant", remote_url: "https://github.com/acme/reliant" },
    { id: "p2", name: "forge", path: "/w/forge", remote_url: "https://github.com/acme/forge" },
    { id: "p3", name: "control-plane", path: "/w/cp", remote_url: "https://github.com/acme/cp" },
    { id: "p4", name: "landing-page", path: "/w/lp", remote_url: "https://github.com/acme/lp" },
    { id: "p5", name: "notes", path: "/Users/me/notes" },
  ];
  mocks.installs = [
    { project_id: "p1", daemon_id: "d-laptop", install_state: INSTALLED },
    { project_id: "p2", daemon_id: "d-laptop", install_state: INSTALLED },
    { project_id: "p3", daemon_id: "d-laptop", install_state: INSTALLED },
    // Its last clone onto the laptop failed: a repository, so cloned again.
    { project_id: "p4", daemon_id: "d-laptop", install_state: FAILED },
    // A plain folder on another machine: it cannot be put on the laptop.
    { project_id: "p5", daemon_id: "d-gone", install_state: INSTALLED },
  ];
  mocks.groups = [
    group("g-platform", "Platform", ["p2", "p1", "p3"]),
    group("g-web", "Web", ["p4", "p1"]),
    group("g-notes", "Notes", ["p1", "p5"]),
    group("g-mobile", "Mobile", ["p4"], { membership: "tag_rule", tagRule: ["team:mobile"] }),
  ];
});

// StartChat's refusal of a member not checked out on the chat's machine
// (projectcheckout.NotOnError).
const notCheckedOut = (projectId: string, fields: { remoteUrl?: string; availableDaemonIds?: string[] } = {}) =>
  new ConnectError(`project ${projectId} isn't checked out on laptop`, Code.FailedPrecondition, undefined, [
    {
      desc: ProjectCheckoutMissingSchema,
      value: create(ProjectCheckoutMissingSchema, { projectId, daemonId: "d-laptop", state: ProjectCheckoutState.ABSENT, ...fields }),
    },
  ]);

const sent = () => {
  const call = startChat.mock.calls[0];
  return call ? { worktreeId: call[0] as string | undefined, machine: call[6] as { daemonId?: string }, about: call[7] as Record<string, unknown> } : undefined;
};
const send = () => act(async () => fireEvent.click(screen.getByRole("button", { name: "Send" })));
const openPicker = () => act(async () => fireEvent.click(screen.getByTestId("new-chat-scope-chip")));

describe("NewChatView: initial composer focus", () => {
  it("does not take focus back from a project switcher opened while the composer mounts", () => {
    vi.useFakeTimers();
    try {
      render(
        <>
          <input aria-label="Switch scope" />
          <NewChatView tabId="t1" />
        </>,
      );
      const switcher = screen.getByRole("textbox", { name: "Switch scope" });
      switcher.focus();
      act(() => vi.advanceTimersByTime(100));
      expect(switcher).toHaveFocus();
    } finally {
      vi.useRealTimers();
    }
  });

  it("focuses the composer when nothing else has taken focus", () => {
    vi.useFakeTimers();
    try {
      render(<NewChatView tabId="t1" />);
      act(() => vi.advanceTimersByTime(100));
      expect(screen.getByRole("textbox", { name: "Chat message" })).toHaveFocus();
    } finally {
      vi.useRealTimers();
    }
  });
});

describe("NewChatView: what a new chat starts on", () => {
  it("starts on the shell's group, sending project_group_id, no worktree and no attached projects", async () => {
    mocks.shellGroupId = "g-platform";
    render(<NewChatView tabId="t1" showProjectChip />);
    expect(screen.getByTestId("new-chat-scope-chip")).toHaveAttribute("data-scope", "group");
    expect(screen.getByTestId("chat-scope-strip")).toHaveTextContent(
      "Folder chat · works across forge, reliant and control-plane, checked out side by side on laptop",
    );
    expect(screen.getByTestId("composer-placeholder")).toHaveTextContent("Describe a change across Platform…");
    await send();
    expect(startChat).toHaveBeenCalledTimes(1);
    expect(sent()?.about).toEqual({ projectGroupId: "g-platform" });
    expect(sent()?.about).not.toHaveProperty("attachedProjectIds");
    expect(sent()?.worktreeId).toBeUndefined();
    expect(sent()?.machine.daemonId).toBe("d-laptop");
  });

  it("starts on the current project when the shell is on no group", async () => {
    render(<NewChatView tabId="t1" showProjectChip />);
    expect(screen.getByTestId("new-chat-scope-chip")).toHaveAttribute("data-scope", "project");
    expect(screen.getByRole("button", { name: "Chat without a project" })).toBeVisible();
    expect(screen.getByTestId("chat-scope-strip")).toHaveTextContent(
      "Project chat · works in reliant on laptop. Start in a folder to reach more repos.",
    );
    await send();
    expect(sent()?.about).toEqual({});
    expect(sent()?.worktreeId).toBe("w-main");
  });

  it("falls back to the project when the shell's group holds nothing the person can work in", () => {
    mocks.shellGroupId = "g-empty";
    mocks.groups = [...mocks.groups, group("g-empty", "Empty", [])];
    render(<NewChatView tabId="t1" showProjectChip />);
    expect(screen.getByTestId("new-chat-scope-chip")).toHaveAttribute("data-scope", "project");
  });

  it("labels each row by what starting there does to the machine", async () => {
    render(<NewChatView tabId="t1" showProjectChip />);
    await openPicker();
    const picker = screen.getByTestId("new-chat-scope-picker");
    expect(within(picker).getByText("on laptop")).toBeInTheDocument();
    expect(screen.getByTestId("scope-group-label-g-platform")).toHaveTextContent("All checked out");
    expect(screen.getByTestId("scope-group-label-g-web")).toHaveTextContent("landing-page will be cloned");
    expect(screen.getByTestId("scope-group-label-g-notes")).toHaveTextContent("notes is a folder elsewhere");
    expect(screen.getByTestId("scope-group-g-notes")).toBeDisabled();
    expect(within(screen.getByTestId("scope-group-g-mobile")).getByText("team:mobile")).toBeInTheDocument();
    expect(screen.getByTestId("scope-project-label-p2")).toHaveTextContent("Checked out");
    expect(screen.getByTestId("scope-project-label-p4")).toHaveTextContent("Will be cloned");
    expect(screen.getByTestId("scope-project-label-p5")).toHaveTextContent("Folder elsewhere");
    expect(screen.getByTestId("scope-project-p5")).toBeDisabled();
  });

  it("starts on a group picked in the chip, cloning its missing members onto the machine first", async () => {
    // A workspace left over from the project must not lock a group to its machine.
    mocks.workspaceDaemonId = "d-old-branch";
    mocks.createProjectFromRepo.mockImplementation(async () => {
      mocks.installs = mocks.installs.map((row) => (row.project_id === "p4" ? { ...row, install_state: INSTALLED } : row));
      return { queued: true };
    });
    render(<NewChatView tabId="t1" showProjectChip />);
    await openPicker();
    await act(async () => fireEvent.click(screen.getByTestId("scope-group-g-web")));
    expect(screen.getByTestId("new-chat-scope-chip")).toHaveAttribute("data-scope", "group");
    expect(screen.getByTestId("chat-scope-strip")).toHaveTextContent("landing-page is cloned there first");
    await send();
    expect(mocks.createProjectFromRepo).toHaveBeenCalledWith(
      expect.objectContaining({ cloneUrl: "https://github.com/acme/lp", daemonId: "d-laptop", name: "landing-page" }),
    );
    expect(sent()?.about).toEqual({ projectGroupId: "g-web" });
    expect(sent()?.machine.daemonId).toBe("d-laptop");
    expect(sent()?.worktreeId).toBeUndefined();
    // The group went with that chat: the next one starts from the shell's scope.
    expect(screen.getByTestId("new-chat-scope-chip")).toHaveAttribute("data-scope", "project");
  });

  it("clones a member with no checkout recorded anywhere before the start", async () => {
    mocks.installs = mocks.installs.filter((row) => row.project_id !== "p3");
    mocks.createProjectFromRepo.mockImplementation(async () => {
      mocks.installs = [...mocks.installs, { project_id: "p3", daemon_id: "d-laptop", install_state: INSTALLED }];
      return { queued: true };
    });
    mocks.shellGroupId = "g-platform";
    render(<NewChatView tabId="t1" showProjectChip />);
    expect(screen.getByTestId("chat-scope-strip")).toHaveTextContent("control-plane is cloned there first");
    await send();
    expect(mocks.createProjectFromRepo).toHaveBeenCalledWith(
      expect.objectContaining({ cloneUrl: "https://github.com/acme/cp", daemonId: "d-laptop", name: "control-plane" }),
    );
    expect(startChat).toHaveBeenCalledTimes(1);
    expect(toastError).not.toHaveBeenCalled();
  });

  it("sets up a member the server found missing (the picker's record was stale), then starts again", async () => {
    // The picker read control-plane as checked out on the laptop; it is not.
    startChat.mockRejectedValueOnce(notCheckedOut("p3", { remoteUrl: "https://github.com/acme/cp" }));
    mocks.createProjectFromRepo.mockResolvedValue({ queued: true });
    mocks.shellGroupId = "g-platform";
    render(<NewChatView tabId="t1" showProjectChip />);
    await send();
    expect(mocks.createProjectFromRepo).toHaveBeenCalledTimes(1);
    expect(mocks.createProjectFromRepo).toHaveBeenCalledWith(
      expect.objectContaining({ cloneUrl: "https://github.com/acme/cp", daemonId: "d-laptop", name: "control-plane" }),
    );
    expect(startChat).toHaveBeenCalledTimes(2);
    expect(startChat.mock.calls[1][7]).toEqual({ projectGroupId: "g-platform" });
    expect(toastError).not.toHaveBeenCalled();
    expect(selectChat).toHaveBeenCalledWith({ id: "chat-new" });
  });

  it("sets a missing member up once: a second refusal hands the message back", async () => {
    startChat.mockRejectedValue(notCheckedOut("p3", { remoteUrl: "https://github.com/acme/cp" }));
    mocks.createProjectFromRepo.mockResolvedValue({ queued: true });
    mocks.shellGroupId = "g-platform";
    render(<NewChatView tabId="t1" showProjectChip />);
    await send();
    expect(mocks.createProjectFromRepo).toHaveBeenCalledTimes(1);
    expect(startChat).toHaveBeenCalledTimes(2);
    expect(toastError).toHaveBeenCalledWith("Couldn't start the chat", expect.objectContaining({
      description: expect.stringContaining("control-plane isn't set up on laptop yet."),
    }));
    expect(screen.getByTestId("composer-prefill")).toHaveTextContent("refactor the parser");
  });

  it("explains a member that cannot be cloned, offering the machine that has it", async () => {
    // The picker read notes as checked out on the laptop; it is a plain folder on old-branch.
    mocks.installs = [...mocks.installs, { project_id: "p5", daemon_id: "d-laptop", install_state: INSTALLED }];
    startChat.mockRejectedValue(notCheckedOut("p5", { availableDaemonIds: ["d-old-branch"] }));
    mocks.shellGroupId = "g-notes";
    render(<NewChatView tabId="t1" showProjectChip />);
    await send();
    expect(mocks.createProjectFromRepo).not.toHaveBeenCalled();
    expect(startChat).toHaveBeenCalledTimes(1);
    const [, options] = toastError.mock.calls[0] as [string, { description: string; action?: { label: string } }];
    expect(options.description).toContain(
      "notes is a folder on old-branch with no repository to clone, so it can't be put on laptop. Start the chat on old-branch or take notes out of the folder you picked.",
    );
    expect(options.action?.label).toBe("Switch to old-branch");
    expect(screen.getByTestId("composer-prefill")).toHaveTextContent("refactor the parser");
  });

  it("refuses more than 11 owned members before cloning and explains the picker limit", async () => {
    mocks.projects = Array.from({ length: 12 }, (_, i) => ({
      id: `large-${i}`, name: `project-${i}`, path: `/w/${i}`, remote_url: `https://github.com/acme/repo-${i}`,
    }));
    mocks.groups = [group("g-large", "Large", mocks.projects.map((p) => p.id))];
    mocks.shellGroupId = "g-large";
    render(<NewChatView tabId="t1" showProjectChip />);
    await openPicker();
    expect(screen.getByTestId("scope-group-g-large")).toBeDisabled();
    expect(screen.getByTestId("scope-group-label-g-large")).toHaveTextContent("At most 11 projects per chat");
    await send();
    expect(mocks.createProjectFromRepo).not.toHaveBeenCalled();
    expect(startChat).not.toHaveBeenCalled();
  });

  it("hands the message back when a member's clone fails", async () => {
    mocks.createProjectFromRepo.mockResolvedValue({ queued: true });
    mocks.shellGroupId = "g-web";
    render(<NewChatView tabId="t1" showProjectChip />);
    await send();
    expect(startChat).not.toHaveBeenCalled();
    expect(toastError).toHaveBeenCalledWith("Couldn't start the chat", expect.objectContaining({
      description: expect.stringContaining("Couldn't clone landing-page onto laptop"),
    }));
    expect(screen.getByTestId("composer-prefill")).toHaveTextContent("refactor the parser");
  });

  it("opens a project picked in the chip", async () => {
    mocks.shellGroupId = "g-platform";
    render(<NewChatView tabId="t1" showProjectChip />);
    await openPicker();
    await act(async () => fireEvent.click(screen.getByTestId("scope-project-p2")));
    expect(mocks.openNewChat).toHaveBeenCalledWith({ projectId: "p2" });
    expect(mocks.createProjectFromRepo).not.toHaveBeenCalled();
  });

  it("clones a project that will be cloned onto the machine, then opens it there", async () => {
    mocks.createProjectFromRepo.mockResolvedValue({ queued: true });
    render(<NewChatView tabId="t1" showProjectChip />);
    await openPicker();
    await act(async () => fireEvent.click(screen.getByTestId("scope-project-p4")));
    expect(mocks.createProjectFromRepo).toHaveBeenCalledWith(expect.objectContaining({ daemonId: "d-laptop", name: "landing-page" }));
    expect(mocks.openNewChat).toHaveBeenCalledWith({ projectId: "p4", daemonId: "d-laptop" });
  });

  it("+ New folder opens the shell's folder editor, and the chat starts on the folder it creates", async () => {
    // The nav's editor, listening as it does when mounted (Layout/scope/GroupEditor.tsx).
    const unlisten = listenForGroupEditorRequests();
    try {
      const view = render(<NewChatView tabId="t1" showProjectChip />);
      await openPicker();
      await act(async () => fireEvent.click(screen.getByTestId("scope-new-group")));
      const target = useGroupEditorStore.getState().target;
      expect(target?.mode).toBe("new");
      // Saved: the group is in the list the editor's create refreshed, and the editor hands back its id.
      mocks.groups = [...mocks.groups, group("g-new", "Payments", ["p1", "p2"])];
      view.rerender(<NewChatView tabId="t1" showProjectChip />);
      await act(async () => (target?.mode === "new" ? target.onCreated?.("g-new") : undefined));
      expect(screen.getByTestId("new-chat-scope-chip")).toHaveAttribute("data-scope", "group");
      expect(screen.getByTestId("composer-placeholder")).toHaveTextContent("Describe a change across Payments…");
      await send();
      expect(sent()?.about).toEqual({ projectGroupId: "g-new" });
    } finally {
      unlisten();
    }
  });

  it("offers no + New folder on a server without folders", async () => {
    mocks.groupsAvailable = false;
    mocks.groups = [];
    render(<NewChatView tabId="t1" showProjectChip />);
    await openPicker();
    expect(screen.queryByTestId("scope-new-group")).toBeNull();
  });

  it("sends no group from a host without the scope chip", async () => {
    mocks.shellGroupId = "g-platform";
    render(<NewChatView tabId="t1" />);
    expect(screen.queryByTestId("new-chat-scope-chip")).toBeNull();
    expect(screen.queryByTestId("chat-scope-strip")).toBeNull();
    await send();
    expect(sent()?.about).toEqual({});
    expect(sent()?.worktreeId).toBe("w-main");
  });
});
