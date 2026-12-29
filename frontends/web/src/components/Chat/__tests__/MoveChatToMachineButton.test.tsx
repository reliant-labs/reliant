// Copyright (c) 2025 Reliant Labs
/**
 * "Move this chat to <machine>" (prod 2026-12-10): a laptop registered again
 * as a new machine, its chats stayed pinned to the old identity, and the
 * terminal's only button, Try again, repeated the same failure. The button
 * moves the chat (SetChatDaemon via chatStore.connectChatToMachine) to the
 * user's connected machine with the project, then retries; the terminal keeps
 * Try again beside it.
 */

import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { DaemonStatus } from "@/gen/reliant/v1/daemon_registry_pb";
import { ProjectInstallState } from "@/gen/reliant/v1/project_pb";
import { DaemonWaitState } from "../../DaemonWaitState";
import type { DaemonWaitState as WaitState } from "@/lib/daemon-wait";

type Machine = { daemonId: string; hostname: string; name?: string; status: DaemonStatus; daemonType?: string };
type Install = { project_id: string; daemon_id: string; install_state: ProjectInstallState };

type Workspace = { id: string; is_main: boolean; daemon_id?: string };

const state = vi.hoisted(() => ({
  daemons: [] as Machine[],
  installs: [] as Install[],
  workspaces: [] as Workspace[],
}));
const store = vi.hoisted(() => ({ connectChatToMachine: vi.fn(async () => ({})) }));

vi.mock("@/hooks/useOnboardingQueries", () => ({
  useDaemonList: () => ({ data: state.daemons }),
}));
vi.mock("@/hooks/project-queries", () => ({
  useProjectDaemonInstalls: () => ({ data: state.installs }),
}));
vi.mock("@/hooks/worktree-queries", () => ({
  useWorktreeById: (id: string | undefined) => state.workspaces.find((w) => w.id === id),
}));
vi.mock("@/store/chatStore", () => ({
  useChatStore: Object.assign(vi.fn(), { getState: () => store }),
}));
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));
vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => vi.fn(),
  Link: ({ to, children }: { to: string; children: React.ReactNode }) => <a href={to}>{children}</a>,
}));
vi.mock("@/hooks/useDaemonWaitSpeaker", () => ({
  useDaemonWaitSpeaker: ({ onRetry }: { onRetry?: () => void }) => ({ speaks: true, ref: () => {}, retry: onRetry }),
}));

const { toast } = await import("sonner");
const { MoveChatToMachineButton } = await import("../MoveChatToMachineButton");

const OLD = { daemonId: "46e3682b", hostname: "seans-mbp-2.lan", status: DaemonStatus.DISCONNECTED, daemonType: "self_hosted" };
const NEW = { daemonId: "22301fee", hostname: "Seans-MacBook-Pro-2.local", status: DaemonStatus.ACTIVE, daemonType: "self_hosted" };
const installed = (daemonId: string): Install => ({
  project_id: "proj-blank",
  daemon_id: daemonId,
  install_state: ProjectInstallState.INSTALLED,
});

const disconnected: WaitState = {
  tone: "failed",
  title: "Your machine disconnected",
  detail: null,
  reason: null,
  shouldRetry: true,
  showRetry: true,
  showManage: true,
};

beforeEach(() => {
  store.connectChatToMachine.mockClear();
  vi.mocked(toast.success).mockClear();
  state.daemons = [OLD, NEW];
  state.installs = [installed(OLD.daemonId), installed(NEW.daemonId)];
  state.workspaces = [
    { id: "main-worktree", is_main: true },
    { id: "branch-worktree", is_main: false, daemon_id: OLD.daemonId },
  ];
});

function renderOverlay(onRetry = vi.fn()) {
  render(
    <DaemonWaitState
      state={disconnected}
      variant="overlay"
      onRetry={onRetry}
      extraAction={
        <MoveChatToMachineButton chatId="chat-1" projectId="proj-blank" fromDaemonId={OLD.daemonId} onMoved={onRetry} />
      }
    />,
  );
  return onRetry;
}

describe("MoveChatToMachineButton in the terminal's waiting overlay", () => {
  it("offers the connected machine with the project beside Try again, moves the chat and retries", async () => {
    const onRetry = renderOverlay();

    expect(screen.getByRole("button", { name: /Try again/ })).toBeTruthy();
    const move = screen.getByRole("button", { name: "Move this chat to Seans-MacBook-Pro-2.local" });
    fireEvent.click(move);

    await waitFor(() => expect(store.connectChatToMachine).toHaveBeenCalledWith("chat-1", NEW.daemonId));
    await waitFor(() => expect(onRetry).toHaveBeenCalledTimes(1));
  });

  it("offers the move for a chat on the project's main checkout (prod 2026-12-16)", () => {
    // A main-checkout chat carries the main worktree's id; the terminal passes
    // it too. Refusing every worktree id hid the button from exactly the chat
    // it was built for.
    render(<MoveChatToMachineButton chatId="chat-1" projectId="proj-blank" worktreeId="main-worktree" fromDaemonId={OLD.daemonId} />);
    expect(screen.getByRole("button", { name: "Move this chat to Seans-MacBook-Pro-2.local" })).toBeTruthy();
  });

  it("offers nothing until the chat's workspace is read", () => {
    render(<MoveChatToMachineButton chatId="chat-1" projectId="proj-blank" worktreeId="unread-worktree" fromDaemonId={OLD.daemonId} />);
    expect(screen.queryByTestId("move-chat-to-machine")).toBeNull();
  });

  it("offers no move for a branch workspace even when another machine has the project", () => {
    render(<MoveChatToMachineButton chatId="chat-1" projectId="proj-blank" worktreeId="branch-worktree" fromDaemonId={OLD.daemonId} />);
    expect(screen.queryByTestId("move-chat-to-machine")).toBeNull();
    expect(store.connectChatToMachine).not.toHaveBeenCalled();
  });

  it("offers nothing when the other machine does not have the project", () => {
    state.installs = [installed(OLD.daemonId)];
    renderOverlay();
    expect(screen.queryByTestId("move-chat-to-machine")).toBeNull();
    expect(screen.getByRole("button", { name: /Try again/ })).toBeTruthy();
  });

  it("offers nothing when no other machine is connected", () => {
    state.daemons = [OLD, { ...NEW, status: DaemonStatus.DISCONNECTED }];
    renderOverlay();
    expect(screen.queryByTestId("move-chat-to-machine")).toBeNull();
  });

  it("offers nothing while the chat's own machine is only asleep: a send wakes it", () => {
    state.daemons = [{ ...OLD, status: DaemonStatus.SUSPENDED }, NEW];
    renderOverlay();
    expect(screen.queryByTestId("move-chat-to-machine")).toBeNull();
  });

  it("keeps the chat where it is when the move fails", async () => {
    store.connectChatToMachine.mockRejectedValueOnce(new Error("permission denied"));
    const onRetry = renderOverlay();
    fireEvent.click(screen.getByTestId("move-chat-to-machine"));
    await waitFor(() => expect(store.connectChatToMachine).toHaveBeenCalled());
    await waitFor(() => expect(screen.getByTestId("move-chat-to-machine").hasAttribute("disabled")).toBe(false));
    expect(onRetry).not.toHaveBeenCalled();
  });
});

// REL-49: a chat started on a laptop, opened on another connected computer.
// With no move to offer, the composer said nothing about why.
describe("MoveChatToMachineButton in the composer", () => {
  const renderLink = (props: Partial<React.ComponentProps<typeof MoveChatToMachineButton>> = {}) =>
    render(<MoveChatToMachineButton chatId="chat-1" projectId="proj-blank" fromDaemonId={OLD.daemonId} variant="link" {...props} />);

  it("says the connected machine lacks the project, and links to where it is added", () => {
    state.installs = [installed(OLD.daemonId)];
    renderLink();
    expect(screen.getByTestId("move-chat-blocked")).toHaveTextContent(
      "Seans-MacBook-Pro-2.local is connected but doesn't have this project. Add it",
    );
    expect(screen.getByRole("link", { name: "Add it" })).toHaveAttribute("href", expect.stringContaining("/projects/proj-blank/settings"));
    expect(screen.queryByTestId("move-chat-to-machine")).toBeNull();
  });

  it("names none of several connected machines without the project", () => {
    state.installs = [installed(OLD.daemonId)];
    state.daemons = [OLD, NEW, { ...NEW, daemonId: "third", hostname: "box" }];
    renderLink();
    expect(screen.getByTestId("move-chat-blocked")).toHaveTextContent("None of your connected machines has this project.");
  });

  it("says a branch workspace is only on its own machine, with nothing to add", () => {
    renderLink({ worktreeId: "branch-worktree" });
    expect(screen.getByTestId("move-chat-blocked")).toHaveTextContent(
      "This chat can't move: its workspace is only on seans-mbp-2.lan.",
    );
    expect(screen.queryByRole("link")).toBeNull();
  });

  it("says nothing when no other machine is connected, or the installs are unknown", () => {
    state.daemons = [OLD, { ...NEW, status: DaemonStatus.SUSPENDED }];
    const { container, unmount } = renderLink();
    expect(container).toBeEmptyDOMElement();
    unmount();
    state.daemons = [OLD, NEW];
    state.installs = [];
    expect(renderLink().container).toBeEmptyDOMElement();
  });

  it.each([
    [undefined, "Its terminal, files and next turn run there."],
    ["held", "Your waiting message should run there within a few minutes."],
    ["queued", "Send any message to continue there: the queued one still waits for the old machine."],
  ] as const)("never moves by itself, and then says what becomes of a %s message", async (waitingMessage, description) => {
    renderLink({ waitingMessage });
    expect(store.connectChatToMachine).not.toHaveBeenCalled();
    fireEvent.click(screen.getByTestId("move-chat-to-machine"));
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith("Moved this chat to Seans-MacBook-Pro-2.local", { description }));
  });
});
