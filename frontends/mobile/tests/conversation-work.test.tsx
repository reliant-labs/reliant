import { expect, it, jest } from "@jest/globals";
import { create as createMessage } from "@bufbuild/protobuf";
import { act, create } from "react-test-renderer";
import { FlatList, Modal, TextInput, View } from "react-native";
import { Conversation } from "../src/components/conversation";
import { WorkActivityDetails, WorkActivityRow } from "../src/components/work-activity";
import { ComposerOptions } from "../src/components/composer-options";
import { ChatRunningIndicator } from "../src/components/chat-running-indicator";
import { NativeIconButton } from "../src/components/native-icon";
import {
  ChatActivity,
  ChatSelectionSchema,
  ContentBlockType,
  MessageRole,
  ToolCallStatus,
  type Chat,
} from "../src/gen/reliant/v1/chat_pb";

const mockChat = { id: "chat", activity: ChatActivity.IDLE } as Chat;
let mockMeta: Chat | undefined = mockChat;
let mockPlaceholder = false;
const mockStarted = jest.fn();
const mockClosed = jest.fn();
const mockSend = jest.fn(async (_text: string, _options: unknown) => ({ queued: false }));
const mockClear = jest.fn();
const mockPause = jest.fn(async (_args: { chatId: string }) => ({ success: true }));
let mockAttachmentIds = ["attachment"];
const mockState = {
  chatId: "chat",
  streaming: {},
  threads: [],
  workflowStatus: {},
  toolCalls: new Map(),
  toolResults: {},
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
    useQuery: ({ queryKey }: { queryKey: string[] }) =>
      queryKey[0] === "chat-detail"
        ? { data: mockMeta, isPlaceholderData: mockPlaceholder }
        : { data: undefined },
    useQueryClient: () => client,
  };
});
jest.mock("@reliantlabs/sdk/client", () => ({ FAILED_SEND_PREFIX: "failed:" }));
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
        subscribe: () => () => {},
        getState: () => mockState,
        getConnectionStatus: () => "connected",
        getError: () => undefined,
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
jest.mock("../src/components/chat-actions", () => ({ ChatActions: () => null }));
jest.mock("../src/components/composer-options", () => ({ ComposerOptions: () => null }));
jest.mock("react-native-safe-area-context", () => ({
  SafeAreaProvider: ({ children }: { children: React.ReactNode }) => children,
  SafeAreaView: ({ children }: { children: React.ReactNode }) => children,
}));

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

it("puts Pause in the composer and exposes Queue only once the draft has content", async () => {
  mockAttachmentIds = [];
  mockMeta = { ...mockChat, activity: ChatActivity.RUNNING, workflowState: 0 } as Chat;
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<Conversation chat={mockChat} />);
  });
  const button = (label: string) =>
    tree.root.findAllByType(NativeIconButton).find((node) => node.props.label === label);
  expect(tree.root.findByType(ChatRunningIndicator).props.label).toBe("Thinking");
  expect(button("Pause agent")).toBeDefined();
  expect(button("Send message")).toBeUndefined();
  expect(button("Queue message for the agent’s next turn")).toBeUndefined();
  await act(async () => tree.root.findByType(TextInput).props.onChangeText("Next thought"));
  expect(button("Queue message for the agent’s next turn")).toBeDefined();
  expect(button("Pause agent")).toBeDefined();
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
  expect(tree.root.findByType(ComposerOptions).props.disabled).toBe(true);
  mockPlaceholder = false;
  await act(async () => tree.update(<Conversation chat={mockChat} />));
  expect(tree.root.findByType(ComposerOptions).props.disabled).toBe(false);
  act(() => tree.unmount());
});

it("opens work beneath its reply and moves sheet to side panel without losing the draft or session", async () => {
  mockStarted.mockClear();
  mockClosed.mockClear();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<Conversation chat={mockChat} />);
  });
  expect(tree.root.findByType(FlatList).props.data.map(({ id }: { id: string }) => id)).toEqual([
    "reply",
  ]);
  const draft = () =>
    tree.root.findAllByType(TextInput).find((node) => node.props.accessibilityLabel === "Message")!;
  await act(async () => draft().props.onChangeText("Keep my draft"));
  await act(async () => tree.root.findByType(WorkActivityRow).props.onPress());
  expect(tree.root.findByType(Modal).props.presentationStyle).toBe("formSheet");
  expect(tree.root.findByType(WorkActivityDetails).props.embedded).toBe(true);
  const workspace = tree.root.findAllByType(View).find((node) => node.props.onLayout)!;
  await act(async () => workspace.props.onLayout({ nativeEvent: { layout: { width: 650 } } }));
  expect(tree.root.findAllByType(Modal)).toHaveLength(0);
  expect(tree.root.findAllByProps({ testID: "work-activity-panel" }).length).toBeGreaterThan(0);
  expect(tree.root.findByType(WorkActivityDetails).props.work.tools[0].name).toBe("Search files");
  expect(draft().props.value).toBe("Keep my draft");
  expect(mockStarted).toHaveBeenCalledTimes(1);
  expect(mockClosed).not.toHaveBeenCalled();
  await act(async () => tree.update(<Conversation chat={mockChat} active={false} />));
  expect(tree.root.findAllByType(WorkActivityDetails)).toHaveLength(0);
  act(() => tree.unmount());
});
