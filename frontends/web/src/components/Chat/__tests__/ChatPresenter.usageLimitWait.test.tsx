/**
 * A run held until a provider's usage limit resets (server-side timer; it
 * retries by itself). The transcript footer says who it waits on, when it
 * carries on, with a live countdown, and offers Retry now and Stop. The reset
 * time rides on the chat; the activity says whether it applies.
 */

import { fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { create } from "@bufbuild/protobuf";

import { ChatAccessLevel, ChatActivity, MessageRole, UsageLimitWaitReason } from "../../../gen/reliant/v1/chat_pb";
import { DaemonInfoSchema, DaemonStatus } from "../../../gen/reliant/v1/daemon_registry_pb";
import { useActivityStore } from "../../../store/activityStore";
import { renderWithQuery } from "../../../test/renderWithQuery";
import { SurfaceProvider } from "../../../lib/surfaceContext";
import type { Message } from "../../../api/client";
import { setTransport } from "../../../lib/connect";
import { mockTransport } from "../../../lib/test-utils";
import { ChatPresenter } from "../ChatPresenter";

const state = vi.hoisted(() => ({
  chat: undefined as Record<string, unknown> | undefined,
  // The fake RetryUsageLimitWait: `retry(request)` answers whether a run woke.
  retry: vi.fn(async (_request: { chatId: string; useModel?: string }) => true),
  selection: null as Record<string, unknown> | null,
  models: [] as Array<Record<string, unknown>>,
  tiers: {} as Record<string, unknown>,
  accounts: [] as unknown[],
  daemons: [] as unknown[],
}));

vi.mock("../../../hooks/chat-queries", () => ({
  useChat: () => ({ data: state.chat }),
  useChatSelection: () => ({ data: state.selection }),
}));
vi.mock("../../../store/globalDataStore", () => ({
  useModels: () => ({ models: state.models, tiers: state.tiers, loading: false, error: null }),
}));
vi.mock("../../../hooks/provider-account-queries", () => ({
  useProviderAccounts: () => ({ kind: "ready", accounts: state.accounts }),
}));
vi.mock("@/hooks/useOnboardingQueries", () => ({
  useDaemonList: () => ({ data: state.daemons, isLoading: false }),
  useResumeDaemon: () => ({ mutate: vi.fn(), isPending: false }),
}));
vi.mock("../../../hooks/queued-agent-messages", () => ({
  useQueuedAgentMessages: () => ({ messages: [], refresh: vi.fn(), forget: vi.fn() }),
}));
vi.mock("../ChatInputWrapper", () => ({ ChatInputWrapper: () => null }));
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
// The waiting band reads WaitService; these tests are not about it.
vi.mock("../WaitingNote", () => ({ WaitingNote: () => null }));
vi.mock("../BackgroundWorkPill", () => ({ BackgroundWorkPill: () => null }));

// ChatPresenter reads the chat's pending questions to tell whether the thread
// in view is waiting on the user; none is pending here.
vi.mock("../../../hooks/question-queries", async () => {
  const actual = await vi.importActual<
    typeof import("../../../hooks/question-queries")
  >("../../../hooks/question-queries");
  return { ...actual, usePendingQuestions: () => ({ data: { questions: [] } }) };
});
vi.mock("../QueuedMessages", () => ({ QueuedMessages: () => null }));
vi.mock("../thread-views", () => ({
  InterleavedTimeline: ({ footer }: { footer?: React.ReactNode }) => <div data-testid="timeline">{footer}</div>,
}));
vi.mock("../../workflow/WorkflowViewerPanel", () => ({ WorkflowViewerPanel: () => null }));

function message(id: string, role: MessageRole): Message {
  return { id, role, content: id, thread: "chat-1" } as unknown as Message;
}

const onStop = vi.fn(async () => {});

function renderPresenter({ busy = false }: { busy?: boolean } = {}) {
  return renderWithQuery(
    <SurfaceProvider surface="desktop">
      <ChatPresenter
        messages={[message("m1", MessageRole.ASSISTANT), message("m2", MessageRole.USER)]}
        approvals={[]}
        errorEvents={[]}
        infoEvents={[]}
        runOutputs={[]}
        chatId="chat-1"
        // WAITING_FOR_USAGE_LIMIT is not "running".
        isChatBusy={busy}
        pendingApprovals={[]}
        connectionStatus="connected"
        projectId="project-1"
        onSendMessage={vi.fn(async () => {})}
        onStopStreaming={onStop}
      />
    </SurfaceProvider>,
  );
}

afterEach(() => setTransport(null));

/** A RetryUsageLimitWait request: a plain retry, or one that answers with `useModel`. */
function retryOf(chatId: string, useModel?: string) {
  return expect.objectContaining(useModel === undefined ? { chatId } : { chatId, useModel });
}

beforeEach(() => {
  setTransport(
    mockTransport({
      "ChatService.RetryUsageLimitWait": async (req: unknown) => ({
        woken: await state.retry(req as { chatId: string; useModel?: string }),
      }),
    }),
  );
  state.retry.mockClear();
  onStop.mockClear();
  state.selection = null;
  state.models = [];
  state.tiers = {};
  state.accounts = [];
  state.daemons = [];
  state.chat = {
    id: "chat-1",
    workflowId: "chat-1",
    activity: ChatActivity.RUNNING,
    launchKind: "chat.start",
    usageLimitResumesAt: new Date(Date.now() + 72 * 60_000).toISOString(),
    usageLimitProvider: "Anthropic",
    usageLimitProbing: false,
  };
  useActivityStore.getState().setActivity("chat-1", ChatActivity.WAITING_FOR_USAGE_LIMIT);
});

describe("ChatPresenter: a run held for a usage limit", () => {
  // The idle policy suspends the machine during a long hold; the run wakes it
  // by itself when the limit resets. The footer keeps the limit (it is what
  // the run waits on) and says the machine will wake on its own — no Start it.
  it("says the machine went to sleep during the hold and will wake by itself", () => {
    state.daemons = [create(DaemonInfoSchema, { daemonId: "d-1", hostname: "Cloud box", status: DaemonStatus.SUSPENDED })];
    renderPresenter();
    expect(screen.getByTestId("usage-limit-wait-note")).toHaveTextContent("Waiting for Anthropic usage limit");
    const machine = screen.getByTestId("chat-machine-notice");
    expect(machine).toHaveTextContent("Your machine went to sleep while waiting for the usage limit to reset");
    expect(machine).toHaveTextContent("It will wake automatically when work resumes.");
    expect(screen.queryByRole("button", { name: "Start it" })).toBeNull();
  });

  it("says who it waits on and when it carries on, instead of thinking", () => {
    renderPresenter();
    const note = screen.getByTestId("usage-limit-wait-note");
    expect(note).toHaveTextContent("Waiting for Anthropic usage limit");
    expect(screen.getByTestId("usage-limit-resume-line")).toHaveTextContent(/resumes .+ \(in 1h 1[12]m\)/);
    expect(screen.queryByTestId("thinking-indicator")).toBeNull();
  });

  it("Retry now wakes the server's timer for this chat", async () => {
    renderPresenter();
    fireEvent.click(screen.getByRole("button", { name: "Retry now" }));
    await waitFor(() => expect(state.retry).toHaveBeenCalledWith(retryOf("chat-1")));
  });

  it("offers no model switch when nothing else can serve", () => {
    renderPresenter();
    expect(screen.queryByRole("button", { name: /^Use .* now$/ })).toBeNull();
  });

  describe("with another provider connected", () => {
    beforeEach(() => {
      state.selection = { params: { model: { id: "claude-5.5-opus@claude" } }, providerPolicy: {} };
      state.models = [
        { id: "claude-5.5-opus@claude", name: "Claude 5.5 Opus", provider: "Claude subscription", driverId: "claude", tags: ["flagship"] },
        { id: "gpt-5.6-sol@codex", name: "GPT-5.6 Sol", provider: "Codex", driverId: "codex", tags: ["flagship"] },
      ];
    });

    it("\"Use <model> now\" sends use_model, not a plain retry", async () => {
      renderPresenter();
      fireEvent.click(screen.getByRole("button", { name: "Use GPT-5.6 Sol · Codex now" }));
      await waitFor(() => expect(state.retry).toHaveBeenCalledWith(retryOf("chat-1", "gpt-5.6-sol@codex")));
    });

    it("Retry now stays a plain retry beside it", async () => {
      renderPresenter();
      fireEvent.click(screen.getByRole("button", { name: "Retry now" }));
      await waitFor(() => expect(state.retry).toHaveBeenCalledWith(retryOf("chat-1")));
      expect(state.retry.mock.calls.some(([request]) => request.useModel)).toBe(false);
    });

    it("names the account of the limited provider that returns first", () => {
      const at = (min: number) => new Date(Date.now() + min * 60_000).toISOString();
      const acct = (id: string, until: string) => ({ id, provider: "claude", label: `${id}@acme.com`, status: "limited", limitedUntil: until });
      state.accounts = [acct("alice", at(90)), acct("bob", at(30))];
      renderPresenter();
      expect(screen.getByTestId("usage-limit-earliest-account")).toHaveTextContent("bob@acme.com is back");
    });
  });

  it("Stop is the run's ordinary stop", () => {
    renderPresenter();
    fireEvent.click(screen.getByRole("button", { name: "Stop" }));
    expect(onStop).toHaveBeenCalledTimes(1);
  });

  it("does not promise a reset the provider never named", () => {
    state.chat = { ...state.chat, usageLimitProbing: true, usageLimitProvider: "" };
    renderPresenter();
    expect(screen.getByTestId("usage-limit-wait-note")).toHaveTextContent("Waiting for usage limit");
    expect(screen.getByTestId("usage-limit-resume-line")).toHaveTextContent("no reset time given");
  });

  it("says nothing once the run is running again", () => {
    useActivityStore.getState().setActivity("chat-1", ChatActivity.RUNNING);
    renderPresenter();
    expect(screen.queryByTestId("usage-limit-wait-note")).toBeNull();
  });

  it("shows no stale countdown when the activity moved on but the chat snapshot did not", () => {
    useActivityStore.getState().setActivity("chat-1", ChatActivity.IDLE);
    renderPresenter();
    expect(screen.queryByTestId("usage-limit-wait-note")).toBeNull();
  });
});

// A collaborator's turn held for the org's accounts (chat-collaboration.md
// §5.3): the owner reads it as a plain sentence, with their actions; a member
// at reply or manage reads why, with no time and nothing to press; a viewer at
// view reads nothing new. The server sends a member the reason code alone.
describe("ChatPresenter: a wait in someone else's chat", () => {
  const collab = UsageLimitWaitReason.COLLABORATOR_ORG_ACCOUNTS;
  const memberChat = (accessLevel: ChatAccessLevel, reason?: UsageLimitWaitReason) => ({
    id: "chat-1", workflowId: "chat-1", launchKind: "chat.start", viewerAccess: true, accessLevel, usageLimitWaitReason: reason,
  });

  it("tells the owner a collaborator's message waits for the org's accounts, in a sentence, with their actions", () => {
    state.chat = { ...state.chat, usageLimitProvider: "your organization's AI accounts (waiting for the organization's accounts; collaborators' messages never use a personal account)", usageLimitProbing: true, usageLimitWaitReason: collab };
    renderPresenter();
    const note = screen.getByTestId("usage-limit-wait-note");
    expect(note).toHaveTextContent("A collaborator's message is waiting for the organization's AI accounts");
    expect(note).not.toHaveTextContent("usage limit");
    expect(screen.getByTestId("usage-limit-resume-line")).toHaveTextContent("no reset time given");
    expect(screen.getByRole("button", { name: "Retry now" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Stop" })).toBeInTheDocument();
  });

  it.each([ChatAccessLevel.REPLY, ChatAccessLevel.MANAGE])("tells a member (level %s) why it waits, with no time and nothing to press", (level) => {
    state.chat = memberChat(level, collab);
    renderPresenter();
    expect(screen.getByTestId("member-wait-note")).toHaveTextContent(
      "Waiting for the organization's AI accounts. Messages from collaborators never use a personal account.",
    );
    expect(screen.queryByTestId("usage-limit-wait-note")).toBeNull();
    for (const name of ["Retry now", "Stop", /^Use /]) expect(screen.queryByRole("button", { name })).toBeNull();
    expect(screen.getByTestId("member-wait-note")).not.toHaveTextContent(/resumes|trying again|in \d/);
  });

  it("says nothing it cannot know to a member when the wait has no reason code", () => {
    state.chat = memberChat(ChatAccessLevel.REPLY);
    renderPresenter();
    const note = screen.getByTestId("member-wait-note");
    expect(note).toHaveTextContent("The agent is waiting and will carry on by itself.");
    expect(note).not.toHaveTextContent(/organization|usage limit|Anthropic/);
  });

  it("shows a viewer at view no wait note", () => {
    state.chat = memberChat(ChatAccessLevel.VIEW, collab);
    renderPresenter();
    expect(screen.queryByTestId("member-wait-note")).toBeNull();
    expect(screen.queryByTestId("usage-limit-wait-note")).toBeNull();
  });

  it("shows a member the thinking indicator during a turn", () => {
    state.chat = memberChat(ChatAccessLevel.REPLY);
    useActivityStore.getState().setActivity("chat-1", ChatActivity.RUNNING);
    renderPresenter({ busy: true });
    expect(screen.getByTestId("thinking-indicator")).toBeInTheDocument();
    expect(screen.queryByTestId("member-wait-note")).toBeNull();
  });
});
