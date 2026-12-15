import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { ToolExecution } from "../ToolExecution";
import { ToolCallStatus, WorkflowState, WorkflowStopReason } from "../../../gen/reliant/v1/chat_pb";

// Regression guard for async spawn: the spawn tool call receives its result
// (the dispatch handle) in milliseconds, while the agent it started keeps
// running for minutes. The child workflow, not the tool call, must be the
// authority on the displayed status.

let mockAllWorkflows: Array<{ id: string; state: WorkflowState; stopReason: WorkflowStopReason; children: unknown[] }> = [];

vi.mock("../../../store/chatStoreHooks", () => ({
  useChat: () => undefined,
  useChatMessages: () => [],
  useStreamingMessages: () => [],
  useToolCallStates: () => new Map(),
}));
vi.mock("../../../hooks/useOrgs", () => ({
  useActiveOrg: () => ({ active: undefined }),
}));
vi.mock("../../../hooks/approval-queries", () => ({
  useApproveToolRequest: () => ({ mutate: vi.fn() }),
  useDenyToolRequest: () => ({ mutate: vi.fn() }),
}));
vi.mock("../../../hooks/task-queries", () => ({
  useTasksForChat: () => ({ data: undefined }),
}));
vi.mock("../../../store/threadActivityStore", () => ({
  useActiveThreads: () => [],
}));
vi.mock("../../../hooks/useWorkflowExecutions", () => ({
  useWorkflowExecutions: () => ({ allWorkflows: mockAllWorkflows }),
}));

describe("ToolExecution spawn status under async spawn", () => {
  it("does not render completed for a spawn whose child workflow is still running, even though the tool call already has a result", () => {
    mockAllWorkflows = [{ id: "wf-child-1", state: WorkflowState.ACTIVE, stopReason: WorkflowStopReason.UNSPECIFIED, children: [] }];

    render(
      <ToolExecution
        toolCall={{
          id: "toolu_spawn_1",
          name: "spawn",
          input: { title: "reviewer" },
          finished: true,
          durableStatus: ToolCallStatus.COMPLETED,
          childWorkflowId: "wf-child-1",
        }}
        toolResult={{ name: "spawn", content: "Spawned agent_id: wf-child-1", is_error: false }}
        chatId="chat-1"
      />,
    );

    expect(screen.getByText("Executing...")).toBeInTheDocument();
    expect(screen.queryByText("Completed")).not.toBeInTheDocument();
  });

  it("renders completed for a spawn whose child workflow has completed", () => {
    mockAllWorkflows = [{ id: "wf-child-2", state: WorkflowState.STOPPED, stopReason: WorkflowStopReason.COMPLETED, children: [] }];

    render(
      <ToolExecution
        toolCall={{
          id: "toolu_spawn_2",
          name: "spawn",
          input: { title: "reviewer" },
          finished: true,
          durableStatus: ToolCallStatus.COMPLETED,
          childWorkflowId: "wf-child-2",
        }}
        toolResult={{ name: "spawn", content: "Spawned agent_id: wf-child-2", is_error: false }}
        chatId="chat-1"
      />,
    );

    expect(screen.getByText("Completed")).toBeInTheDocument();
  });

  it("treats a spawn with no matching child workflow row yet (just dispatched) as executing", () => {
    mockAllWorkflows = [];

    render(
      <ToolExecution
        toolCall={{
          id: "toolu_spawn_3",
          name: "spawn",
          input: { title: "reviewer" },
          finished: true,
          durableStatus: ToolCallStatus.COMPLETED,
          childWorkflowId: "wf-child-not-yet-created",
        }}
        toolResult={{ name: "spawn", content: "Spawned agent_id: wf-child-not-yet-created", is_error: false }}
        chatId="chat-1"
      />,
    );

    expect(screen.getByText("Executing...")).toBeInTheDocument();
    expect(screen.queryByText("Completed")).not.toBeInTheDocument();
  });

  // An agent whose run failed stopped on an error and is resumable by a
  // message: it reads as stopped, not as a warning that ended it.
  it("renders stopped for a spawn whose child workflow stopped on an error", () => {
    mockAllWorkflows = [{ id: "wf-child-4", state: WorkflowState.STOPPED, stopReason: WorkflowStopReason.FAILED, children: [] }];

    render(
      <ToolExecution
        toolCall={{
          id: "toolu_spawn_4",
          name: "spawn",
          input: { title: "reviewer" },
          finished: true,
          durableStatus: ToolCallStatus.FAILED,
          childWorkflowId: "wf-child-4",
        }}
        toolResult={{ name: "spawn", content: "Spawned agent_id: wf-child-4", is_error: false }}
        chatId="chat-1"
      />,
    );

    expect(screen.getByText("Stopped")).toBeInTheDocument();
    expect(screen.queryByText("Warning")).not.toBeInTheDocument();
  });
});
