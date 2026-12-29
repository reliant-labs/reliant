/**
 * Where a new chat runs (research/NO_MACHINE_CHATS.md §2.1).
 *
 *   - The default is always the user's machine when they have one, whatever
 *     its state: an asleep one (sending wakes it) and a starting one (the
 *     composer waits for it) included.
 *   - It falls back to No machine only when they have none at all.
 *   - No machine is also an explicit choice in the picker, and the way out of
 *     the "waiting for your machine" state.
 *
 * A chat with no machine starts with no_machine and no daemon, in the main
 * workspace, and its composer is usable without a connected machine.
 */
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

const daemonState = vi.hoisted(() => ({
  current: {
    activeDaemon: undefined,
    daemons: [],
    loading: false,
  } as {
    activeDaemon: { daemonId: string; hostname: string; status: number } | undefined;
    daemons: Array<{ daemonId: string; hostname: string; status: number }>;
    loading: boolean;
    /** Set to pin the answer; otherwise it follows `loading`. */
    answered?: boolean;
  },
}));
// The server's answer to where a new chat would run (hooks/useNewChatMachine).
const preview = vi.hoisted(() => ({ current: undefined as import("@/lib/chatMachine").NewChatMachinePreview | undefined }));
const startChat = vi.hoisted(() => vi.fn(async () => ({ id: "chat-new" })));
// The app's current workspace (switching context moves it, as the real store
// does) and the machine holding the "feature" checkout (undefined: none recorded).
const workspace = vi.hoisted(() => {
  const state = {
    currentId: "w-feature",
    machine: undefined as string | undefined,
    rows: () => [
      { id: "w-main", branch: "main", name: "main", is_main: true },
      { id: "w-feature", branch: "feature", name: "feature", daemon_id: state.machine },
    ],
    switchTo: async (_projectId: string, worktree: { id: string }) => {
      state.currentId = worktree.id;
    },
  };
  return state;
});

function storeMock(state: () => any) {
  return Object.assign((selector?: any) => (selector ? selector(state()) : state()), {
    getState: () => state(),
    setState: vi.fn(),
    subscribe: vi.fn(() => () => undefined),
  });
}

// Where the project is installed decides which machine a new chat names
// (lib/chatMachine defaultMachineDaemon); these suites are not about that.
// "Make default" in the machine picker writes through the query client;
// these tests render no provider and never click it.
vi.mock("@/hooks/useNewChatMachine", () => ({ useNewChatMachine: () => preview.current }));
vi.mock("@/hooks/useMakeDefaultMachine", () => ({
  useMakeDefaultMachine: () => ({ makeDefault: vi.fn(), isPending: false }),
}));
vi.mock("@/hooks/project-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/project-queries")>()),
  useProjectDaemonInstalls: () => ({ data: [], isLoading: false }),
}));
vi.mock("../../../hooks/chat-queries", () => ({
  useChatList: () => ({ data: [], isSuccess: true }),
}));
vi.mock("../../../store/chatStore", () => ({
  useChatStore: storeMock(() => ({ hasLoaded: true, chats: new Map(), startChat, selectChat: vi.fn() })),
}));
vi.mock("../../../store/worktreeStore", () => ({
  useWorktreeStore: storeMock(() => ({
    currentWorktree: { id: "w-feature", branch: "feature", name: "feature" },
    worktrees: [
      { id: "w-main", branch: "main", name: "main", is_main: true },
      { id: "w-feature", branch: "feature", name: "feature" },
    ],
    switchWorktreeContext: workspace.switchTo,
    loadWorktrees: vi.fn(),
  })),
}));
// Workspace rows are read through hooks/worktree-queries; answer them from the
// same fixture.
vi.mock("../../../hooks/worktree-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../../hooks/worktree-queries")>()),
  ...(await import("../../../test/worktreeQueriesMock")).worktreeQueriesMock(() => ({
    currentWorktree: workspace.rows().find((w) => w.id === workspace.currentId),
    worktrees: workspace.rows(),
    switchWorktreeContext: workspace.switchTo,
    loadWorktrees: vi.fn(),
  })),
}));
vi.mock("../../../store/projectStore", () => ({
  useProjectStore: storeMock(() => ({ currentProject: { id: "p1", name: "proj", default_branch: "main" } })),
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
  useDaemonStatus: () => ({
    ...daemonState.current,
    answered: daemonState.current.answered ?? !daemonState.current.loading,
    refresh: vi.fn(),
  }),
}));
vi.mock("@/hooks/useDaemonWait", () => ({
  useDaemonWait: ({ waiting }: { waiting: boolean }) => ({
    state: waiting ? { tone: "waiting", title: "Waiting for your machine" } : null,
    retryNow: vi.fn(),
  }),
}));
vi.mock("@/hooks/useBundledDaemonPending", () => ({ useBundledDaemonPending: () => false }));
vi.mock("@/services/controlPlane/capabilities", () => ({ capabilities: { cloudDaemons: true } }));
// The composer is a Send button reporting whether it is enabled.
vi.mock("../ChatInput", () => ({
  ChatInput: ({ onSend, disabled }: { onSend: (c: string) => Promise<void>; disabled?: boolean }) => (
    <button type="button" disabled={disabled} onClick={() => void onSend("hello")}>
      Send
    </button>
  ),
}));
vi.mock("../ResumeDaemonPill", () => ({ ResumeDaemonPill: () => null }));
vi.mock("../OomKillBanner", () => ({ OomKillBanner: () => null }));
vi.mock("../DiskPressureBanner", () => ({ DiskPressureBanner: ({ daemonId }: { daemonId?: string }) => <i data-testid="disk-banner-of">{daemonId}</i> }));
vi.mock("../MachineHealthBanner", () => ({ MachineHealthBanner: ({ daemonId }: { daemonId?: string }) => <i data-testid="health-banner-of">{daemonId}</i> }));
vi.mock("../../DaemonWaitState", () => ({
  DaemonWaitState: ({ state }: { state: { title: string } }) => <div role="status">{state.title}</div>,
}));
vi.mock("../../Machines/AddMachineSheet", () => ({ AddMachineSheet: () => null }));
vi.mock("../../Worktrees/CreateWorktreeModal", () => ({ CreateWorktreeModal: () => null }));
vi.mock("../../Worktrees/DiscoverWorktreesModal", () => ({ DiscoverWorktreesModal: () => null }));
vi.mock("../../forge-ui/tooltip", () => ({ default: ({ children }: any) => <>{children}</> }));
vi.mock("../../icons/ReliantIcon", () => ({ ReliantIcon: () => null }));
vi.mock("@/lib/analytics", () => ({ trackEvent: vi.fn() }));
vi.mock("../../../lib/analytics", () => ({ trackEvent: vi.fn() }));
vi.mock("../../../lib/logger", () => ({ logger: { info: vi.fn(), warn: vi.fn(), error: vi.fn() } }));
vi.mock("sonner", () => ({ toast: { error: vi.fn(), success: vi.fn() } }));

// The "connect an AI" prompt reads provider statuses; it has its own suite
// (OnboardingFlow/__tests__/ConnectAiPrompt.test.tsx).
vi.mock("../../OnboardingFlow/PendingProviderBanner", () => ({ ConnectAiPrompt: () => null }));

import { NewChatView } from "../NewChatView";
import { useNewChatMachineStore } from "../../../store/newChatMachineStore";

// DaemonStatus: ACTIVE = 1, PENDING = 4, SUSPENDED = 5.
const laptop = { daemonId: "d-laptop", hostname: "laptop", status: 1 };

beforeEach(() => {
  startChat.mockClear();
  workspace.currentId = "w-feature";
  workspace.machine = undefined;
  preview.current = undefined;
  daemonState.current = { activeDaemon: laptop, daemons: [laptop], loading: false };
});

const machineArg = () => (startChat.mock.calls[0] as unknown[])[6];

describe("NewChatView: where the chat runs", () => {
  it("runs on the user's machine by default, as before", async () => {
    render(<NewChatView tabId="t1" />);
    expect(screen.getByTestId("machine-picker")).toHaveTextContent("laptop");
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(startChat).toHaveBeenCalled());
    expect(machineArg()).toEqual({ daemonId: undefined, noMachine: undefined });
    expect(screen.queryByTestId("new-chat-no-machine-hint")).toBeNull();
  });

  // Prod, 2026-10-09: the user's only machine was restarting under a release
  // (PENDING). The view defaulted to No machine, the chat was created with
  // no_machine, and it said "No sandbox" for good while the Files tab and the
  // terminal worked again 20 s later. A machine that is starting is waited
  // for, never treated as absent.
  it("waits for a machine that is starting: it is not No machine", () => {
    const starting = { daemonId: "d-cloud", hostname: "cloud", status: 4 };
    daemonState.current = { activeDaemon: undefined, daemons: [starting], loading: false };
    render(<NewChatView tabId="t1" />);

    expect(screen.getByTestId("machine-picker")).not.toHaveTextContent("No sandbox");
    expect(screen.queryByTestId("new-chat-no-machine-hint")).toBeNull();
    expect(screen.getByRole("status")).toHaveTextContent("Waiting for your machine");
  });

  it("falls back to No machine when the user has no machine at all, and can send without one", async () => {
    daemonState.current = { activeDaemon: undefined, daemons: [], loading: false };
    render(<NewChatView tabId="t1" />);

    expect(screen.getByTestId("machine-picker")).toHaveTextContent("No sandbox");
    expect(screen.getByTestId("new-chat-no-machine-hint")).toHaveTextContent("not the files in this project");
    // A workspace is a checkout on a machine; there is none to pick.
    expect(screen.queryByText("New workspace")).toBeNull();

    const send = screen.getByRole("button", { name: "Send" });
    expect(send).toBeEnabled();
    fireEvent.click(send);
    await waitFor(() => expect(startChat).toHaveBeenCalled());
    expect((startChat.mock.calls[0] as unknown[])[0]).toBe("w-main");
    expect(machineArg()).toEqual({ daemonId: undefined, noMachine: true });
  });

  // Prod 2026-10-11: a tab waking from sleep had every RPC time out,
  // ListDaemons among them. A first read that failed is not an empty list:
  // nothing is known, and No machine (one-way) must not become the default.
  it("does not default to No machine when the first daemon-list read failed", () => {
    daemonState.current = { activeDaemon: undefined, daemons: [], loading: false, answered: false };
    render(<NewChatView tabId="t1" />);

    expect(screen.getByTestId("machine-picker")).not.toHaveTextContent("No sandbox");
    expect(screen.queryByTestId("new-chat-no-machine-hint")).toBeNull();
  });

  it("keeps an asleep machine as the default: the send wakes it", () => {
    const asleep = { ...laptop, status: 5 };
    daemonState.current = { activeDaemon: undefined, daemons: [asleep], loading: false };
    render(<NewChatView tabId="t1" />);
    expect(screen.getByTestId("machine-picker")).not.toHaveTextContent("No sandbox");
    expect(screen.getByRole("status")).toHaveTextContent("Waiting for your machine");
  });

  it("offers Continue without machine while waiting for one", async () => {
    const asleep = { ...laptop, status: 5 };
    daemonState.current = { activeDaemon: undefined, daemons: [asleep], loading: false };
    render(<NewChatView tabId="t1" />);
    expect(screen.getByRole("button", { name: "Send" })).toBeDisabled();

    fireEvent.click(screen.getByTestId("new-chat-continue-without-machine"));
    expect(screen.getByTestId("machine-picker")).toHaveTextContent("No sandbox");
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(startChat).toHaveBeenCalled());
    expect(machineArg()).toEqual({ daemonId: undefined, noMachine: true });
  });

  it("lets the user pick No machine, or a specific machine, explicitly", async () => {
    render(<NewChatView tabId="t1" />);
    fireEvent.click(screen.getByTestId("machine-picker"));
    fireEvent.click(screen.getByRole("option", { name: /No sandbox/ }));
    expect(screen.getByTestId("machine-picker")).toHaveTextContent("No sandbox");

    fireEvent.click(screen.getByTestId("machine-picker"));
    fireEvent.click(screen.getByRole("option", { name: /laptop/ }));
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(startChat).toHaveBeenCalled());
    expect(machineArg()).toEqual({ daemonId: "d-laptop", noMachine: undefined });
  });

  // Add project on gpu-box attached the folder to a project the default
  // (laptop) already has: the new chat it opens runs on gpu-box, the machine
  // the user picked, not the default.
  it("runs on the machine the screen that opened it named, once", async () => {
    const gpu = { daemonId: "d-gpu", hostname: "gpu-box", status: 1 };
    daemonState.current = { activeDaemon: laptop, daemons: [laptop, gpu], loading: false };
    useNewChatMachineStore.getState().offer({ projectId: "p1", daemonId: "d-gpu" });
    render(<NewChatView tabId="t1" />);
    await waitFor(() => expect(screen.getByTestId("machine-picker")).toHaveTextContent("gpu-box"));
    expect(useNewChatMachineStore.getState().pending).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(startChat).toHaveBeenCalled());
    expect(machineArg()).toEqual({ daemonId: "d-gpu", noMachine: undefined });
  });

  it("warns about the machine the chat will run on, not another one, and about none with No machine (REL-49)", () => {
    const gpu = { daemonId: "d-gpu", hostname: "gpu-box", status: 1 };
    daemonState.current = { activeDaemon: laptop, daemons: [laptop, gpu], loading: false };
    render(<NewChatView tabId="t1" />);
    fireEvent.click(screen.getByTestId("machine-picker"));
    fireEvent.click(screen.getByRole("option", { name: /gpu-box/ }));
    expect(screen.getByTestId("disk-banner-of")).toHaveTextContent("d-gpu");
    expect(screen.getByTestId("health-banner-of")).toHaveTextContent("d-gpu");

    fireEvent.click(screen.getByTestId("machine-picker"));
    fireEvent.click(screen.getByRole("option", { name: /No sandbox/ }));
    expect(screen.queryByTestId("disk-banner-of")).toBeNull();
    expect(screen.queryByTestId("health-banner-of")).toBeNull();
  });

  it("ignores a machine named for another project", () => {
    const gpu = { daemonId: "d-gpu", hostname: "gpu-box", status: 1 };
    daemonState.current = { activeDaemon: laptop, daemons: [laptop, gpu], loading: false };
    useNewChatMachineStore.getState().offer({ projectId: "p-other", daemonId: "d-gpu" });
    render(<NewChatView tabId="t1" />);
    expect(screen.getByTestId("machine-picker")).toHaveTextContent("laptop");
    useNewChatMachineStore.setState({ pending: null });
  });

  describe("Automatic: the least busy machine", () => {
    const gpu = { daemonId: "d-gpu", hostname: "gpu-box", status: 1 };
    const send = async () => {
      fireEvent.click(screen.getByRole("button", { name: "Send" }));
      await waitFor(() => expect(startChat).toHaveBeenCalled());
    };

    beforeEach(() => {
      daemonState.current = { activeDaemon: laptop, daemons: [laptop, gpu], loading: false };
      preview.current = { daemonId: "d-gpu", automatic: true, leastBusyDaemonId: "d-gpu", machineCount: 2 };
    });

    it("is preselected for a user with no default machine, and leaves the choice to the server", async () => {
      render(<NewChatView tabId="t1" />);
      expect(screen.getByTestId("machine-picker")).toHaveAccessibleName("Runs on: Automatic · gpu-box");
      await send();
      expect(machineArg()).toEqual({});
    });

    it("is not preselected over the user's default, and passes over it once picked", async () => {
      preview.current = { daemonId: "d-laptop", automatic: false, leastBusyDaemonId: "d-gpu", machineCount: 2 };
      render(<NewChatView tabId="t1" />);
      expect(screen.getByTestId("machine-picker")).toHaveAccessibleName("Runs on: laptop");
      fireEvent.click(screen.getByTestId("machine-picker"));
      fireEvent.click(screen.getByTestId("machine-option-automatic"));
      expect(screen.getByTestId("machine-picker")).toHaveAccessibleName("Runs on: Automatic · gpu-box");
      await send();
      expect(machineArg()).toEqual({ leastBusy: true });
    });

    it("yields to a machine the user picks", async () => {
      render(<NewChatView tabId="t1" />);
      fireEvent.click(screen.getByTestId("machine-picker"));
      fireEvent.click(screen.getByTestId("machine-option-d-laptop"));
      await send();
      expect(machineArg()).toEqual({ daemonId: "d-laptop" });
    });
  });

  // The owner's report: with two machines, the page let a chat start in a
  // workspace on one machine while running on the other, whose disk does not
  // have it. Selecting a workspace selects its machine.
  describe("a workspace that lives on one machine", () => {
    const gpu = { daemonId: "d-gpu", hostname: "gpu-box", status: 1 };

    beforeEach(() => {
      workspace.machine = "d-gpu";
      daemonState.current = { activeDaemon: laptop, daemons: [laptop, gpu], loading: false };
    });

    it("runs on the workspace's machine and says why", async () => {
      render(<NewChatView tabId="t1" />);
      expect(screen.getByTestId("machine-picker")).toHaveTextContent("gpu-box");
      expect(screen.getByTestId("new-chat-workspace-machine-note")).toHaveTextContent(
        "Runs on gpu-box, where this workspace lives.",
      );

      fireEvent.click(screen.getByRole("button", { name: "Send" }));
      await waitFor(() => expect(startChat).toHaveBeenCalled());
      expect((startChat.mock.calls[0] as unknown[])[0]).toBe("w-feature");
      // The server pins the chat to its workspace's machine.
      expect(machineArg()).toEqual({ daemonId: undefined, noMachine: undefined });
    });

    // The open chat is on the gpu-box branch workspace, and Add project's
    // folder on the laptop attached to this project: the named laptop wins,
    // and the branch workspace is left for main, as a pick in the picker does.
    it("leaves a branch workspace on another machine when the opening screen names a machine", async () => {
      useNewChatMachineStore.getState().offer({ projectId: "p1", daemonId: "d-laptop" });
      render(<NewChatView tabId="t1" />);
      await waitFor(() => expect(screen.getByTestId("machine-picker")).toHaveTextContent("laptop"));
      fireEvent.click(screen.getByRole("button", { name: "Send" }));
      await waitFor(() => expect(startChat).toHaveBeenCalled());
      expect((startChat.mock.calls[0] as unknown[])[0]).toBe("w-main");
      expect(machineArg()).toEqual({ daemonId: "d-laptop", noMachine: undefined });
    });

    it("moves to the main workspace, and offers only that machine's workspaces, when another machine is chosen", async () => {
      render(<NewChatView tabId="t1" />);
      fireEvent.click(screen.getByTestId("machine-picker"));
      fireEvent.click(screen.getByRole("option", { name: /laptop/ }));
      await waitFor(() => expect(screen.getByTestId("machine-picker")).toHaveTextContent("laptop"));
      expect(screen.queryByTestId("new-chat-workspace-machine-note")).toBeNull();

      // The gpu-box workspace is not offered on the laptop.
      fireEvent.click(screen.getByRole("button", { name: /^main$/ }));
      expect(screen.getByText("No other workspaces on laptop")).toBeInTheDocument();

      fireEvent.click(screen.getByRole("button", { name: "Send" }));
      await waitFor(() => expect(startChat).toHaveBeenCalled());
      expect((startChat.mock.calls[0] as unknown[])[0]).toBe("w-main");
      expect(machineArg()).toEqual({ daemonId: "d-laptop", noMachine: undefined });
    });
  });
});
