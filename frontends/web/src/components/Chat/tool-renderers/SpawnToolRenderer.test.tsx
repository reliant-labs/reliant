import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { SpawnToolRenderer } from "./SpawnToolRenderer";
import type { ToolRenderContext } from "./types";
import { WorkflowState, WorkflowStopReason, MessageRole, ContentBlockType } from "../../../types/chat";
import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";

// Regression guard for spawn: the tool call's own result arrives the moment
// the child is dispatched — a handle, not the agent's output — while the
// agent it started keeps running for minutes. The child workflow, not
// ctx.isCompleted/hasFailed, must be the authority on what the preview shows.

let mockAllWorkflows: Array<{ id: string; state: WorkflowState; stopReason: WorkflowStopReason; outcome?: string; children: unknown[] }> = [];
let mockThreadMessages: unknown[] = [];
let mockIsPending = false;

const { sendAgentMessageMock, toastInfoMock, toastErrorMock } = vi.hoisted(() => ({
  sendAgentMessageMock: vi.fn(),
  toastInfoMock: vi.fn(),
  toastErrorMock: vi.fn(),
}));

// The send is ChatService.SendAgentMessage, answered at the transport.
beforeEach(() =>
  setTransport(mockTransport({ "ChatService.SendAgentMessage": (req: unknown) => sendAgentMessageMock(req) })),
);
afterEach(() => setTransport(null));

vi.mock("../../../lib/toast-manager", () => ({
  toast: { info: toastInfoMock, error: toastErrorMock },
}));

vi.mock("../../../hooks/useWorkflowExecutions", () => ({
  useWorkflowExecutions: () => ({ allWorkflows: mockAllWorkflows }),
}));

vi.mock("../../../hooks/message-queries", () => ({
  useThreadMessages: () => ({ data: mockThreadMessages, isPending: mockIsPending }),
}));

vi.mock("../../../store/chatStoreHooks", () => ({
  useToolResultsByCallId: () => ({}),
  useChatMessages: () => [],
  useStreamingMessages: () => [],
}));

function assistantMessage(id: string, text: string) {
  return {
    id,
    role: MessageRole.ASSISTANT,
    seq: id,
    contentBlocks: [
      { type: ContentBlockType.TEXT, content: text },
    ],
  };
}

function createContext(overrides: Partial<ToolRenderContext> = {}): ToolRenderContext {
  return {
    toolName: "spawn",
    toolCallId: "tool-1",
    childWorkflowId: "wf-child-1",
    input: { title: "reviewer" },
    result: undefined,
    chatId: "chat-1",
    isExpanded: true,
    isCompleted: false,
    isExecuting: true,
    isPreparing: false,
    hasFailed: false,
    ...overrides,
  };
}

describe("SpawnToolRenderer", () => {
  beforeEach(() => {
    mockAllWorkflows = [];
    mockThreadMessages = [];
    mockIsPending = false;
    vi.clearAllMocks();
    sendAgentMessageMock.mockResolvedValue({ success: true, message: "" });
  });

  it("child RUNNING: shows live content, offers the message form, does not pop the last message", () => {
    mockAllWorkflows = [{ id: "wf-child-1", state: WorkflowState.ACTIVE, stopReason: WorkflowStopReason.UNSPECIFIED, children: [] }];
    mockThreadMessages = [
      assistantMessage("m1", "First update from the agent"),
      assistantMessage("m2", "Second update from the agent"),
    ];

    render(<SpawnToolRenderer ctx={createContext()} />);

    expect(screen.getByText("First update from the agent")).toBeInTheDocument();
    expect(screen.getByText("Second update from the agent")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Message this agent…")).toBeInTheDocument();
  });

  it("send-to-agent form queues without a success toast", async () => {
    mockAllWorkflows = [{ id: "wf-child-1", state: WorkflowState.ACTIVE, stopReason: WorkflowStopReason.UNSPECIFIED, children: [] }];
    mockThreadMessages = [assistantMessage("m1", "Working")];

    render(<SpawnToolRenderer ctx={createContext()} />);

    const input = screen.getByPlaceholderText("Message this agent…");
    fireEvent.change(input, { target: { value: "please check logs" } });
    fireEvent.click(screen.getByLabelText("Send message to agent"));

    await waitFor(() => {
      expect(sendAgentMessageMock).toHaveBeenCalledWith(expect.objectContaining({ chatId: "chat-1", threadId: "wf-child-1", message: "please check logs", clientMessageId: expect.any(String) }));
    });
    expect(input).toHaveValue("");
    expect(toastInfoMock).not.toHaveBeenCalled();
    expect(toastErrorMock).not.toHaveBeenCalled();
  });

  it("child COMPLETED: does not offer the message form", () => {
    mockAllWorkflows = [{ id: "wf-child-1", state: WorkflowState.STOPPED, stopReason: WorkflowStopReason.COMPLETED, children: [] }];
    mockThreadMessages = [
      assistantMessage("m1", "Working on it"),
      assistantMessage("m2", "Final result"),
    ];

    render(<SpawnToolRenderer ctx={createContext({ isCompleted: true, isExecuting: false })} />);

    expect(screen.queryByPlaceholderText("Message this agent…")).not.toBeInTheDocument();
  });

  // The model provider declined its last turn: it is finished, so no message
  // form, and the card says why instead of looking like a normal end.
  it("child DECLINED by the provider: says so and does not offer the message form", () => {
    mockAllWorkflows = [{ id: "wf-child-1", state: WorkflowState.STOPPED, stopReason: WorkflowStopReason.COMPLETED, outcome: "failure", children: [] }];
    mockThreadMessages = [assistantMessage("m1", "Looking into it")];

    render(<SpawnToolRenderer ctx={createContext({ isCompleted: false, isExecuting: false, hasFailed: true })} />);

    expect(screen.getByText(/The model provider declined this agent's last turn/)).toBeInTheDocument();
    expect(screen.queryByText(/send it a message to resume it/)).not.toBeInTheDocument();
    expect(screen.queryByPlaceholderText(/Message this agent/)).not.toBeInTheDocument();
  });

  // A failed agent stopped on an error — retries exhausted, a usage limit — and
  // is not finished: a message to it resumes it where it stopped.
  it("child FAILED: shows the failure and offers a message that resumes it", () => {
    mockAllWorkflows = [{ id: "wf-child-1", state: WorkflowState.STOPPED, stopReason: WorkflowStopReason.FAILED, children: [] }];
    mockThreadMessages = [assistantMessage("m1", "Ran into trouble")];

    render(<SpawnToolRenderer ctx={createContext({ isCompleted: false, hasFailed: true })} />);

    // Stopped and resumable, not a terminal failure.
    expect(screen.queryByText("Agent failed")).not.toBeInTheDocument();
    expect(screen.getByText(/Agent stopped on an error/)).toBeInTheDocument();
    expect(screen.getByText(/send it a message to resume it/)).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Message this agent to resume it…")).toBeInTheDocument();
  });

  it("send-to-agent form surfaces a refusal and keeps the text", async () => {
    mockAllWorkflows = [{ id: "wf-child-1", state: WorkflowState.STOPPED, stopReason: WorkflowStopReason.FAILED, children: [] }];
    sendAgentMessageMock.mockResolvedValue({
      success: false,
      message: "This agent stopped on an error, and this chat's run has since ended.",
    });

    render(<SpawnToolRenderer ctx={createContext({ isCompleted: false, hasFailed: true })} />);

    const input = screen.getByPlaceholderText("Message this agent to resume it…");
    fireEvent.change(input, { target: { value: "carry on" } });
    fireEvent.click(screen.getByLabelText("Send message to agent"));

    await waitFor(() => {
      expect(toastErrorMock).toHaveBeenCalledWith("This agent stopped on an error, and this chat's run has since ended.");
    });
    expect(input).toHaveValue("carry on");
  });

  it("child CANCELLED: does not offer the message form, shows a terminal cancelled state", () => {
    mockAllWorkflows = [{ id: "wf-child-1", state: WorkflowState.STOPPED, stopReason: WorkflowStopReason.CANCELLED, children: [] }];
    mockThreadMessages = [assistantMessage("m1", "Stopped partway")];

    render(<SpawnToolRenderer ctx={createContext({ isCompleted: false, hasFailed: true })} />);

    expect(screen.queryByPlaceholderText("Message this agent…")).not.toBeInTheDocument();
    expect(screen.getByText("Agent cancelled")).toBeInTheDocument();
  });

  it("spawn dispatched, child still RUNNING: does not render as done, does not pop the last message", () => {
    mockAllWorkflows = [{ id: "wf-child-1", state: WorkflowState.ACTIVE, stopReason: WorkflowStopReason.UNSPECIFIED, children: [] }];
    mockThreadMessages = [
      assistantMessage("m1", "Doing background work"),
      assistantMessage("m2", "More background work"),
    ];

    render(
      <SpawnToolRenderer
        ctx={createContext({
          input: { title: "reviewer" },
          // The tool call itself resolves (dispatch handle) almost
          // immediately, well before the agent finishes.
          isCompleted: true,
          isExecuting: false,
        })}
      />,
    );

    // The child workflow, not ctx.isCompleted, is authoritative: still running.
    expect(screen.getByPlaceholderText("Message this agent…")).toBeInTheDocument();
    expect(screen.getByText("Doing background work")).toBeInTheDocument();
    expect(screen.getByText("More background work")).toBeInTheDocument();
    expect(screen.queryByText("Starting…")).not.toBeInTheDocument();
  });

  it("spawn dispatched, child COMPLETED: does not pop the last message (result lives in the parent's mailbox, not the tool output)", () => {
    mockAllWorkflows = [{ id: "wf-child-1", state: WorkflowState.STOPPED, stopReason: WorkflowStopReason.COMPLETED, children: [] }];
    mockThreadMessages = [
      assistantMessage("m1", "Doing background work"),
      assistantMessage("m2", "Background result"),
    ];

    render(
      <SpawnToolRenderer
        ctx={createContext({
          input: { title: "reviewer" },
          isCompleted: true,
          isExecuting: false,
        })}
      />,
    );

    expect(screen.getByText("Doing background work")).toBeInTheDocument();
    expect(screen.getByText("Background result")).toBeInTheDocument();
    expect(screen.queryByPlaceholderText("Message this agent…")).not.toBeInTheDocument();
  });

  it("no child workflow row yet, pre-dispatch failure: falls back to ctx's own verdict", () => {
    mockAllWorkflows = [];
    mockThreadMessages = [];

    render(
      <SpawnToolRenderer
        ctx={createContext({
          childWorkflowId: undefined,
          isCompleted: false,
          hasFailed: true,
        })}
      />,
    );

    expect(screen.queryByPlaceholderText("Message this agent…")).not.toBeInTheDocument();
  });
});
