import { expect, it, jest } from "@jest/globals";
import { act, create } from "react-test-renderer";
import { FlatList, Modal, TextInput, View } from "react-native";
import { Conversation } from "../src/components/conversation";
import { WorkActivityDetails, WorkActivityRow } from "../src/components/work-activity";
import {
  ChatActivity,
  ContentBlockType,
  MessageRole,
  ToolCallStatus,
  type Chat,
} from "../src/gen/reliant/v1/chat_pb";

const mockChat = { id: "chat", activity: ChatActivity.IDLE } as Chat;
const mockStarted = jest.fn();
const mockClosed = jest.fn();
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
  const client = { invalidateQueries: async () => {} };
  return { useQuery: () => ({ data: undefined }), useQueryClient: () => client };
});
jest.mock("@reliantlabs/sdk/client", () => ({ FAILED_SEND_PREFIX: "failed:" }));
jest.mock("../src/lib/connect", () => ({ connectClient: () => ({}) }));
jest.mock("../src/lib/chats", () => ({
  chats: {},
  openConversation: () => ({
    start: () => {
      mockStarted();
      return {
        chatId: "chat",
        close: mockClosed,
        subscribe: () => () => {},
        getState: () => mockState,
        getConnectionStatus: () => "connected",
        getError: () => undefined,
      };
    },
  }),
}));
jest.mock("../src/lib/use-attachments", () => ({
  useAttachments: () => ({ attachmentIds: [], attachments: [] }),
}));
jest.mock("../src/components/attachment-controls", () => ({
  AttachmentControls: () => null,
  useAttachmentPicker: () => () => {},
}));
jest.mock("../src/components/chat-actions", () => ({ ChatActions: () => null }));
jest.mock("react-native-safe-area-context", () => ({
  SafeAreaView: ({ children }: { children: React.ReactNode }) => children,
}));

it("opens work beneath its reply and moves sheet to side panel without losing the draft or session", async () => {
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
  expect(tree.root.findByType(Modal).props.presentationStyle).toBe("pageSheet");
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
