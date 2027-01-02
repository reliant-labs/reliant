import { afterEach, expect, it, jest } from "@jest/globals";
import { create as createMessage } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { act, create } from "react-test-renderer";
import { FlatList, Modal, StyleSheet, Text, TextInput, View } from "react-native";
import { Action } from "../src/components/action";
import { Conversation, type TranscriptNavigation } from "../src/components/conversation";
import { WorkActivityFold, WorkActivityRow } from "../src/components/work-activity";
import { ActiveSpawnRoster, SpawnActivityRow } from "../src/components/spawn-activity";
import { ComposerOptions } from "../src/components/composer-options";
import { InputSchema } from "../src/gen/reliant/v1/workflow_v2_pb";
import { ChatRunningIndicator } from "../src/components/chat-running-indicator";
import { ChatActions } from "../src/components/chat-actions";
import { ChatSheet } from "../src/components/chat-sheet";
import { NativeIconButton } from "../src/components/native-icon";
import {
  ChatActivity,
  AgentMessageKind,
  ChatAccessLevel,
  ChatSelectionSchema,
  ContentBlockType,
  MessageRole,
  ToolCallStatus,
  type Chat,
} from "../src/gen/reliant/v1/chat_pb";

const mockChat = { id: "chat", activity: ChatActivity.IDLE } as Chat;
let mockMeta: Chat | undefined = mockChat;
let mockPlaceholder = false;
let mockStatusError: Error | undefined;
let mockStreamError: string | undefined;
let mockConnection: "connected" | "error" = "connected";
let mockWaits: unknown[] = [];
let mockWaitEnabled = false;
let mockDefinition: any = undefined;
let mockDefinitionError = false;
const mockRefetch = jest.fn();
const mockReconnect = jest.fn();
const mockStarted = jest.fn();
const mockClosed = jest.fn();
const mockSend = jest.fn(async (_text: string, _options: unknown) => ({ queued: false }));
const mockClear = jest.fn();
const mockLoadOlder = jest.fn(async () => {});
const mockPause = jest.fn(async (_args: { chatId: string }) => ({ success: true }));
const mockDismissUnread = jest.fn();
jest.mock("../src/lib/use-dismiss-unread", () => ({
  useDismissUnread: (chatId: string, showing: boolean) => mockDismissUnread(chatId, showing),
}));
let mockAttachmentIds = ["attachment"];
let mockLargeText = false;
jest.mock("../src/lib/large-text", () => ({ useLargeText: () => mockLargeText }));
const mockState = {
  chatId: "chat",
  pagination: { hasMore: false },
  streaming: {},
  threads: [],
  workflowStatus: {},
  toolCalls: new Map(),
  toolResults: {},
  pendingQuestions: [] as any[],
  asyncQuestions: [] as any[],
  approvals: [] as any[],
  errors: [],
  messages: [
    {
      id: "tool-only",
      role: MessageRole.ASSISTANT,
      attachments: [],
      contentBlocks: [
        {
          type: ContentBlockType.TOOL_CALL,
          toolCallId: "call",
          toolName: "Search files",
          toolCallStatus: ToolCallStatus.COMPLETED,
        },
      ],
    },
    {
      id: "reply",
      role: MessageRole.ASSISTANT,
      attachments: [],
      contentBlocks: [{ type: ContentBlockType.TEXT, content: "Found the relevant files." }],
    },
  ],
};
jest.mock("@tanstack/react-query", () => {
  const client = { invalidateQueries: async () => {}, cancelQueries: async () => {} };
  return {
    useQuery: ({ queryKey, enabled }: { queryKey: string[]; enabled?: boolean }) =>
      queryKey[0] === "chat-waits-snapshot"
        ? (mockWaitEnabled = !!enabled, { data: { waits: mockWaits } })
        : queryKey[0] === "chat-detail"
        ? {
            data: mockMeta,
            isPlaceholderData: mockPlaceholder,
            isError: !!mockStatusError,
            error: mockStatusError,
            refetch: mockRefetch,
          }
        : queryKey[0] === "composer-workflow"
          ? { data: mockDefinition, isError: mockDefinitionError }
          : { data: undefined },
    useQueryClient: () => client,
  };
});
jest.mock("@reliantlabs/sdk/client", () => ({
  FAILED_SEND_PREFIX: "failed:",
  isLocalOnlyMessageId: (id: string) => id.startsWith("failed:"),
}));
jest.mock("expo-clipboard", () => ({ setStringAsync: async () => true }));
jest.mock("../src/lib/connect", () => ({ connectClient: () => ({}) }));
jest.mock("../src/lib/chats", () => ({
  chats: { pauseChat: (args: { chatId: string }) => mockPause(args) },
  openConversation: () => ({
    start: () => {
      mockStarted();
      return {
        chatId: "chat",
        close: mockClosed,
        send: mockSend,
        loadOlder: mockLoadOlder,
        subscribe: () => () => {},
        getState: () => mockState,
        getConnectionStatus: () => mockConnection,
        getError: () => mockStreamError,
        canReconnect: () => mockConnection === "error",
        reconnect: mockReconnect,
      };
    },
  }),
}));
jest.mock("../src/lib/use-attachments", () => ({
  useAttachments: () => ({
    attachmentIds: mockAttachmentIds,
    attachments: [],
    retain: jest.fn(),
    clear: mockClear,
  }),
}));
jest.mock("../src/components/attachment-controls", () => ({
  AttachmentControls: () => null,
  useAttachmentPicker: () => () => {},
}));
jest.mock("../src/components/composer-options", () => ({
  ComposerOptions: ({ children }: { children: React.ReactNode }) => children,
}));
jest.mock("react-native-safe-area-context", () => ({
  SafeAreaProvider: ({ children }: { children: React.ReactNode }) => children,
  SafeAreaView: ({ children }: { children: React.ReactNode }) => children,
}));

afterEach(() => {
  mockConnection = "connected";
  mockStreamError = undefined;
  mockStatusError = undefined;
  mockDefinition = undefined;
  mockDefinitionError = false;
  mockRefetch.mockClear();
  mockLoadOlder.mockClear();
  mockState.pagination.hasMore = false;
});

/** The end a transcript goes to is the native scroll view's, not FlatList's estimate of it. */
function mockNativeEnd(list: unknown) {
  const native = { scrollToEnd: jest.fn() };
  (list as { getNativeScrollRef: () => unknown }).getNativeScrollRef = () => native;
  return native;
}

it("filters stale scalar edits on schema shrink and definition failure before a fresh send", async () => {
  const number = (max: number) => createMessage(InputSchema, { type: "number", config: { case: "numberInput", value: { max } } });
  mockDefinition = { workflow: { inputs: { count: number(10), other: number(10) } } };
  mockMeta = { ...mockChat, projectId: "p", workflowName: "agent", selectedPresets: { "": "old", nested: "keep" } } as Chat;
  mockSend.mockClear();
  let tree!: ReturnType<typeof create>;
  try {
    await act(async () => { tree = create(<Conversation chat={mockChat} />); });
    const options = () => tree.root.findByType(ComposerOptions).props;
    const stale = options().onScalarChange;
    await act(async () => { stale("count", 8); stale("other", 2); });
    mockDefinition = { workflow: { inputs: { count: number(5) } } };
    await act(async () => tree.update(<Conversation chat={mockChat} />));
    await act(async () => stale("other", 4));
    expect(options().scalarDraft).toEqual({});
    await act(async () => options().onScalarChange("count", 4));
    mockDefinitionError = true;
    await act(async () => tree.update(<Conversation chat={mockChat} />));
    await act(async () => tree.root.findByType(TextInput).props.onChangeText("Hello"));
    await act(async () => tree.root.findAllByType(NativeIconButton).find((node) => node.props.label === "Send message")!.props.onPress());
    expect(mockSend.mock.calls[0][1]).toEqual({ attachments: ["attachment"], workflowParams: undefined, selectedPresets: undefined });
  } finally {
    if (tree) await act(async () => tree.unmount());
    mockMeta = mockChat;
  }
});

it("retains a compatible retry snapshot and omits presets for scalar and mode changes", async () => {
  const number = createMessage(InputSchema, { type: "number", config: { case: "numberInput", value: { max: 10 } } });
  mockDefinition = { workflow: { inputs: { count: number } } };
  mockMeta = { ...mockChat, projectId: "p", workflowName: "agent", selectedPresets: { "": "old", nested: "keep" } } as Chat;
  mockSend.mockClear();
  mockSend.mockRejectedValueOnce(new Error("lost"));
  let tree!: ReturnType<typeof create>;
  try {
    await act(async () => { tree = create(<Conversation chat={mockChat} />); });
    const options = () => tree.root.findByType(ComposerOptions).props;
    const send = () => tree.root.findAllByType(NativeIconButton).find((node) => node.props.label === "Send message")!.props.onPress();
    await act(async () => options().onOptionsChange({ mode: "plan" }, { "": "old", nested: "keep" }, false));
    await act(async () => tree.root.findByType(TextInput).props.onChangeText("Hello"));
    await act(async () => { options().onScalarChange("count", 0); send(); });
    expect(mockSend.mock.calls[0][1]).toEqual({ attachments: ["attachment"], workflowParams: { mode: "plan", count: 0 }, selectedPresets: undefined });
    mockMeta = { ...mockMeta, selectedPresets: { "": "changed" } } as Chat;
    await act(async () => tree.update(<Conversation chat={mockChat} />));
    await act(async () => send());
    expect(mockSend.mock.calls[1]).toEqual(mockSend.mock.calls[0]);
  } finally {
    if (tree) await act(async () => tree.unmount());
    mockMeta = mockChat;
  }
});

it.each(["definition failure", "schema shrink", "workflow change"])(
  "retries the exact unresolved request after %s",
  async (refresh) => {
    const number = (max: number) => createMessage(InputSchema, {
      type: "number", config: { case: "numberInput", value: { max } },
    });
    mockDefinition = { workflow: { inputs: { count: number(10) } } };
    mockMeta = { ...mockChat, projectId: "p", workflowName: "agent" } as Chat;
    mockSend.mockClear();
    mockSend.mockRejectedValueOnce(new Error("response lost"));
    let tree!: ReturnType<typeof create>;
    try {
      await act(async () => { tree = create(<Conversation chat={mockChat} />); });
      const options = () => tree.root.findByType(ComposerOptions).props;
      const send = () => tree.root.findAllByType(NativeIconButton)
        .find((node) => node.props.label === "Send message")!.props.onPress();
      await act(async () => options().onScalarChange("count", 8));
      await act(async () => tree.root.findByType(TextInput).props.onChangeText("Hello"));
      await act(async () => send());
      expect(mockSend.mock.calls[0][1]).toEqual({
        attachments: ["attachment"], workflowParams: { count: 8 }, selectedPresets: undefined,
      });
      if (refresh === "definition failure") mockDefinitionError = true;
      else if (refresh === "schema shrink") {
        mockDefinition = { workflow: { inputs: { count: number(5) } } };
      } else mockMeta = { ...mockMeta, workflowName: "other" } as Chat;
      await act(async () => tree.update(<Conversation chat={mockChat} />));
      expect(options().scalarDraft).toEqual({});
      await act(async () => send());
      expect(mockSend.mock.calls[1]).toEqual(mockSend.mock.calls[0]);
    } finally {
      if (tree) await act(async () => tree.unmount());
      mockMeta = mockChat;
    }
  },
);

it("preserves nested presets and ordered scalar edits on explicit selection", async () => {
  const number = createMessage(InputSchema, { type: "number", config: { case: "numberInput", value: {} } });
  mockDefinition = { workflow: { inputs: { count: number } } };
  mockMeta = { ...mockChat, projectId: "p", workflowName: "agent", selectedPresets: { "": "old", nested: "keep" } } as Chat;
  mockSend.mockClear();
  let tree!: ReturnType<typeof create>;
  try {
    await act(async () => { tree = create(<Conversation chat={mockChat} />); });
    const options = () => tree.root.findByType(ComposerOptions).props;
    await act(async () => options().onScalarChange("count", 4));
    await act(async () => options().onOptionsChange({ count: 2 }, { "": "new", nested: "keep" }, false, ["count"]));
    expect(options().scalarDraft).toEqual({});
    await act(async () => options().onScalarChange("count", 0));
    await act(async () => options().onSelect({ path: ["model"], value: { id: "chosen" } }));
    await act(async () => tree.root.findByType(TextInput).props.onChangeText("Hello"));
    await act(async () => tree.root.findAllByType(NativeIconButton).find((node) => node.props.label === "Send message")!.props.onPress());
    expect(mockSend.mock.calls[0][1]).toEqual({ attachments: ["attachment"], workflowParams: { count: 0, model: { id: "chosen" } }, selectedPresets: { "": "new", nested: "keep" } });
  } finally {
    if (tree) await act(async () => tree.unmount());
    mockMeta = mockChat;
  }
});

it("retires callbacks after access loss and workflow A to B to A", async () => {
  const number = createMessage(InputSchema, { type: "number", config: { case: "numberInput", value: {} } });
  mockDefinition = { workflow: { inputs: { count: number } } };
  mockMeta = { ...mockChat, projectId: "p", workflowName: "a" } as Chat;
  let tree!: ReturnType<typeof create>;
  try {
    await act(async () => { tree = create(<Conversation chat={mockChat} />); });
    const options = () => tree.root.findByType(ComposerOptions).props;
    const stale = options().onScalarChange;
    await act(async () => stale("count", 3));
    mockMeta = { ...mockMeta, workflowName: "b" } as Chat;
    await act(async () => tree.update(<Conversation chat={mockChat} />));
    mockMeta = { ...mockMeta, workflowName: "a" } as Chat;
    await act(async () => tree.update(<Conversation chat={mockChat} />));
    await act(async () => stale("count", 4));
    expect(options().scalarDraft).toEqual({});
    const beforeAccessLoss = options().onScalarChange;
    mockMeta = { ...mockMeta, accessLevel: ChatAccessLevel.VIEW } as Chat;
    await act(async () => tree.update(<Conversation chat={mockChat} />));
    await act(async () => beforeAccessLoss("count", 5));
    expect(options().scalarDraft).toEqual({});
  } finally {
    if (tree) await act(async () => tree.unmount());
    mockMeta = mockChat;
  }
});

it("shows an owner wait in place without losing a draft or leaking a cached title", async () => {
  const original = mockState.messages;
  mockState.messages = [{ id: "wait-turn", role: MessageRole.ASSISTANT, attachments: [], contentBlocks: [
    { type: ContentBlockType.TEXT, content: "Before" },
    { type: ContentBlockType.TOOL_CALL, toolCallId: "call-wait", toolName: "wait_for", toolCallStatus: ToolCallStatus.COMPLETED },
    { type: ContentBlockType.TEXT, content: "After" },
  ] } as typeof mockState.messages[number]];
  mockWaits = [{ chatId: "chat", toolCallId: "call-wait", title: "Private condition", state: 1 }];
  let tree!: ReturnType<typeof create>;
  try {
    await act(async () => { tree = create(<Conversation chat={mockChat} />); });
    const list = () => tree.root.findByType(FlatList);
    expect(list().props.data.map((row: any) => row.wait ? row.wait.title : row.body)).toEqual(["Before", "Private condition", "After"]);
    expect(mockWaitEnabled).toBe(true);
    await act(async () => tree.root.findByType(TextInput).props.onChangeText("Keep draft"));
    mockWaits = [{ chatId: "chat", toolCallId: "call-wait", title: "Private condition", state: 3 }];
    await act(async () => tree.update(<Conversation chat={mockChat} />));
    expect(list().props.data[1].wait.status).toBe("Result delivered");
    expect(tree.root.findByType(TextInput).props.value).toBe("Keep draft");
    await act(async () => tree.update(<Conversation chat={mockChat} readOnly />));
    expect(mockWaitEnabled).toBe(false);
    expect(list().props.data[1].wait).toEqual({ title: "Wait", status: "Status unknown" });
  } finally {
    if (tree) await act(async () => tree.unmount());
    mockState.messages = original;
    mockWaits = [];
  }
});

it("renders an owner question in place and leaves answers and drafts in ChatActions", async () => {
  const original = mockState.messages;
  const metadata = JSON.stringify({ type: "ask_user", questions: [{ question: "Which branch?", options: [{ label: "Main" }] }] });
  mockState.messages = [{
    id: "question-turn", role: MessageRole.ASSISTANT, attachments: [],
    contentBlocks: [
      { type: ContentBlockType.TOOL_CALL, toolCallId: "before", toolName: "view", toolCallStatus: ToolCallStatus.COMPLETED },
      { type: ContentBlockType.TOOL_CALL, toolCallId: "question-call", toolName: "ask_user", toolCallStatus: ToolCallStatus.COMPLETED },
      { type: ContentBlockType.TOOL_CALL, toolCallId: "after", toolName: "edit", toolCallStatus: ToolCallStatus.COMPLETED },
    ],
  }];
  mockState.asyncQuestions = [{ question_id: "q", chat_id: "chat", tool_call_id: "question-call", status: "pending", async: true, metadata }];
  let tree!: ReturnType<typeof create>;
  try {
    await act(async () => { tree = create(<Conversation chat={mockChat} />); });
    const list = () => tree.root.findByType(FlatList);
    expect(list().props.data.map((row: any) => row.question ? "question" : "work")).toEqual(["work", "question", "work"]);
    expect(tree.root.findAllByType(Text).filter((node) => node.props.children === "Question for you · not blocking")).toHaveLength(1);
    expect(list().findAllByProps({ content: "Which branch?" })).toHaveLength(1);
    expect(tree.root.findAllByType(ChatActions)).toHaveLength(1);
    expect(tree.root.findAllByProps({ accessibilityLabel: "Send answer" })).toHaveLength(0);
    await act(async () => tree.root.findByType(TextInput).props.onChangeText("ordinary draft"));
    await act(async () => tree.root.findByProps({ accessibilityLabel: "Review pending items: 1 question" }).props.onPress());
    expect(tree.root.findAllByType(ChatActions)).toHaveLength(1);
    expect(tree.root.findAllByProps({ accessibilityLabel: "Send answer" }).length).toBeGreaterThan(0);
    await act(async () => tree.root.findByProps({ accessibilityLabel: "Your answer to Which branch?" }).props.onChangeText("feature"));
    await act(async () => tree.root.findByType(ChatSheet).props.onClose());
    expect(tree.root.findByType(TextInput).props.value).toBe("ordinary draft");
    await act(async () => tree.root.findByProps({ accessibilityLabel: "Review pending items: 1 question" }).props.onPress());
    expect(tree.root.findByProps({ accessibilityLabel: "Your answer to Which branch?" }).props.value).toBe("feature");
    await act(async () => tree.update(<Conversation chat={mockChat} readOnly />));
    expect(list().props.data.some((row: any) => row.question)).toBe(false);
    expect(list().findAllByProps({ content: "Which branch?" })).toHaveLength(0);
    expect(list().props.data[0].work.tools.map((tool: any) => tool.id)).toEqual(["before", "question-call", "after"]);
    mockMeta = { ...mockChat, viewerAccess: true } as Chat;
    await act(async () => tree.update(<Conversation chat={mockMeta!} />));
    expect(list().props.data.some((row: any) => row.question)).toBe(false);
    expect(tree.root.findAllByType(ChatActions)).toHaveLength(0);
    expect(list().findAllByProps({ content: "Which branch?" })).toHaveLength(0);
  } finally {
    if (tree) await act(async () => tree.unmount());
    mockState.messages = original;
    mockState.asyncQuestions = [];
    mockMeta = mockChat;
  }
});

it("marks a mail-only tail fold live and clears it after prose or termination", async () => {
  const original = mockState.messages;
  const mail = (id: string) => ({
    id,
    role: MessageRole.USER,
    attachments: [],
    sender: { threadId: "child", kind: AgentMessageKind.MESSAGE },
    contentBlocks: [{ type: ContentBlockType.TEXT, content: id }],
  });
  mockState.messages = [mail("one"), mail("two")];
  mockMeta = { ...mockChat, activity: ChatActivity.RUNNING } as Chat;
  let tree!: ReturnType<typeof create>;
  try {
    await act(async () => {
      tree = create(<Conversation chat={mockChat} />);
    });
    expect(tree.root.findByType(WorkActivityRow).props.isLive).toBe(true);
    expect(tree.root.findAllByType(ChatRunningIndicator)).toHaveLength(0);
    await act(async () => tree.unmount());
    mockState.messages = [
      ...mockState.messages,
      {
        id: "reply",
        role: MessageRole.ASSISTANT,
        attachments: [],
        contentBlocks: [{ type: ContentBlockType.TEXT, content: "Done" }],
      },
    ];
    await act(async () => {
      tree = create(<Conversation chat={mockChat} />);
    });
    expect(tree.root.findByType(WorkActivityRow).props.isLive).toBe(false);
    await act(async () => tree.unmount());
    mockState.messages = [mail("one"), mail("two")];
    mockMeta = mockChat;
    await act(async () => {
      tree = create(<Conversation chat={mockChat} />);
    });
    expect(tree.root.findByType(WorkActivityRow).props.isLive).toBe(false);
  } finally {
    if (tree) await act(async () => tree.unmount());
    mockState.messages = original;
    mockMeta = mockChat;
  }
});

it("offers older history even when the transcript is too short to scroll", async () => {
  mockState.pagination.hasMore = true;
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<Conversation chat={mockChat} />);
  });
  const header = tree.root.findAllByType(Action).find((node) => node.props.label === "Load older messages")!;
  expect(mockLoadOlder).not.toHaveBeenCalled();
  await act(async () => header.props.onPress());
  expect(mockLoadOlder).toHaveBeenCalledTimes(1);
  await act(async () => tree.unmount());
});

it("keeps a draft through live and status failures without displaying protocol errors", async () => {
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<Conversation chat={mockChat} />);
  });
  await act(async () => tree.root.findByType(TextInput).props.onChangeText("Keep this draft"));
  mockConnection = "error";
  mockStreamError = "[unknown] yield* delegate must have a .throw() method";
  mockStatusError = new ConnectError("Network request failed", Code.Unavailable);
  await act(async () => tree.update(<Conversation chat={mockChat} />));
  const texts = () => tree.root.findAllByType(Text).map((node) => node.props.children);
  expect(texts()).toContain("Reconnecting to chat…");
  expect(texts()).not.toContain(mockStreamError);
  expect(tree.root.findByType(TextInput).props.value).toBe("Keep this draft");
  expect(tree.root.findByType(TextInput).props.editable).toBe(false);
  const retryConnection = tree.root
    .findAllByType(Action)
    .find((row) => row.props.label === "Retry connection");
  expect(retryConnection).toBeDefined();
  const starts = mockStarted.mock.calls.length;
  const closes = mockClosed.mock.calls.length;
  const sends = mockSend.mock.calls.length;
  await act(async () => retryConnection!.props.onPress());
  expect(mockReconnect).toHaveBeenCalledTimes(1);
  expect(mockStarted).toHaveBeenCalledTimes(starts);
  expect(mockClosed).toHaveBeenCalledTimes(closes);
  expect(mockSend).toHaveBeenCalledTimes(sends);
  expect(tree.root.findByType(TextInput).props.value).toBe("Keep this draft");
  const retry = tree.root
    .findAllByType(Action)
    .find((row) => row.props.label === "Retry chat status");
  expect(retry).toBeDefined();
  await act(async () => retry!.props.onPress());
  expect(mockRefetch).toHaveBeenCalledTimes(1);
  mockConnection = "connected";
  mockStreamError = undefined;
  mockStatusError = undefined;
  await act(async () => tree.update(<Conversation chat={mockChat} />));
  expect(texts()).not.toContain("Reconnecting to chat…");
  expect(tree.root.findByType(TextInput).props.value).toBe("Keep this draft");
  expect(tree.root.findByType(TextInput).props.editable).toBe(true);
  act(() => tree.unmount());
});

it("distinguishes definitive access loss from a temporary chat status failure", async () => {
  mockStatusError = new ConnectError("Permission denied", Code.PermissionDenied);
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<Conversation chat={mockChat} />);
  });
  expect(tree.root.findAllByType(Text).map((node) => node.props.children)).toContain(
    "This chat is no longer available.",
  );
  expect(
    tree.root.findAllByType(Action).some((row) => row.props.label === "Retry chat status"),
  ).toBe(false);
  expect(tree.root.findAllByType(TextInput)).toHaveLength(0);
  expect(tree.root.findAllByType(FlatList)).toHaveLength(0);
  act(() => tree.unmount());
});

it("sends the selected model with attachments and hides options for viewers", async () => {
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<Conversation chat={mockChat} />);
  });
  await act(async () =>
    tree.root
      .findByType(ComposerOptions)
      .props.onSelect({ path: ["model"], value: { id: "chosen" } }),
  );
  await act(async () => tree.root.findAllByType(TextInput)[0].props.onChangeText("Hello"));
  await act(async () =>
    tree.root
      .findAllByType(NativeIconButton)
      .find((node) => node.props.label === "Send message")!
      .props.onPress(),
  );
  expect(mockSend).toHaveBeenCalledWith("Hello", {
    attachments: ["attachment"],
    workflowParams: { model: { id: "chosen" } },
  });
  await act(async () => tree.update(<Conversation chat={mockChat} readOnly />));
  expect(tree.root.findAllByType(ComposerOptions)).toHaveLength(0);
  mockMeta = { ...mockChat, viewerAccess: true } as Chat;
  await act(async () => tree.update(<Conversation chat={mockMeta!} />));
  expect(tree.root.findAllByType(ComposerOptions)).toHaveLength(0);
  act(() => tree.unmount());
  mockMeta = mockChat;
});

it("stacks the message field at large text without remounting it", async () => {
  mockMeta = mockChat;
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<Conversation chat={mockChat} />);
  });
  const field = () => tree.root.findByType(TextInput);
  const basis = () => StyleSheet.flatten(field().props.style).flexBasis;
  const mounted = field().instance;
  expect(basis()).toBeUndefined();
  await act(async () => field().props.onChangeText("unsent draft"));
  for (const large of [true, false]) {
    mockLargeText = large;
    await act(async () => tree.update(<Conversation chat={mockChat} />));
    expect(basis()).toBe(large ? "100%" : undefined);
    expect(field().props.value).toBe("unsent draft");
    expect(field().instance).toBe(mounted);
  }
  act(() => tree.unmount());
});

it("keeps Queue disabled beside Pause until the draft has content", async () => {
  mockAttachmentIds = [];
  mockMeta = { ...mockChat, activity: ChatActivity.RUNNING, workflowState: 0 } as Chat;
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<Conversation chat={mockChat} />);
  });
  const button = (label: string) =>
    tree.root.findAllByType(NativeIconButton).find((node) => node.props.label === label);
  expect(tree.root.findByType(ChatRunningIndicator).props.label).toBe("Thinking");
  const composer = tree.root.findByType(ComposerOptions);
  expect(composer.findAllByType(NativeIconButton).map((node) => node.props.label)).toEqual([
    "Pause agent",
    "Queue message for the agent’s next turn",
  ]);
  expect(button("Queue message for the agent’s next turn")!.props.disabled).toBe(true);
  await act(async () => tree.root.findByType(TextInput).props.onChangeText("  \n "));
  expect(button("Queue message for the agent’s next turn")!.props.disabled).toBe(true);
  await act(async () => tree.root.findByType(TextInput).props.onChangeText("Next thought"));
  expect(button("Queue message for the agent’s next turn")!.props.disabled).toBe(false);
  // A filled circle beside Send, never a bare glyph.
  const circles = button("Pause agent")!
    .findAllByType(View)
    .map((node) => StyleSheet.flatten(node.props.style))
    .filter((style) => style?.borderRadius === 18);
  expect(circles.length).toBeGreaterThan(0);
  expect(circles.map((style) => style.backgroundColor)).not.toContain("transparent");
  await act(async () => button("Pause agent")!.props.onPress());
  expect(mockPause).toHaveBeenCalledWith({ chatId: "chat" });
  expect(tree.root.findByType(TextInput).props.value).toBe("Next thought");
  act(() => tree.unmount());
  mockMeta = mockChat;
  mockAttachmentIds = ["attachment"];
});

it("keeps the grouped payload unchanged when metadata refreshes after an ambiguous send", async () => {
  mockSend.mockClear();
  mockSend.mockRejectedValueOnce(new Error("response lost"));
  mockMeta = {
    ...mockChat,
    selection: createMessage(ChatSelectionSchema, {
      workflowName: "agent",
      params: { agent: { mode: "plan" } },
    }),
  } as Chat;
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<Conversation chat={mockChat} />);
  });
  await act(async () =>
    tree.root
      .findByType(ComposerOptions)
      .props.onSelect({ path: ["agent", "model"], value: { id: "chosen" } }),
  );
  await act(async () => tree.root.findByType(TextInput).props.onChangeText("Hello"));
  const send = () =>
    tree.root
      .findAllByType(NativeIconButton)
      .find((node) => node.props.label === "Send message")!
      .props.onPress();
  await act(async () => send());
  mockMeta = {
    ...mockMeta,
    selection: { ...mockMeta.selection!, params: { agent: { mode: "auto" } } },
  } as Chat;
  await act(async () => tree.update(<Conversation chat={mockChat} />));
  mockSend.mockRejectedValueOnce(new Error("response lost again"));
  await act(async () => send());
  expect(mockSend).toHaveBeenCalledTimes(2);
  expect(mockSend.mock.calls[0]).toEqual(mockSend.mock.calls[1]);
  expect(mockSend.mock.calls[1][1]).toEqual({
    attachments: ["attachment"],
    workflowParams: { agent: { mode: "plan", model: { id: "chosen" } } },
  });
  await act(async () => tree.root.findByType(TextInput).props.onChangeText("Edited"));
  await act(async () => tree.root.findByType(TextInput).props.onChangeText("Hello"));
  await act(async () => send());
  expect(mockSend.mock.calls[2][1]).toEqual({
    attachments: ["attachment"],
    workflowParams: { agent: { mode: "auto", model: { id: "chosen" } } },
  });
  act(() => tree.unmount());
  mockMeta = mockChat;
});

it("disables configuration until authoritative metadata arrives", async () => {
  mockPlaceholder = true;
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<Conversation chat={mockChat} />);
  });
  expect(tree.root.findByType(ComposerOptions).props.canConfigure).toBe(false);
  expect(tree.root.findByType(ComposerOptions).props.disabled).toBe(false);
  mockPlaceholder = false;
  await act(async () => tree.update(<Conversation chat={mockChat} />));
  expect(tree.root.findByType(ComposerOptions).props.canConfigure).toBe(true);
  act(() => tree.unmount());
});

it("shows spawns to everyone and the roster to the owner, and handles terminal updates", async () => {
  const originalMessages = mockState.messages;
  const originalThreads = mockState.threads;
  const originalWorkflows = mockState.workflowStatus;
  const openThread = jest.fn();
  let tree!: ReturnType<typeof create>;
  try {
    mockState.messages = [
      {
        id: "parent",
        role: MessageRole.ASSISTANT,
        attachments: [],
        contentBlocks: [
          {
            type: ContentBlockType.TOOL_CALL,
            toolCallId: "s",
            toolName: "spawn",
            childWorkflowId: "child",
            input: '{"title":"Research"}',
          },
        ],
      },
    ] as unknown as typeof mockState.messages;
    mockState.threads = [
      {
        chat_id: "chat",
        thread: "child",
        origin: "spawn",
        title: "Research from its thread",
        status: "running",
        created_at: "2026-01-01T00:00:00Z",
      },
    ] as unknown as typeof mockState.threads;
    mockMeta = mockChat; // Parent is idle; child remains visible.
    await act(async () => {
      tree = create(<Conversation chat={mockChat} onOpenThread={openThread} />);
    });
    expect(tree.root.findByType(ActiveSpawnRoster).props.agents).toMatchObject([
      { name: "Research from its thread", status: "running" },
    ]);
    expect(tree.root.findAllByType(SpawnActivityRow).map((row) => row.props.spawn)).toContainEqual(
      expect.objectContaining({ name: "Research", status: "running" }),
    );

    mockState.workflowStatus = {
      child: { status: "completed", timestamp: "2026-01-01T00:01:00Z" },
    };
    await act(async () => tree.update(<Conversation chat={mockChat} onOpenThread={openThread} />));
    expect(tree.root.findByType(ActiveSpawnRoster).props.agents).toEqual([]);
    expect(tree.root.findAllByType(SpawnActivityRow).map((row) => row.props.spawn)).toContainEqual(
      expect.objectContaining({ name: "Research", status: "completed" }),
    );

    for (const accessLevel of [undefined, ChatAccessLevel.VIEW, ChatAccessLevel.REPLY]) {
      mockMeta = { ...mockChat, viewerAccess: true, accessLevel } as Chat;
      await act(async () => tree.update(<Conversation chat={mockMeta!} onOpenThread={openThread} />));
      // As on web: the row opens the agent's thread, the strip is the owner's.
      const row = tree.root.findByType(SpawnActivityRow);
      expect(row.props.spawn).toMatchObject({ id: "child", name: "Research from its thread" });
      row.props.onOpen({ id: "child", name: "Research" });
      expect(openThread).toHaveBeenLastCalledWith({ id: "child", name: "Research" });
      expect(tree.root.findAllByType(ActiveSpawnRoster)).toHaveLength(0);
      // Give each access level a fresh projection transition from owner.
      mockMeta = mockChat;
      await act(async () => tree.update(<Conversation chat={mockChat} onOpenThread={openThread} />));
    }
  } finally {
    if (tree) act(() => tree.unmount());
    mockState.messages = originalMessages;
    mockState.threads = originalThreads;
    mockState.workflowStatus = originalWorkflows;
    mockMeta = mockChat;
  }
});

it("publishes the jump to bottom, preserves the draft and resumes following", async () => {
  let navigation: TranscriptNavigation | null = null;
  const onNavigation = jest.fn((_id: string, value: TranscriptNavigation | null) => {
    navigation = value;
  });
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(
      <Conversation
        chat={mockChat}
        onTranscriptNavigationChange={onNavigation}
        transcriptJumpControls={<Text>Jump controls</Text>}
      />,
    );
  });
  const list = tree.root.findByType(FlatList);
  const instance = mockNativeEnd(list.instance);
  await act(async () => tree.root.findByType(TextInput).props.onChangeText("Draft"));
  expect(navigation!.canJumpToBottom).toBe(false);
  expect(
    tree.root.findAllByType(Text).some((node) => node.props.children === "Jump controls"),
  ).toBe(true);
  act(() => {
    const scroll = (y: number) => ({
      nativeEvent: {
        contentOffset: { y },
        contentSize: { height: 1000 },
        layoutMeasurement: { height: 300 },
      },
    });
    list.props.onScrollBeginDrag(scroll(700));
    list.props.onScroll(scroll(0));
  });
  expect(navigation!.canJumpToBottom).toBe(true);
  act(() => list.props.onContentSizeChange());
  expect(instance.scrollToEnd).not.toHaveBeenCalled();
  act(() => navigation!.jumpToBottom());
  expect(instance.scrollToEnd).toHaveBeenCalledTimes(1);
  expect(navigation!.canJumpToBottom).toBe(false);
  act(() => list.props.onContentSizeChange());
  expect(instance.scrollToEnd).toHaveBeenCalledTimes(2);
  expect(tree.root.findByType(TextInput).props.value).toBe("Draft");
  act(() => tree.unmount());
  expect(onNavigation).toHaveBeenLastCalledWith("chat", null);
});

it("is one line tall again once its draft is gone", async () => {
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<Conversation chat={mockChat} />);
  });
  const maxHeight = () =>
    StyleSheet.flatten(tree.root.findByType(TextInput).props.style).maxHeight as number;
  const empty = maxHeight();
  await act(async () => tree.root.findByType(TextInput).props.onChangeText("One\nTwo\nThree"));
  expect(maxHeight()).toBe(136);
  await act(async () => tree.root.findByType(TextInput).props.onChangeText(""));
  expect(maxHeight()).toBe(empty);
  expect(empty).toBeLessThan(88);
  act(() => tree.unmount());
});

it("stays at the end when the keyboard shortens the list, and only then", async () => {
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<Conversation chat={mockChat} bottomInset={34} />);
  });
  const list = tree.root.findByType(FlatList);
  mockNativeEnd(list.instance);
  const scrollToOffset = jest.fn();
  (list.instance as unknown as { scrollToOffset: unknown }).scrollToOffset = scrollToOffset;
  const layout = (height: number) =>
    list.props.onLayout({ nativeEvent: { layout: { width: 400, height } } });
  const at = (height: number, y: number) => ({
    nativeEvent: {
      contentOffset: { y },
      contentSize: { height: 1000 },
      layoutMeasurement: { width: 400, height },
      velocity: { y: 0 },
    },
  });
  act(() => {
    list.props.onContentSizeChange(400, 1000);
    layout(600);
    list.props.onScroll(at(600, 400));
  });
  expect(scrollToOffset).not.toHaveBeenCalled();
  act(() => {
    // The scroll view can report its new height before layout does.
    list.props.onScroll(at(300, 400));
    layout(300);
  });
  expect(scrollToOffset.mock.calls).toEqual([[{ offset: 700, animated: true }]]);
  act(() => {
    list.props.onScrollBeginDrag(at(300, 700));
    list.props.onScrollEndDrag(at(300, 100));
    layout(600);
  });
  expect(scrollToOffset.mock.calls).toEqual([[{ offset: 700, animated: true }]]);
  act(() => tree.unmount());
});

it("offers no jump in a chat with no messages", async () => {
  const original = mockState.messages;
  mockState.messages = [];
  const onNavigation = jest.fn();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<Conversation chat={mockChat} onTranscriptNavigationChange={onNavigation} />);
  });
  expect(onNavigation).toHaveBeenLastCalledWith("chat", null);
  act(() => tree.unmount());
  mockState.messages = original;
});

it("bounds unmeasured row retries and cancels them when jumping to bottom", async () => {
  let navigation: TranscriptNavigation | null = null;
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(
      <Conversation
        chat={mockChat}
        preservePositionOnResize
        onTranscriptNavigationChange={(_id, value) => {
          navigation = value;
        }}
      />,
    );
  });
  jest.useFakeTimers();
  try {
    const list = tree.root.findByType(FlatList);
    const instance = list.instance as unknown as {
      scrollToIndex: jest.Mock;
      scrollToOffset: jest.Mock;
    };
    instance.scrollToIndex = jest.fn();
    instance.scrollToOffset = jest.fn();
    mockNativeEnd(instance);
    const scroll = (width: number, height: number, y: number) => ({
      nativeEvent: {
        layoutMeasurement: { width, height },
        contentOffset: { y },
        contentSize: { height: 1200 },
        velocity: { y: 0 },
      },
    });
    // The row being read is not rendered when the display changes width, so the
    // list has to seek it by index.
    const loseRowInReflow = (from: number, to: number) => {
      const cell = tree.root
        .findAllByType(list.props.CellRendererComponent)
        .find((node) => node.props.item.id === "reply")!
        .findAllByType(View)[0];
      cell.props.onLayout({
        nativeEvent: { layout: { x: 0, y: 300, width: from - 32, height: 100 } },
      });
      list.props.onScrollBeginDrag(scroll(from, 500, 700));
      list.props.onScrollEndDrag(scroll(from, 500, 325));
      cell.props.ref(null);
      list.props.onScroll(scroll(to, 500, 0));
    };
    act(() => loseRowInReflow(400, 650));
    expect(instance.scrollToIndex).toHaveBeenLastCalledWith({
      index: 1,
      animated: false,
      viewPosition: 0,
    });
    for (let i = 0; i < 7; i++) {
      act(() => {
        list.props.onScrollToIndexFailed({ index: 1, averageItemLength: 80 });
        jest.advanceTimersByTime(100);
      });
    }
    expect(instance.scrollToOffset).toHaveBeenCalledTimes(5);
    expect(instance.scrollToIndex).toHaveBeenCalledTimes(6);
    act(() => navigation!.jumpToBottom());
    act(() => loseRowInReflow(650, 400));
    expect(instance.scrollToIndex).toHaveBeenCalledTimes(7);
    act(() => list.props.onScrollToIndexFailed({ index: 1, averageItemLength: 80 }));
    act(() => navigation!.jumpToBottom());
    act(() => jest.advanceTimersByTime(100));
    expect(instance.scrollToIndex).toHaveBeenCalledTimes(7);
  } finally {
    act(() => tree.unmount());
    jest.useRealTimers();
  }
});

it("does not treat a resized viewport landing at the bottom as user scroll", async () => {
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<Conversation chat={mockChat} preservePositionOnResize />);
  });
  const flat = tree.root.findByType(FlatList);
  const list = mockNativeEnd(flat.instance);
  const scroll = (width: number, height: number, y = 240) => ({
    nativeEvent: {
      layoutMeasurement: { width, height },
      contentOffset: { y },
      contentSize: { height: 1000 },
      velocity: { y: 0 },
    },
  });
  try {
    act(() => {
      flat.props.onScrollBeginDrag(scroll(400, 360, 640));
      flat.props.onScroll(scroll(400, 360));
      flat.props.onScrollEndDrag?.(scroll(400, 360));
      flat.props.onScroll(scroll(650, 760));
      flat.props.onContentSizeChange();
    });
    expect(list.scrollToEnd).not.toHaveBeenCalled();
  } finally {
    act(() => tree.unmount());
  }
});

it("preserves the leading message through Duo reflow without resuming live-follow", async () => {
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<Conversation chat={mockChat} preservePositionOnResize />);
  });
  try {
    const flat = tree.root.findByType(FlatList);
    const list = flat.instance as unknown as { scrollToOffset: jest.Mock };
    list.scrollToOffset = jest.fn();
    const { scrollToEnd } = mockNativeEnd(list);
    const cell = tree.root
      .findAllByType(flat.props.CellRendererComponent)
      .find((node) => node.props.item.id === "reply")!;
    const measure = (width: number, y: number, height: number) =>
      cell.findAllByType(View)[0].props.onLayout({
        nativeEvent: { layout: { x: 0, y, width: width - 32, height } },
      });
    const layout = (width: number, height: number) =>
      flat.props.onLayout({ nativeEvent: { layout: { width, height } } });
    const scroll = (width: number, height: number, y: number, contentHeight: number) => ({
      nativeEvent: {
        layoutMeasurement: { width, height },
        contentOffset: { y },
        contentSize: { height: contentHeight },
        velocity: { y: 0 },
      },
    });
    act(() => {
      layout(400, 360);
      measure(400, 300, 100);
      flat.props.onScrollBeginDrag(scroll(400, 360, 840, 1200));
      flat.props.onScrollEndDrag(scroll(400, 360, 325, 1200));
    });
    act(() => {
      // A new native offset can arrive before the anchor cell has reflowed.
      flat.props.onScroll(scroll(650, 700, 350, 1050));
      layout(650, 700);
      flat.props.onContentSizeChange(650, 1050);
    });
    expect(list.scrollToOffset).not.toHaveBeenCalled();
    act(() => measure(650, 200, 80));
    expect(list.scrollToOffset).toHaveBeenLastCalledWith({ offset: 220, animated: false });
    expect(scrollToEnd).not.toHaveBeenCalled();
    act(() => {
      // Reverse fold: this time layout precedes the native bounce, as observed
      // on the Duo. Neither requestAnimationFrame nor a timer is required.
      flat.props.onScroll(scroll(650, 700, 220, 1050));
      layout(400, 360);
      measure(400, 300, 100);
      flat.props.onScroll(scroll(400, 360, -421, 1200));
      flat.props.onScroll(scroll(400, 360, 0, 1200));
    });
    expect(list.scrollToOffset).toHaveBeenLastCalledWith({ offset: 325, animated: false });
    expect(list.scrollToOffset).toHaveBeenCalledTimes(2);
    expect(scrollToEnd).not.toHaveBeenCalled();
    act(() => {
      flat.props.onScrollBeginDrag(scroll(400, 360, 840, 1200));
      flat.props.onScrollEndDrag(scroll(400, 360, 840, 1200));
      layout(650, 700);
      flat.props.onScroll(scroll(650, 700, 300, 1100));
    });
    expect(scrollToEnd).toHaveBeenCalledTimes(1);
  } finally {
    act(() => tree.unmount());
  }
});

it("does not let a pending Duo index retry overwrite the restored offset", async () => {
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<Conversation chat={mockChat} preservePositionOnResize />);
  });
  jest.useFakeTimers();
  try {
    const flat = tree.root.findByType(FlatList);
    const list = flat.instance as unknown as {
      scrollToOffset: jest.Mock;
      scrollToIndex: jest.Mock;
    };
    list.scrollToOffset = jest.fn();
    list.scrollToIndex = jest.fn(() =>
      flat.props.onScrollToIndexFailed({ index: 1, averageItemLength: 120 }),
    );
    const cell = tree.root
      .findAllByType(flat.props.CellRendererComponent)
      .find((node) => node.props.item.id === "reply")!
      .findAllByType(View)[0];
    const measure = (width: number, y: number, height: number) =>
      cell.props.onLayout({ nativeEvent: { layout: { x: 0, y, width: width - 32, height } } });
    const scroll = (width: number, height: number, y: number) => ({
      nativeEvent: {
        layoutMeasurement: { width, height },
        contentOffset: { y },
        contentSize: { height: 1200 },
        velocity: { y: 0 },
      },
    });
    act(() => {
      measure(400, 300, 100);
      flat.props.onScrollBeginDrag(scroll(400, 360, 840));
      flat.props.onScrollEndDrag(scroll(400, 360, 325));
      // Simulate virtualization removing the saved anchor before it reflows.
      cell.props.ref(null);
      flat.props.onScroll(scroll(650, 500, 0));
    });
    expect(list.scrollToIndex).toHaveBeenCalledTimes(1);
    expect(list.scrollToOffset).toHaveBeenCalledWith({ offset: 120, animated: false });
    act(() => measure(650, 200, 80));
    expect(list.scrollToOffset).toHaveBeenLastCalledWith({ offset: 220, animated: false });
    act(() => jest.advanceTimersByTime(100));
    expect(list.scrollToIndex).toHaveBeenCalledTimes(1);
  } finally {
    act(() => tree.unmount());
    jest.useRealTimers();
  }
});

it("expands Activity inline before the reply without losing the draft or session", async () => {
  mockStarted.mockClear();
  mockClosed.mockClear();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<Conversation chat={mockChat} />);
  });
  const transcript = tree.root.findByType(FlatList);
  expect(transcript.props.inverted).toBeFalsy();
  expect(transcript.props.maintainVisibleContentPosition).toEqual({ minIndexForVisible: 0 });
  expect(transcript.props.data.map(({ id }: { id: string }) => id)).toEqual(["work-tool-only-0", "reply"]);
  const draft = () =>
    tree.root.findAllByType(TextInput).find((node) => node.props.accessibilityLabel === "Message")!;
  await act(async () => draft().props.onChangeText("Keep my draft"));
  const row = () => tree.root.findByType(WorkActivityRow);
  expect(row().props.selected).toBe(false);
  await act(async () => row().props.onPress());
  expect(row().props.selected).toBe(true);
  expect(tree.root.findAllByType(Modal)).toHaveLength(0);
  expect(tree.root.findByType(WorkActivityFold).props.work.tools[0].name).toBe("Search files");
  expect(draft().props.value).toBe("Keep my draft");
  expect(mockStarted).toHaveBeenCalledTimes(1);
  expect(mockClosed).not.toHaveBeenCalled();
  await act(async () => row().props.onPress());
  expect(row().props.selected).toBe(false);
  act(() => tree.unmount());
});

it("counts a chat as showing only when it is uncovered, loaded and the owner's", async () => {
  const unread = { ...mockChat, unread: true } as Chat;
  mockMeta = unread;
  let tree!: ReturnType<typeof create>;
  const showing = () => mockDismissUnread.mock.lastCall;
  const render = async (element: React.ReactElement) => {
    await act(async () => {
      if (tree) tree.update(element);
      else tree = create(element);
    });
  };
  try {
    await render(<Conversation chat={mockChat} />);
    expect(showing()).toEqual(["chat", true]);
    // Covered by the sidebar, search or another screen.
    await render(<Conversation chat={mockChat} active={false} />);
    expect(showing()).toEqual(["chat", false]);
    await render(<Conversation chat={mockChat} readOnly />);
    expect(showing()).toEqual(["chat", false]);
    mockMeta = { ...unread, viewerAccess: true } as Chat;
    await render(<Conversation chat={mockChat} />);
    expect(showing()).toEqual(["chat", false]);
    mockMeta = unread;
    mockPlaceholder = true;
    await render(<Conversation chat={mockChat} />);
    expect(showing()).toEqual(["chat", false]);
    mockPlaceholder = false;
    (mockState as { syncPending?: boolean }).syncPending = true;
    await render(<Conversation chat={mockChat} />);
    expect(showing()).toEqual(["chat", false]);
    (mockState as { syncPending?: boolean }).syncPending = false;
    mockMeta = mockChat;
    await render(<Conversation chat={mockChat} />);
    expect(showing()).toEqual(["chat", false]);
  } finally {
    if (tree) await act(async () => tree.unmount());
    mockMeta = mockChat;
    mockPlaceholder = false;
    delete (mockState as { syncPending?: boolean }).syncPending;
  }
});
