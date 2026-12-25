// Copyright (c) 2026 Reliant Labs

import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { ChatMessage } from "../ChatMessage";
import { ContentBlockType, MessageRole, StreamingState } from "../../../types/chat";
import { DisplayStyle } from "../../../gen/reliant/v1/chat_pb";
import type { Message } from "../../../types/chat";
import { SurfaceProvider } from "../../../lib/surfaceContext";

vi.mock("../MarkdownRenderer", () => ({
  MarkdownRenderer: ({ content, className }: { content: string; className?: string }) => (
    <div data-testid="markdown" className={className}>{content}</div>
  ),
}));

vi.mock("../../../store/chatStoreHooks", () => ({
  useActiveChatId: () => "chat-1",
  useChatIdOrActive: (chatId?: string | null) => chatId || "chat-1",
  useToolResultsByCallId: () => ({}),
  useToolCallStates: () => new Map(),
  useChat: () => ({ worktreeId: "worktree-1" }),
  useChatMessages: () => [],
  useStreamingMessages: () => [],
}));

vi.mock("../../../store/projectStore", () => ({
  useProjectStore: () => ({ id: "project-1" }),
}));

const branchChat = vi.fn();
vi.mock("../../../store/chatStore", () => ({
  useChatStore: { getState: () => ({ branchChat }) },
}));

vi.mock("../../../api/client", () => ({
  api: {},
}));

vi.mock("../../../lib/logger", () => ({
  logger: { debug: vi.fn(), error: vi.fn(), info: vi.fn(), warn: vi.fn() },
}));

vi.mock("../../../lib/toast-manager", () => ({ toast: { error: vi.fn() } }));

vi.mock("../../../lib/tabSwitchProfiler", () => ({
  tabSwitchProfiler: { isEnabled: () => false },
}));

vi.mock("../BranchOptionsMenu", () => ({ BranchOptionsMenu: () => null }));
vi.mock("../BranchToWorktreeModal", () => ({ BranchToWorktreeModal: () => null }));
vi.mock("../BranchToExistingWorktreeModal", () => ({
  BranchToExistingWorktreeModal: () => null,
}));
vi.mock("../CodeContextPill", () => ({ CodeContextPill: () => null }));

function spoken(role: MessageRole, displayStyle?: DisplayStyle): Message {
  return {
    id: `msg-${role}`,
    chatId: "chat-1",
    seq: BigInt(1),
    thread: "chat-1",
    role,
    displayStyle,
    streamingState: StreamingState.COMPLETE,
    contentBlocks: [{ id: "b0", index: 0, type: ContentBlockType.TEXT, content: "What's the capital of France?" }],
    createdAt: "2024-01-01T00:00:00.000Z",
    updatedAt: "2024-01-01T00:00:00.000Z",
    sequenceNumber: BigInt(1),
  } as Message;
}

// A voice call's spoken turns (AppendVoiceTranscript, DISPLAY_STYLE_TRANSCRIPT)
// read as the conversation's own turns, each with a small "Spoken" marker.
describe("ChatMessage: spoken turns", () => {
  it.each([MessageRole.USER, MessageRole.ASSISTANT])("renders a TRANSCRIPT message of role %s as a normal turn, marked spoken", (role) => {
    render(
      <SurfaceProvider surface="desktop">
        <ChatMessage message={spoken(role, DisplayStyle.TRANSCRIPT)} chatId="chat-1" />
      </SurfaceProvider>,
    );
    expect(screen.getByTestId("spoken-marker")).toHaveTextContent("Spoken");
    expect(screen.getByText("What's the capital of France?")).toBeInTheDocument();
  });

  it("a typed message carries no marker", () => {
    render(
      <SurfaceProvider surface="desktop">
        <ChatMessage message={spoken(MessageRole.USER)} chatId="chat-1" />
      </SurfaceProvider>,
    );
    expect(screen.queryByTestId("spoken-marker")).toBeNull();
  });
});
