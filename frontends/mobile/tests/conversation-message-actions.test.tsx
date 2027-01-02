import { create as createMessage } from "@bufbuild/protobuf";
import { afterEach, beforeEach, describe, expect, it, jest } from "@jest/globals";
import { act, create, type ReactTestRenderer } from "react-test-renderer";

import { Conversation } from "../src/components/conversation";
import { MessageActions } from "../src/components/message-actions";
import {
  ChatAccessLevel,
  ChatSchema,
  ChatState,
  ContentBlockType,
  MessageRole,
  MessageSchema,
  ToolCallStatus,
  type Chat,
} from "../src/gen/reliant/v1/chat_pb";

// The real SDK helpers: which ids exist only on this device is its rule.
const chat = (init: Record<string, unknown> = {}) =>
  createMessage(ChatSchema, { id: "chat", ...init });
let mockMeta: Chat;
let mockPlaceholder = false;
let mockError: Error | undefined;
let mockState: Record<string, unknown>;

jest.mock("@tanstack/react-query", () => {
  const client = { invalidateQueries: async () => {}, cancelQueries: async () => {} };
  return {
    useQuery: ({ queryKey }: { queryKey: string[] }) =>
      queryKey[0] === "chat-detail"
        ? {
            data: mockMeta,
            isPlaceholderData: mockPlaceholder,
            isError: !!mockError,
            error: mockError,
          }
        : { data: undefined },
    useQueryClient: () => client,
  };
});
jest.mock("../src/lib/connect", () => ({ connectClient: () => ({}) }));
jest.mock("../src/lib/use-dismiss-unread", () => ({ useDismissUnread: () => {} }));
jest.mock("../src/lib/use-attachments", () => ({
  useAttachments: () => ({ attachmentIds: [], attachments: [] }),
}));
jest.mock("../src/lib/chats", () => ({
  chats: {},
  openConversation: () => ({
    start: () => ({
      chatId: "chat",
      close: () => {},
      subscribe: () => () => {},
      getState: () => mockState,
      getConnectionStatus: () => "connected",
      getError: () => undefined,
      canReconnect: () => false,
    }),
  }),
}));
jest.mock("../src/components/attachment-controls", () => ({
  AttachmentControls: () => null,
  useAttachmentPicker: () => () => {},
}));
jest.mock("../src/components/composer-options", () => ({
  ComposerOptions: ({ children }: { children: React.ReactNode }) => children,
}));
jest.mock("../src/components/chat-actions", () => ({ ChatActions: () => null }));

const text = (content: string) => ({ type: ContentBlockType.TEXT, content });
const message = (id: string, role: MessageRole, ...content: string[]) =>
  createMessage(MessageSchema, {
    id,
    chatId: "chat",
    thread: "chat",
    role,
    createdAt: "2026-01-01T00:00:00Z",
    contentBlocks: content.map(text),
  });
const question = message("question", MessageRole.USER, "How?");
const reply = message("reply", MessageRole.ASSISTANT, "Like this.");
const state = (messages: unknown[], extra: Record<string, unknown> = {}) => ({
  chatId: "chat",
  pagination: { hasMore: false },
  streaming: {},
  threads: [],
  workflowStatus: {},
  toolCalls: new Map(),
  toolResults: {},
  pendingQuestions: [],
  asyncQuestions: [],
  approvals: [],
  errors: [],
  messages,
  ...extra,
});

const branch = jest.fn<(chatId: string, messageId: string) => void>();
let tree: ReactTestRenderer | undefined;
const open = async (props: Partial<React.ComponentProps<typeof Conversation>> = {}) => {
  await act(async () => {
    tree = create(<Conversation chat={mockMeta} onBranch={branch} {...props} />);
  });
};
const lines = () => tree!.root.findAllByType(MessageActions).map((node) => node.props);
const branchable = () => lines().filter((line) => !!line.onBranch).length;

beforeEach(() => {
  mockMeta = chat();
  mockPlaceholder = false;
  mockError = undefined;
  mockState = state([question, reply]);
});
afterEach(async () => {
  await act(async () => tree?.unmount());
  tree = undefined;
  branch.mockReset();
});

it("offers copy and branch under a person's message and a reply, each by its own id", async () => {
  await open();
  expect(lines().map((line) => [line.text, !!line.time, line.trailing])).toEqual([
    ["How?", false, true],
    ["Like this.", true, false],
  ]);
  for (const line of lines()) await act(async () => line.onBranch!());
  expect(branch.mock.calls).toEqual([
    ["chat", "question"],
    ["chat", "reply"],
  ]);
});

// A reply cut around a surfaced call is two rows, keyed apart from the message.
it("copies all of a sliced reply, and branches from the message, not the slice", async () => {
  mockState = state([
    createMessage(MessageSchema, {
      id: reply.id,
      chatId: "chat",
      thread: "chat",
      role: MessageRole.ASSISTANT,
      createdAt: reply.createdAt,
      contentBlocks: [
        text("Before"),
        {
          type: ContentBlockType.TOOL_CALL,
          toolCallId: "ask",
          toolName: "wait_for",
          toolCallStatus: ToolCallStatus.COMPLETED,
        },
        text("After"),
      ],
    }),
  ]);
  await open();
  expect(lines()).toHaveLength(1);
  expect(lines()[0].text).toBe("Before\n\nAfter");
  await act(async () => lines()[0].onBranch!());
  expect(branch).toHaveBeenCalledWith("chat", "reply");
});

it.each(["optimistic-user-1", "optimistic-failed-1", "optimistic-member-1"])(
  "offers no branch from %s, which the server does not hold",
  async (id) => {
    mockState = state([message(id, MessageRole.USER, "Sent from here")]);
    await open();
    expect(lines().map((line) => line.text)).toEqual(["Sent from here"]);
    expect(branchable()).toBe(0);
  },
);

// The SDK keys what is streaming by thread, not by message.
it("offers no branch from a reply still being written", async () => {
  const live = message("live", MessageRole.ASSISTANT, "Half a");
  mockState = state([question], { streaming: { chat: live } });
  await open();
  expect(lines().map((line) => [line.text, !!line.onBranch])).toEqual([
    ["How?", true],
    ["Half a", false],
  ]);
});

it("offers no branch from a saved row its stream is still writing", async () => {
  const live = message("reply", MessageRole.ASSISTANT, "Like this, and");
  mockState = state([question, reply], { streaming: { chat: live } });
  await open();
  expect(lines().map((line) => [line.text, !!line.onBranch])).toEqual([
    ["How?", true],
    ["Like this, and", false],
  ]);
});

describe("who may branch", () => {
  it.each([
    ["a general chat", { generalChat: true }],
    ["a shared chat", { viewerAccess: true }],
    ["view access", { accessLevel: ChatAccessLevel.VIEW }],
  ])("not in %s, which can still copy", async (_name, init) => {
    mockMeta = chat(init);
    await open();
    expect(lines().map((line) => line.text)).toEqual(["How?", "Like this."]);
    expect(branchable()).toBe(0);
  });

  it("not in a read-only session", async () => {
    await open({ readOnly: true });
    expect(lines()).toHaveLength(2);
    expect(branchable()).toBe(0);
  });

  it("not before the chat's access is known, or after it fails to refresh", async () => {
    mockPlaceholder = true;
    await open();
    expect(branchable()).toBe(0);
    mockPlaceholder = false;
    mockError = new Error("offline");
    await act(async () => tree!.update(<Conversation chat={mockMeta} onBranch={branch} />));
    expect(lines()).toHaveLength(2);
    expect(branchable()).toBe(0);
  });

  it("not without somewhere to send it", async () => {
    await open({ onBranch: undefined });
    expect(branchable()).toBe(0);
  });

  // Deliberate: web offers it too, and the branch leaves the archive as it is.
  it("yes in the owner's archived chat, as on web", async () => {
    mockMeta = chat({ state: ChatState.ARCHIVED });
    await open();
    expect(branchable()).toBe(2);
  });
});
