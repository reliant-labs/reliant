// Copyright (c) 2025 Reliant Labs

/**
 * Run detail, driven by the launch event (GetLaunchEvent):
 *
 *  - an agent-started run names and links its parent chat, and falls back to
 *    "Started by an agent" when the parent is gone or not the caller's;
 *  - "Re-run" (it uses the current definition) opens the Run… dialog prefilled with what
 *    the run was started with, and submitting it calls StartChat with those
 *    inputs, then opens the new (attended) chat in its project;
 *  - "Fire trigger now" fires the run's automation;
 *  - a chat from before launch events renders without errors, and offers no
 *    re-run it could not fill in.
 *
 * The RPC client is the boundary. loadRunContext (store wiring) and the
 * transcript are stubbed; everything between them and the wire is real.
 */

import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";
import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import { serviceHandlers } from "@/test/serviceTransport";
import { queryClient as presetQueryClient } from "@/lib/query-client";
import { act, cleanup, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";

import {
  ChatActivity,
  ChatSchema,
  ContentBlockSchema,
  ContentBlockType,
  GetChatResponseSchema,
  ListMessagesResponseSchema,
  MessageRole,
  MessageSchema,
  StartChatResponseSchema,
  WorkflowState,
  WorkflowStopReason,
  type Chat as ProtoChat,
} from "@/gen/reliant/v1/chat_pb";
import {
  FireTriggerResponseSchema,
  GetLaunchEventResponseSchema,
  ListTriggersResponseSchema,
  ScheduleSourceSchema,
  TriggerEventKind,
  TriggerEventSchema,
  TriggerSchema,
} from "@/gen/reliant/v1/trigger_pb";
import { DaemonInfoSchema, DaemonStatus } from "@/gen/reliant/v1/daemon_registry_pb";
import {
  WORKFLOW_LIST,
  getWorkflowByName,
  presetsResponse,
  worktreesResponse,
} from "../../workflow/run/__tests__/runFormFixtures";
import { useActivityStore } from "@/store/activityStore";
import { renderRunsAt } from "./runTestUtils";

const rpc = vi.hoisted(() => ({
  getChat: vi.fn(),
  startChat: vi.fn(),
  listMessages: vi.fn(),
  getLaunchEvent: vi.fn(),
  listTriggers: vi.fn(),
  fireTrigger: vi.fn(),
  listRuns: vi.fn(),
  listWorkflows: vi.fn(),
  getWorkflow: vi.fn(),
  listPresetsForWorkflow: vi.fn(),
  getDefaultPresetsBatch: vi.fn(),
  listWorktrees: vi.fn(),
  listDaemons: vi.fn(),
  listProjectDaemons: vi.fn(),
}));

// PresetService, RunService, the launch event and the seed-prompt read are
// reached through connectClient (the generated hooks), so they are answered
// at the transport by the same fakes. Integration events are named from the
// catalog's trigger types; none here.
beforeEach(() => {
  setTransport(mockTransport({
      "ChatService.GetChat": (req: unknown) => rpc.getChat(req as never),
      "ChatService.StartChat": (req: unknown) => rpc.startChat(req as never),
      // The run form lists workspaces through the generated WorktreeService hooks.
      ...serviceHandlers("WorktreeService", { listWorktrees: rpc.listWorktrees }),
      ...serviceHandlers("WorkflowService", { listWorkflows: rpc.listWorkflows, getWorkflow: rpc.getWorkflow }),
      ...serviceHandlers("PresetService", {
      listPresetsForWorkflow: rpc.listPresetsForWorkflow,
      getDefaultPresetsBatch: rpc.getDefaultPresetsBatch,
    }),
      ...serviceHandlers("RunService", { listRuns: rpc.listRuns }),
      ...serviceHandlers("TriggerService", { getLaunchEvent: rpc.getLaunchEvent, listTriggers: rpc.listTriggers, fireTrigger: rpc.fireTrigger }),
      ...serviceHandlers("ChatService", { listMessages: rpc.listMessages }),
      "CatalogService.SearchCatalog": { response: {} },
      "ChatService.AdoptChat": { response: {} },
      ...serviceHandlers("ProjectService", { listProjectDaemons: rpc.listProjectDaemons }),
      ...serviceHandlers("DaemonRegistryService", { listDaemons: rpc.listDaemons }),
    }));
});
afterEach(() => {
  // Unmount BEFORE the transport goes. Testing Library's own cleanup is an
  // afterEach registered at import, so it runs after this one: until then the
  // run detail is still mounted, and a GetChat its detail query starts in that
  // window (late under load) went to the real network and failed the test
  // ("This test made a real network request … ChatService/GetChat").
  cleanup();
  closeAutomationDialog();
  setTransport(null);
  // The preset reads are cached in the app's query client; no test may see
  // another's answers.
  presetQueryClient.clear();
});

// The run's chat is "loaded" straight from GetChat; the stores the real
// loader drives are not under test here.
const loadRunContext = vi.hoisted(() => vi.fn());
vi.mock("../loadRunContext", () => ({
  loadRunContext,
  RunProjectUnavailableError: class extends Error {},
}));
vi.mock("../../Chat/ChatContainer", () => ({
  ChatContainer: () => <div data-testid="transcript" />,
}));
vi.mock("../MachineStatus", () => ({ RunMachineBanner: () => null }));
vi.mock("@/store/globalUpdatesStore", () => ({
  useGlobalUpdatesStore: { getState: () => ({ connect: vi.fn(), lastSequence: 1 }) },
}));
vi.mock("@/store/chatStore", async (original) => {
  const actual = await original<typeof import("@/store/chatStore")>();
  actual.useChatStore.setState({ hasLoaded: true, checkChatStatus: async () => {} });
  return actual;
});

import { RunDetail } from "../RunDetailPage";
import { AutomationDialogHost } from "../../Automations/dialog/AutomationDialogHost";
import { closeAutomationDialog } from "../../Automations/dialog/openAutomationDialog";

function protoChat(overrides: Partial<Omit<ProtoChat, "$typeName">> = {}) {
  return create(ChatSchema, {
    id: "chat-1",
    title: "Nightly triage · 2026-10-06 09:00",
    projectId: "proj-1",
    worktreeId: "wt-1",
    activeDaemonId: "daemon-1",
    workflowName: "triage",
    workflowState: WorkflowState.STOPPED,
    workflowStopReason: WorkflowStopReason.FAILED,
    createdAt: new Date(Date.now() - 60_000).toISOString(),
    launchKind: "schedule",
    triggerId: "trig-1",
    ...overrides,
  });
}

function chatOf(proto: ReturnType<typeof protoChat>) {
  const { $typeName: _, ...chat } = proto;
  return chat;
}

function scheduleLaunch(recordedPrompt?: string) {
  return create(GetLaunchEventResponseSchema, {
    event: create(TriggerEventSchema, {
      kind: TriggerEventKind.SCHEDULE,
      triggerId: "trig-1",
      occurredAt: "2026-10-06T08:00:00Z",
      chatId: "chat-1",
      payload: {
        scheduled_for: "2026-10-06T08:00:00Z",
        trigger_name: "Nightly triage",
        manual: false,
        start: {
          workflow: "triage",
          presets: { "": "careful" },
          params: { depth: 4, label: "bug", review: { strictness: "high" } },
          ...(recordedPrompt === undefined ? {} : { prompt: recordedPrompt }),
        },
      },
    }),
  });
}

function seedMessages(chatId: string, prompt: string) {
  return create(ListMessagesResponseSchema, {
    messages: [
      create(MessageSchema, {
        id: "sys",
        chatId,
        seq: 0n,
        role: MessageRole.SYSTEM,
        contentBlocks: [create(ContentBlockSchema, { type: ContentBlockType.TEXT, content: "No human is watching" })],
      }),
      create(MessageSchema, {
        id: "user",
        chatId,
        seq: 1n,
        role: MessageRole.USER,
        contentBlocks: [create(ContentBlockSchema, { type: ContentBlockType.TEXT, content: prompt })],
      }),
    ],
  });
}

function useChat(proto: ReturnType<typeof protoChat>, others: Record<string, ReturnType<typeof protoChat>> = {}) {
  loadRunContext.mockResolvedValue(chatOf(proto));
  rpc.getChat.mockImplementation(async ({ chatId }: { chatId: string }) => {
    if (chatId === proto.id) return create(GetChatResponseSchema, { chat: proto });
    const other = others[chatId];
    if (other) return create(GetChatResponseSchema, { chat: other });
    throw new ConnectError("chat not found", Code.NotFound);
  });
}

describe("run detail: launch event", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    rpc.listTriggers.mockResolvedValue(
      create(ListTriggersResponseSchema, {
        triggers: [
          create(TriggerSchema, {
            id: "trig-1",
            name: "Nightly triage",
            projectId: "proj-1",
            source: {
              case: "schedule",
              value: create(ScheduleSourceSchema, { cron: ["0 9 * * *"], timezone: "Europe/London" }),
            },
          }),
        ],
      }),
    );
    rpc.listRuns.mockResolvedValue({ runs: [], nextPageToken: "" });
    rpc.listMessages.mockImplementation(async ({ chatId }: { chatId: string }) =>
      seedMessages(chatId, "Triage the new issues"),
    );
    rpc.listWorkflows.mockResolvedValue(WORKFLOW_LIST);
    rpc.getWorkflow.mockImplementation(async (request: { name: string }) => getWorkflowByName(request));
    rpc.listPresetsForWorkflow.mockResolvedValue(presetsResponse());
    rpc.getDefaultPresetsBatch.mockResolvedValue({ presetsByWorkflow: {} });
    rpc.listWorktrees.mockImplementation(async (request: { projectId: string }) =>
      worktreesResponse(request.projectId),
    );
    rpc.listDaemons.mockResolvedValue({
      daemons: [create(DaemonInfoSchema, { daemonId: "daemon-1", hostname: "laptop", status: DaemonStatus.ACTIVE })],
    });
    rpc.listProjectDaemons.mockResolvedValue({ projectDaemons: [] });
    rpc.startChat.mockResolvedValue(
      create(StartChatResponseSchema, {
        chat: create(ChatSchema, { id: "chat-new", projectId: "proj-1", title: "Re-run" }),
        workflowId: "wf-new",
        runId: "run-new",
      }),
    );
    rpc.fireTrigger.mockResolvedValue(create(FireTriggerResponseSchema, { fireWorkflowId: "fire-1" }));
  });

  it("an agent-started run names its parent chat and links to it", async () => {
    useChat(protoChat({ launchKind: "agent.start_run", triggerId: undefined }), {
      "parent-1": protoChat({ id: "parent-1", title: "Refactor auth", launchKind: "chat.start" }),
    });
    rpc.getLaunchEvent.mockResolvedValue(
      create(GetLaunchEventResponseSchema, {
        event: create(TriggerEventSchema, {
          kind: TriggerEventKind.AGENT_START_RUN,
          payload: { parent_chat_id: "parent-1", start: { workflow: "triage", presets: {}, params: {} } },
        }),
      }),
    );
    renderRunsAt(<RunDetail chatId="chat-1" />, "/workflows/runs/chat-1");

    const line = await screen.findByTestId("run-started-by");
    await waitFor(() => expect(line).toHaveTextContent("Started by an agent in Refactor auth"));
    const links = screen.getAllByRole("link", { name: "Refactor auth" });
    expect(links.length).toBeGreaterThan(0);
    for (const link of links) expect(link).toHaveAttribute("href", "/workflows/runs/parent-1");
  });

  it("falls back to 'Started by an agent' when the parent is gone or not the caller's", async () => {
    useChat(protoChat({ launchKind: "agent.start_run", triggerId: undefined }));
    rpc.getLaunchEvent.mockResolvedValue(
      create(GetLaunchEventResponseSchema, {
        event: create(TriggerEventSchema, {
          kind: TriggerEventKind.AGENT_START_RUN,
          payload: { parent_chat_id: "someone-elses-chat" },
        }),
      }),
    );
    renderRunsAt(<RunDetail chatId="chat-1" />, "/workflows/runs/chat-1");

    await screen.findByTestId("trigger-card");
    expect(screen.getByTestId("run-started-by")).toHaveTextContent(/^Started by an agent$/);
    expect(rpc.getChat).toHaveBeenCalledWith(expect.objectContaining({ chatId: "someone-elses-chat" }));
    expect(screen.queryByRole("link", { name: /another run/ })).not.toBeInTheDocument();
  });

  it("Re-run prefers the prompt the launch recorded over the transcript's first message", async () => {
    const user = userEvent.setup();
    useChat(protoChat());
    rpc.getLaunchEvent.mockResolvedValue(scheduleLaunch("The recorded prompt"));
    renderRunsAt(<RunDetail chatId="chat-1" />, "/workflows/runs/chat-1");

    await user.click(await screen.findByRole("button", { name: "Re-run" }));
    await screen.findByRole("form", { name: "Re-run (current definition)" });
    expect(screen.getByLabelText("Message")).toHaveValue("The recorded prompt");
  });

  it("Re-run (current definition) prefills the Run… dialog and starts an attended chat with the recorded inputs", async () => {
    const user = userEvent.setup();
    useChat(protoChat());
    rpc.getLaunchEvent.mockResolvedValue(scheduleLaunch());
    const { router } = renderRunsAt(<RunDetail chatId="chat-1" />, "/workflows/runs/chat-1");

    // The card shows the slot in the automation's timezone once the event loads.
    expect(await screen.findByTestId("trigger-card")).toHaveTextContent(
      "Scheduled for Tue 6 Oct, 09:00 (Europe/London) by Nightly triage",
    );

    const rerun = await screen.findByRole("button", { name: "Re-run" });
    await user.click(rerun);

    const dialog = await screen.findByRole("form", { name: "Re-run (current definition)" });
    expect(dialog).toBeInTheDocument();
    expect(screen.getByLabelText("Message")).toHaveValue("Triage the new issues");
    await waitFor(() => expect(screen.getByLabelText("Depth")).toHaveValue(4));
    expect(screen.getByLabelText("Label")).toHaveValue("bug");
    expect(screen.getByLabelText("Strictness")).toHaveValue("high");
    await waitFor(() => expect(screen.getByLabelText("Workspace")).toHaveValue("wt-1"));
    await waitFor(() => expect(screen.getByLabelText("Runs on")).toHaveValue("daemon-1"));

    // The dialog's own Re-run, not the header's that opened it.
    await user.click(screen.getAllByRole("button", { name: "Re-run" }).at(-1)!);

    await waitFor(() => expect(rpc.startChat).toHaveBeenCalledTimes(1));
    const request = rpc.startChat.mock.calls[0]![0];
    expect(request).toMatchObject({
      projectId: "proj-1",
      worktreeId: "wt-1",
      daemonId: "daemon-1",
      workflow: "triage",
      selectedPresets: { "": "careful" },
    });
    expect(request.messages[0].content).toBe("Triage the new issues");
    expect(request.workflowParams.depth.kind).toEqual({ case: "numberValue", value: 4 });
    expect(request.workflowParams.label.kind).toEqual({ case: "stringValue", value: "bug" });
    expect(request.workflowParams.review.kind.value.fields.strictness.kind).toEqual({
      case: "stringValue",
      value: "high",
    });

    // Attended: the new chat opens as a chat in its project, not in Runs.
    await waitFor(() => expect(loadRunContext).toHaveBeenCalledWith("chat-new"));
    await waitFor(() => expect(router.state.location.pathname).toBe("/project/proj-1"));
  });

  it("Run this on a schedule opens the real unified form with the run's prompt, inputs and machine", async () => {
    useChat(protoChat({ launchKind: "chat.start", triggerId: undefined, workflowStopReason: WorkflowStopReason.COMPLETED }));
    rpc.getLaunchEvent.mockResolvedValue(scheduleLaunch("The successful prompt"));
    renderRunsAt(<><RunDetail chatId="chat-1" /><AutomationDialogHost /></>, "/workflows/runs/chat-1");
    await userEvent.click(await screen.findByRole("button", { name: "Run this on a schedule" }));
    expect(await screen.findByRole("form", { name: "New automation" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "When" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Do" })).toBeInTheDocument();
    expect(screen.getByLabelText("What should it do?")).toHaveValue("The successful prompt");
    expect(screen.queryByLabelText("Workflow")).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: /Workflow settings/ }));
    await waitFor(() => expect(screen.getByLabelText("Depth")).toHaveValue(4));
    expect(screen.getByLabelText("Label")).toHaveValue("bug");
    expect(screen.getByLabelText("Strictness")).toHaveValue("high");
    expect(screen.getByLabelText("Runs on")).toHaveValue("daemon-1");
    expect(rpc.startChat).not.toHaveBeenCalled();
    expect(rpc.fireTrigger).not.toHaveBeenCalled();
  });

  it("Fire trigger now fires the run's automation", async () => {
    const user = userEvent.setup();
    useChat(protoChat());
    rpc.getLaunchEvent.mockResolvedValue(scheduleLaunch());
    renderRunsAt(<RunDetail chatId="chat-1" />, "/workflows/runs/chat-1");

    await user.click(await screen.findByRole("button", { name: "Fire trigger now" }));
    await waitFor(() => expect(rpc.fireTrigger).toHaveBeenCalledTimes(1));
    expect(rpc.fireTrigger.mock.calls[0]![0]).toMatchObject({ id: "trig-1" });
    expect(rpc.startChat).not.toHaveBeenCalled();
  });

  // FireTrigger fires every kind of automation, so a webhook's run offers the
  // same "Fire trigger now" a schedule's does.
  it("Fire trigger now fires a webhook-launched run's automation too", async () => {
    const user = userEvent.setup();
    useChat(protoChat({ launchKind: "webhook" }));
    rpc.getLaunchEvent.mockResolvedValue(create(GetLaunchEventResponseSchema, {}));
    renderRunsAt(<RunDetail chatId="chat-1" />, "/workflows/runs/chat-1");

    await user.click(await screen.findByRole("button", { name: "Fire trigger now" }));
    await waitFor(() => expect(rpc.fireTrigger).toHaveBeenCalledTimes(1));
    expect(rpc.fireTrigger.mock.calls[0]![0]).toMatchObject({ id: "trig-1" });
  });

  it("an attended run offers no Fire trigger now", async () => {
    useChat(protoChat({ launchKind: "chat.start", triggerId: undefined }));
    rpc.getLaunchEvent.mockResolvedValue(create(GetLaunchEventResponseSchema, {}));
    renderRunsAt(<RunDetail chatId="chat-1" />, "/workflows/runs/chat-1");

    await screen.findByTestId("transcript");
    expect(screen.queryByRole("button", { name: "Fire trigger now" })).not.toBeInTheDocument();
  });

  it("an old chat with no launch event renders without errors and offers no re-run", async () => {
    const consoleError = vi.spyOn(console, "error");
    useChat(protoChat());
    rpc.getLaunchEvent.mockResolvedValue(create(GetLaunchEventResponseSchema, {}));
    renderRunsAt(<RunDetail chatId="chat-1" />, "/workflows/runs/chat-1");

    await screen.findByTestId("transcript");
    const card = await screen.findByTestId("trigger-card");
    expect(card).toHaveTextContent("Scheduled by Nightly triage");
    expect(card).not.toHaveTextContent("Scheduled for");
    expect(screen.queryByRole("button", { name: "Re-run" })).not.toBeInTheDocument();
    // Nothing it cannot fill in is fetched.
    expect(rpc.listMessages).not.toHaveBeenCalled();
    expect(consoleError).not.toHaveBeenCalled();
    consoleError.mockRestore();
  });

  it.each([
    ["a run that is already a chat", { launchKind: "chat.start" }, "Open chat"],
    ["an automation run, once adopted", {}, "Open as chat"],
  ])("opens the chat itself, not its project's new-chat page: %s", async (_name, overrides, button) => {
    const chat = protoChat(overrides);
    useChat(chat);
    rpc.getLaunchEvent.mockResolvedValue(scheduleLaunch("Triage the new issues"));
    const user = userEvent.setup();
    const navigated: string[] = [];
    (globalThis as { __RELIANT_ROUTER?: unknown }).__RELIANT_ROUTER = {
      latestLocation: { pathname: "/workflows/runs/chat-1" },
      navigate: async ({ href }: { href: string }) => void navigated.push(href),
    };
    onTestFinished(() => void delete (globalThis as { __RELIANT_ROUTER?: unknown }).__RELIANT_ROUTER);

    renderRunsAt(<RunDetail chatId="chat-1" />, "/workflows/runs/chat-1");
    await user.click(await screen.findByRole("button", { name: button }));

    await waitFor(() => expect(navigated).toEqual(["/c/chat-1"]));
  });

  it("re-reads the run when its activity moves, so a finished run stops saying Running", async () => {
    useChat(protoChat({ workflowState: WorkflowState.ACTIVE, workflowStopReason: WorkflowStopReason.UNSPECIFIED, activity: ChatActivity.RUNNING }));
    rpc.getLaunchEvent.mockResolvedValue(scheduleLaunch("Triage the new issues"));
    onTestFinished(() => useActivityStore.getState().removeActivity("chat-1"));
    renderRunsAt(<RunDetail chatId="chat-1" />, "/workflows/runs/chat-1");
    await screen.findByRole("button", { name: "Pause" });

    // The stream says only that the activity moved.
    useChat(protoChat({ workflowStopReason: WorkflowStopReason.COMPLETED, activity: ChatActivity.IDLE }));
    act(() => useActivityStore.getState().applyStreamActivity("chat-1", ChatActivity.IDLE, 5));

    await waitFor(() => expect(screen.queryByRole("button", { name: "Pause" })).not.toBeInTheDocument());
    expect(screen.getByText("Completed")).toBeInTheDocument();
  });
});
