/**
 * What sits where the composer goes, by the reader's access to the chat
 * (control-plane docs/design/chat-collaboration.md §2, §14):
 *
 *   - the owner: the full composer;
 *   - a member at manage or reply: the member's composer, text only (no
 *     attachments, no model, mode, preset, workflow or parameter picker),
 *     with the line saying whose agent the message reaches;
 *   - a member at view, an org-wide viewer, a server that names no level and
 *     a level this app does not know: the read-only notice;
 *   - a member whose access changes mid-chat: the view follows the re-read
 *     chat, without a reload.
 *
 * And nobody but the owner is asked for the owner's queued mailbox; a member
 * who can send has their own unread messages read instead.
 */

import { act, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ChatAccessLevel, ChatActivity } from "../../../gen/reliant/v1/chat_pb";
import { useActivityStore } from "../../../store/activityStore";
import { renderWithQuery } from "../../../test/renderWithQuery";
import { SurfaceProvider } from "../../../lib/surfaceContext";
import { quoteSource } from "../../../lib/quoteReply";

type ChatState = {
  id: string;
  userId: string;
  orgId?: string;
  workflowId?: string;
  viewerAccess?: boolean;
  accessLevel?: ChatAccessLevel;
};
const state = vi.hoisted(() => ({ chat: undefined as ChatState | undefined }));
const queue = vi.hoisted(() => ({ threadIds: [] as (string | undefined)[] }));
const mailbox = vi.hoisted(() => ({ enabled: [] as boolean[], connected: [] as boolean[] }));

vi.mock("../../../hooks/chat-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../../hooks/chat-queries")>()),
  useChat: () => ({ data: state.chat }),
}));
vi.mock("@/hooks/useOnboardingQueries", () => ({
  useDaemonList: () => ({ data: [], isLoading: false }),
  useResumeDaemon: () => ({ mutate: vi.fn(), isPending: false }),
}));
vi.mock("@/hooks/project-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/project-queries")>()),
  useProjectDaemonInstalls: () => ({ data: [], isLoading: false }),
}));
vi.mock("@/store/chatStore", () => ({
  useChatStore: Object.assign(vi.fn(), { getState: () => ({ sendAsMember: vi.fn(), activeChatId: null }), subscribe: () => () => {} }),
}));
vi.mock("../../../hooks/queued-agent-messages", () => ({
  useQueuedAgentMessages: (_chatId: string | undefined, threadId: string | undefined) => {
    queue.threadIds.push(threadId);
    return { messages: [], refresh: vi.fn(), forget: vi.fn() };
  },
}));
vi.mock("../../../hooks/member-mailbox", () => ({
  useMemberMailbox: (_chatId: string | undefined, enabled: boolean, connected: boolean) => {
    mailbox.enabled.push(enabled);
    mailbox.connected.push(connected);
  },
}));
vi.mock("../../../hooks/question-queries", async () => {
  const actual = await vi.importActual<typeof import("../../../hooks/question-queries")>("../../../hooks/question-queries");
  return { ...actual, usePendingQuestions: () => ({ data: { questions: [] } }) };
});
vi.mock("../ChatInputWrapper", () => ({ ChatInputWrapper: () => <div data-testid="owner-composer" /> }));
vi.mock("../../Sharing/ViewerNotice", () => ({ ViewerNotice: () => <div data-testid="viewer-notice" /> }));
// Says whether it was given Stop: the run is the owner's to stop.
vi.mock("../ChatThinkingIndicator", () => ({
  ChatThinkingIndicator: ({ onStop }: { onStop?: () => void }) => <div data-testid="thinking" data-stop={onStop ? "yes" : "no"} />,
}));
vi.mock("../ChatMessagesContainer", () => ({
  ChatMessagesContainer: ({ children }: { children?: React.ReactNode }) => <div>{children}</div>,
}));
vi.mock("../ScrollToBottomButton", () => ({ ScrollToBottomButton: () => null }));
vi.mock("../PermissionsPanelWrapper", () => ({
  PermissionsPanelWrapper: ({ children }: { children?: React.ReactNode }) => <>{children}</>,
}));
vi.mock("../PermissionsPanel", () => ({ PermissionsPanel: () => null }));
vi.mock("../ChatHeader", () => ({ ChatHeader: () => null }));
vi.mock("../ResumeDaemonPill", () => ({ ResumeDaemonPill: () => null }));
vi.mock("../OomKillBanner", () => ({ OomKillBanner: () => null }));
vi.mock("../DiskPressureBanner", () => ({ DiskPressureBanner: () => null }));
vi.mock("../MachineHealthBanner", () => ({ MachineHealthBanner: () => null }));
vi.mock("../WaitingNote", () => ({ WaitingNote: () => null }));
vi.mock("../BackgroundWorkPill", () => ({ BackgroundWorkPill: () => null }));
vi.mock("../QueuedMessages", () => ({ QueuedMessages: () => null }));
vi.mock("../thread-views", () => ({
  InterleavedTimeline: ({ footer }: { footer?: React.ReactNode }) => <div data-testid="timeline">{footer}</div>,
}));
vi.mock("../../workflow/WorkflowViewerPanel", () => ({ WorkflowViewerPanel: () => null }));

const { ChatPresenter } = await import("../ChatPresenter");

function presenter(busy = false, connectionStatus = "connected") {
  return (
    <SurfaceProvider surface="desktop">
      <ChatPresenter
        // A run with a turn in it shows its timeline, whose footer says it works.
        messages={busy ? ([{ id: "m1", role: 1, content: "hi", thread: "chat-1" }] as never) : []}
        approvals={[]}
        errorEvents={[]}
        infoEvents={[]}
        runOutputs={[]}
        chatId="chat-1"
        isChatBusy={busy}
        pendingApprovals={[]}
        connectionStatus={connectionStatus}
        onSendMessage={vi.fn(async () => {})}
        onStopStreaming={vi.fn(async () => {})}
      />
    </SurfaceProvider>
  );
}

const owner = (): ChatState => ({ id: "chat-1", userId: "u-alex", orgId: "org-1", workflowId: "chat-1" });
const member = (accessLevel?: ChatAccessLevel): ChatState => ({ ...owner(), viewerAccess: true, accessLevel });

async function expectMemberComposer() {
  // Loaded on demand (ChatPresenter's lazy MemberComposer).
  expect(await screen.findByTestId("member-composer")).toBeInTheDocument();
  expect(screen.queryByTestId("owner-composer")).toBeNull();
  expect(screen.queryByTestId("viewer-notice")).toBeNull();
  expect(screen.getByTestId("member-composer-disclosure")).toHaveTextContent(
    "Your messages go to the owner's agent and run on their machine with their access.",
  );
  // Text only: nothing to attach a file with, and no settings to change.
  expect(screen.queryByRole("button", { name: "Chat options" })).toBeNull();
  expect(document.querySelector('input[type="file"]')).toBeNull();
  expect(screen.queryByTestId("composer-tools")).toBeNull();
  expect(screen.getByRole("button", { name: "Send message" })).toBeInTheDocument();
}

function expectReadOnly() {
  expect(screen.getByTestId("viewer-notice")).toBeInTheDocument();
  expect(screen.queryByTestId("member-composer")).toBeNull();
  expect(screen.queryByTestId("owner-composer")).toBeNull();
}

beforeEach(() => {
  queue.threadIds = [];
  mailbox.enabled = [];
  mailbox.connected = [];
  useActivityStore.getState().setActivity("chat-1", ChatActivity.IDLE);
});

describe("ChatPresenter: the composer by the reader's access", () => {
  it("gives the owner the full composer and reads their queue", () => {
    state.chat = owner();
    renderWithQuery(presenter());
    expect(screen.getByTestId("owner-composer")).toBeInTheDocument();
    expect(screen.queryByTestId("member-composer")).toBeNull();
    expect(screen.queryByTestId("viewer-notice")).toBeNull();
    expect(queue.threadIds.at(-1)).toBe("chat-1");
  });

  it("gives a manage member the text-only member composer", async () => {
    state.chat = member(ChatAccessLevel.MANAGE);
    renderWithQuery(presenter());
    await expectMemberComposer();
  });

  it("gives a reply member the text-only member composer", async () => {
    state.chat = member(ChatAccessLevel.REPLY);
    renderWithQuery(presenter());
    await expectMemberComposer();
  });

  it("keeps a view member read-only", () => {
    state.chat = member(ChatAccessLevel.VIEW);
    renderWithQuery(presenter());
    expectReadOnly();
  });

  it("keeps a chat read-only when the server names no level", () => {
    state.chat = member(undefined);
    renderWithQuery(presenter());
    expectReadOnly();
  });

  it("keeps a chat read-only at a level this app does not know", () => {
    state.chat = member(7 as ChatAccessLevel);
    renderWithQuery(presenter());
    expectReadOnly();
  });

  it("never asks for the owner's queue for anyone else", () => {
    for (const level of [ChatAccessLevel.MANAGE, ChatAccessLevel.REPLY, ChatAccessLevel.VIEW]) {
      queue.threadIds = [];
      state.chat = member(level);
      const { unmount } = renderWithQuery(presenter());
      expect(queue.threadIds.every((id) => id === undefined)).toBe(true);
      unmount();
    }
  });

  it.each([
    ["the owner", owner(), false],
    ["a manage member", member(ChatAccessLevel.MANAGE), true],
    ["a reply member", member(ChatAccessLevel.REPLY), true],
    ["a view member", member(ChatAccessLevel.VIEW), false],
    ["a member at no named level", member(undefined), false],
  ])("reads the member's own unread messages for %s only if they can send as one", (_who, chat, enabled) => {
    state.chat = chat;
    renderWithQuery(presenter());
    expect(mailbox.enabled.length).toBeGreaterThan(0);
    expect(mailbox.enabled.every((e) => e === enabled)).toBe(true);
  });

  it("says when the chat's stream is down, so what was missed is read on its return", () => {
    state.chat = member(ChatAccessLevel.REPLY);
    const { rerender } = renderWithQuery(presenter());
    expect(mailbox.connected.at(-1)).toBe(true);
    rerender(presenter(false, "disconnected"));
    expect(mailbox.connected.at(-1)).toBe(false);
  });

  it("swaps the member composer for the read-only notice when access is lost mid-chat, and back", async () => {
    state.chat = member(ChatAccessLevel.REPLY);
    const { rerender } = renderWithQuery(presenter());
    await expectMemberComposer();

    // The stream ended (a demotion ends it) and the chat was read again.
    state.chat = member(ChatAccessLevel.VIEW);
    rerender(presenter());
    expectReadOnly();

    state.chat = member(ChatAccessLevel.REPLY);
    rerender(presenter());
    await expectMemberComposer();
  });
});

describe("ChatPresenter: following someone else's run", () => {
  it.each([ChatAccessLevel.REPLY, ChatAccessLevel.MANAGE])("shows a member (level %s) the run working, with no Stop", (level) => {
    state.chat = member(level);
    useActivityStore.getState().setActivity("chat-1", ChatActivity.RUNNING);
    renderWithQuery(presenter(true));
    expect(screen.getByTestId("thinking")).toHaveAttribute("data-stop", "no");
  });

  it("gives the owner Stop", () => {
    state.chat = owner();
    useActivityStore.getState().setActivity("chat-1", ChatActivity.RUNNING);
    renderWithQuery(presenter(true));
    expect(screen.getByTestId("thinking")).toHaveAttribute("data-stop", "yes");
  });
});

describe("ChatPresenter: replying to selected text by the reader's access", () => {
  /** Selects a message's text, as the mouse does. The timeline is a stub here, so the message is beside it. */
  async function selectMessageText() {
    Range.prototype.getClientRects = () => [new DOMRect(100, 300, 200, 20)] as unknown as DOMRectList;
    window.getSelection()?.selectAllChildren(screen.getByTestId("message-text"));
    await act(async () => {
      document.body.dispatchEvent(Object.assign(new MouseEvent("pointerup", { bubbles: true }), { pointerType: "mouse" }));
      await new Promise((resolve) => setTimeout(resolve, 5));
    });
  }
  const withMessage = () => (
    <>
      <p {...quoteSource("chat-1", "m1")} data-testid="message-text">An answer.</p>
      {presenter()}
    </>
  );
  afterEach(() => {
    window.getSelection()?.removeAllRanges();
    Reflect.deleteProperty(Range.prototype, "getClientRects");
  });

  it("offers a member who can reply the menu", async () => {
    state.chat = member(ChatAccessLevel.REPLY);
    renderWithQuery(withMessage());
    await expectMemberComposer();
    await selectMessageText();
    expect(screen.getByRole("dialog", { name: "Selected text" })).toBeInTheDocument();
  });

  it("offers a read-only viewer none", async () => {
    state.chat = member(ChatAccessLevel.VIEW);
    renderWithQuery(withMessage());
    expectReadOnly();
    await selectMessageText();
    expect(screen.queryByRole("dialog", { name: "Selected text" })).toBeNull();
  });
});
