/**
 * A drafted automation, from the messages a chat is made of: the call in the
 * assistant's message, its result in a TOOL message. What a tool returns
 * beside its text (its metadata) is in neither, so the card can't need it.
 */
import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { create } from "@bufbuild/protobuf";
import { foldToolResultMessage, type ToolResultsByCallId } from "@reliantlabs/sdk/client";

const state = vi.hoisted(() => ({ results: {} as Record<string, unknown>, viewer: false }));
vi.mock("../../../store/chatStoreHooks", () => ({
  useActiveChatId: () => "chat-1",
  useChatIdOrActive: (chatId?: string | null) => chatId || "chat-1",
  useToolResultsByCallId: () => state.results,
  useToolCallStates: () => new Map(),
  useChat: () => ({ worktreeId: "worktree-1", viewerAccess: state.viewer }),
  useChatMessages: () => [],
  useStreamingMessages: () => [],
}));
vi.mock("@/hooks/chat-queries", () => ({
  useChat: () => ({ data: { id: "chat-1", projectId: "proj-7" } }),
}));
vi.mock("../../../store/projectStore", () => ({ useProjectStore: () => ({ id: "proj-7" }) }));
vi.mock("../../../store/chatStore", () => ({ useChatStore: { getState: () => ({ branchChat: vi.fn() }) } }));
vi.mock("../../../api/client", () => ({ api: {} }));
vi.mock("../../../lib/logger", () => ({ logger: { debug: vi.fn(), error: vi.fn(), info: vi.fn(), warn: vi.fn() } }));
vi.mock("../../../lib/toast-manager", () => ({ toast: { error: vi.fn() } }));
vi.mock("../../../lib/tabSwitchProfiler", () => ({ tabSwitchProfiler: { isEnabled: () => false } }));
vi.mock("../BranchOptionsMenu", () => ({ BranchOptionsMenu: () => null }));
vi.mock("../BranchToWorktreeModal", () => ({ BranchToWorktreeModal: () => null }));
vi.mock("../BranchToExistingWorktreeModal", () => ({ BranchToExistingWorktreeModal: () => null }));
vi.mock("../CodeContextPill", () => ({ CodeContextPill: () => null }));

import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import { emptyChatPullReads } from "@/test/chatPullReads";
import { ContentBlockType, MessageRole, MessageSchema, StreamingState, type Message } from "@/gen/reliant/v1/chat_pb";
import { ChatMessage } from "../ChatMessage";
import { closeAutomationDialog, useAutomationDialogStore } from "../../Automations/dialog/openAutomationDialog";

function show(input: string, result: { content: string; isError?: boolean } | null, toolName = "draft_automation") {
  const message = (role: MessageRole, block: object) =>
    create(MessageSchema, {
      id: `msg-${role}`, chatId: "chat-1", thread: "chat-1", role, streamingState: StreamingState.COMPLETE,
      contentBlocks: [{ id: `block-${role}`, index: 0, toolCallId: "call-1", toolName, ...block }],
    }) as Message;
  const results: ToolResultsByCallId = {};
  if (result) foldToolResultMessage(message(MessageRole.TOOL, { type: ContentBlockType.TOOL_RESULT, ...result }), results);
  state.results = results;
  return render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <ChatMessage message={message(MessageRole.ASSISTANT, { type: ContentBlockType.TOOL_CALL, input }) as never} chatId="chat-1" />
    </QueryClientProvider>,
  );
}

const input = JSON.stringify({
  when: { kind: "schedule", cron: ["0 9 * * 1-5"] },
  prompt: "Summarise failed CI.",
  summary: "Every weekday at 9:00, summarise failed CI",
});

beforeEach(() => {
  state.viewer = false;
  closeAutomationDialog();
  // The tool row reads the chat's execution tree.
  setTransport(mockTransport({ ...emptyChatPullReads() }));
});
afterEach(() => setTransport(null));

describe("draft_automation in the transcript", () => {
  it("shows the draft as a card whose button opens the dialog prefilled", () => {
    show(input, { content: "Drafted: Every weekday at 9:00, summarise failed CI." });
    expect(screen.getByTestId("draft-automation-card")).toHaveTextContent("Every weekday at 9:00, summarise failed CI");
    fireEvent.click(screen.getByRole("button", { name: "Review & create" }));
    expect(useAutomationDialogStore.getState().request).toMatchObject({
      projectId: "proj-7",
      prefill: { message: "Summarise failed CI.", source: { kind: "schedule", schedule: { cron: ["0 9 * * 1-5"], timezone: "" } } },
    });
  });

  it.each([
    ["still running", null],
    ["refused", { content: "The draft is not valid yet: when: bad cron.", isError: true }],
  ])("shows no card for a draft that is %s", (_name, result) => {
    show(input, result);
    expect(screen.queryByTestId("draft-automation-card")).toBeNull();
  });

  it("shows no card for another server's tool of that name", () => {
    show(input, { content: "Drafted." }, "mcp__other__draft_automation");
    expect(screen.queryByTestId("draft-automation-card")).toBeNull();
  });

  it("shows no card to a viewer of a shared chat", () => {
    state.viewer = true;
    show(input, { content: "Drafted." });
    expect(screen.queryByTestId("draft-automation-card")).toBeNull();
  });
});
