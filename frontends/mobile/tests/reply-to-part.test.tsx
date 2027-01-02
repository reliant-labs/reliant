import { afterEach, beforeEach, expect, it, jest } from "@jest/globals";
import { act, create } from "react-test-renderer";
import { ActionSheetIOS, AppState, Modal, Platform, TextInput } from "react-native";
import { Conversation } from "../src/components/conversation";
import { MessageActions } from "../src/components/message-actions";
import { NativeIconButton } from "../src/components/native-icon";
import { ReplyToPartSheet } from "../src/components/reply-to-part-sheet";
import {
  AgentMessageKind,
  ChatActivity,
  ContentBlockType,
  MessageRole,
  type Chat,
} from "../src/gen/reliant/v1/chat_pb";

const mockChat = { id: "chat", activity: ChatActivity.IDLE } as Chat;
let mockMeta: Chat = mockChat;
let mockStatusError: Error | undefined;
const mockSend = jest.fn(async (_text: string, _options: unknown) => ({ queued: false }));
const ANSWER = "Before\n\n```go\na := 1\nb := 2\n```\n\n- one\n- two";
const block = (content: string) => ({ type: ContentBlockType.TEXT, content });
const mockState = {
  chatId: "chat",
  pagination: { hasMore: false },
  streaming: {} as Record<string, unknown>,
  threads: [],
  workflowStatus: {},
  toolCalls: new Map(),
  toolResults: {},
  pendingQuestions: [],
  asyncQuestions: [],
  approvals: [],
  errors: [],
  messages: [
    { id: "mine", role: MessageRole.USER, attachments: [], contentBlocks: [block("My words")] },
    {
      id: "mail",
      role: MessageRole.USER,
      sender: { threadId: "other", kind: AgentMessageKind.UNSPECIFIED, title: "Other" },
      // An attachment keeps another agent's mail a row of its own.
      attachments: [{ id: "file", filename: "a.txt" }],
      contentBlocks: [block("Agent mail")],
    },
    {
      id: "answer",
      role: MessageRole.ASSISTANT,
      createdAt: new Date().toISOString(),
      attachments: [],
      contentBlocks: [block(ANSWER)],
    },
  ],
};
jest.mock("@tanstack/react-query", () => {
  const client = { invalidateQueries: async () => {}, cancelQueries: async () => {} };
  return {
    useQuery: ({ queryKey }: { queryKey: string[] }) =>
      queryKey[0] === "chat-detail"
        ? { data: mockMeta, isError: !!mockStatusError, error: mockStatusError, refetch: jest.fn() }
        : { data: undefined },
    useQueryClient: () => client,
  };
});
jest.mock("@reliantlabs/sdk/client", () => ({
  FAILED_SEND_PREFIX: "failed:",
  isLocalOnlyMessageId: (id: string) => id.startsWith("optimistic-"),
}));
jest.mock("../src/lib/connect", () => ({ connectClient: () => ({}) }));
jest.mock("../src/lib/chats", () => ({
  chats: {},
  openConversation: () => ({
    start: () => ({
      chatId: "chat",
      close: jest.fn(),
      send: mockSend,
      loadOlder: async () => {},
      subscribe: () => () => {},
      getState: () => mockState,
      getConnectionStatus: () => "connected",
      getError: () => undefined,
      canReconnect: () => false,
    }),
  }),
}));
jest.mock("../src/lib/use-dismiss-unread", () => ({ useDismissUnread: jest.fn() }));
jest.mock("../src/lib/use-attachments", () => ({
  useAttachments: () => ({
    attachmentIds: [],
    attachments: [],
    retain: jest.fn(),
    clear: jest.fn(),
  }),
}));
jest.mock("../src/components/attachment-controls", () => ({ AttachmentControls: () => null }));
jest.mock("../src/components/message-attachment", () => ({ MessageAttachment: () => null }));
jest.mock("../src/components/composer-options", () => ({
  ComposerOptions: ({ children }: { children: React.ReactNode }) => children,
}));
jest.mock("react-native-safe-area-context", () => ({
  SafeAreaProvider: ({ children }: { children: React.ReactNode }) => children,
  SafeAreaView: ({ children }: { children: React.ReactNode }) => children,
}));

type Tree = ReturnType<typeof create>;
let tree: Tree;
const show = async (props: Partial<Parameters<typeof Conversation>[0]> = {}) => {
  await act(async () => {
    tree = create(<Conversation chat={mockChat} {...props} />);
  });
};
const field = (label: string) =>
  tree.root.findAllByType(TextInput).find((node) => node.props.accessibilityLabel === label)!;
const composer = () => field("Message");
const picker = () => field("Message text");
const actionsOf = (text: string) =>
  tree.root.findAllByType(MessageActions).find((node) => node.props.text === text);
const button = (name: string) =>
  tree.root.findAll(
    (node) =>
      node.props.accessibilityRole === "button" &&
      typeof node.props.onPress === "function" &&
      node.findAll((child) => child.props.children === name).length > 0,
  )[0];

/** Opens the "…" under a message; answers with the rows it offers. */
async function menu(text: string) {
  const sheet = jest.spyOn(ActionSheetIOS, "showActionSheetWithOptions").mockReturnValue();
  await act(async () =>
    actionsOf(text)!.findByProps({ accessibilityLabel: "Message actions" }).props.onPress(),
  );
  const [{ options }, choose] = sheet.mock.calls.at(-1)!;
  return {
    options,
    choose: (label: string) => act(async () => choose(options.indexOf(label))),
  };
}
const openPicker = async (text: string) => (await menu(text)).choose("Reply to part");
const pick = (from: string, to: string) =>
  act(async () => {
    const { value, onSelectionChange } = picker().props;
    const selection = { start: value.indexOf(from), end: value.indexOf(to) + to.length };
    onSelectionChange({ nativeEvent: { selection } });
  });
const press = (name: string) => act(async () => button(name).props.onPress());
const type = (text: string) => act(async () => composer().props.onChangeText(text));
const send = () =>
  act(async () =>
    tree.root
      .findAllByType(NativeIconButton)
      .find((node) => node.props.label === "Send message")!
      .props.onPress(),
  );

beforeEach(() => {
  mockSend.mockClear();
});
afterEach(async () => {
  await act(async () => tree.unmount());
  mockMeta = mockChat;
  mockStatusError = undefined;
  mockState.streaming = {};
  jest.restoreAllMocks();
});

it("quotes the picked part below the draft, code as code, and goes to the composer after the sheet", async () => {
  await show();
  await type("Typed so far");
  await openPicker(ANSWER);
  expect(tree.root.findByType(Modal).props.visible).toBe(true);
  expect(picker().props).toMatchObject({ value: ANSWER, editable: false });

  await pick("b :=", "2");
  const focus = composer().instance.focus;
  focus.mockClear();
  const { onDismiss } = tree.root.findByType(Modal).props;
  await press("Reply with selection");
  expect(composer().props.value).toBe("Typed so far\n\n> ```go\n> b := 2\n> ```\n\n");
  expect(tree.root.findByType(Modal).props.visible).toBe(false);
  expect(focus).not.toHaveBeenCalled();
  await act(async () => onDismiss());
  expect(focus).toHaveBeenCalledTimes(1);
});

it("keeps a picked list a list, and quotes the whole message when nothing is picked", async () => {
  await show();
  await openPicker(ANSWER);
  await pick("- one", "- two");
  await press("Reply with selection");
  expect(composer().props.value).toBe("> - one\n> - two\n\n");
  await openPicker("My words");
  await press("Reply with whole message");
  expect(composer().props.value).toBe("> - one\n> - two\n\n> My words\n\n");
});

it("leaves the draft and the focus alone when the sheet is closed without a reply", async () => {
  await show();
  await type("Typed so far");
  await openPicker(ANSWER);
  await pick("Before", "Before");
  const focus = composer().instance.focus;
  focus.mockClear();
  const { onDismiss } = tree.root.findByType(Modal).props;
  await press("Cancel");
  await act(async () => onDismiss());
  expect(composer().props.value).toBe("Typed so far");
  expect(focus).not.toHaveBeenCalled();
  // The next time starts with nothing picked.
  await openPicker(ANSWER);
  expect(button("Reply with whole message")).toBeTruthy();
});

it("sends the quote, not the text of an earlier unconfirmed send", async () => {
  mockMeta = { ...mockChat, selection: { workflowName: "", params: {} } } as unknown as Chat;
  await show();
  await type("First");
  mockSend.mockRejectedValueOnce(new Error("response lost"));
  await send();
  await openPicker("My words");
  await press("Reply with whole message");
  await send();
  expect(mockSend.mock.calls.map(([text]) => text)).toEqual(["First", "First\n\n> My words"]);
  expect(composer().props.value).toBe("");
});

it("is not offered while a message is being sent, whose draft is about to be cleared", async () => {
  await show();
  await type("First");
  let sent!: () => void;
  mockSend.mockReturnValueOnce(
    new Promise((resolve) => {
      sent = () => resolve({ queued: false });
    }),
  );
  await send();
  expect((await menu(ANSWER)).options).not.toContain("Reply to part");
  await act(async () => sent());
  expect((await menu(ANSWER)).options).toContain("Reply to part");
});

it("is offered on the person's and the agent's words, not on another agent's mail or a reply being written", async () => {
  mockState.streaming = { answer: mockState.messages[2] };
  await show();
  expect((await menu("My words")).options).toEqual(["Copy message", "Reply to part", "Cancel"]);
  expect((await menu("Agent mail")).options).toEqual(["Copy message", "Cancel"]);
  expect((await menu(ANSWER)).options).toEqual(["Copy message", "Cancel"]);
});

it.each([
  ["a read-only session", () => ({ readOnly: true })],
  [
    "a chat shared with the person",
    () => {
      mockMeta = { ...mockChat, viewerAccess: true } as unknown as Chat;
      return {};
    },
  ],
  [
    "a chat whose access is unknown",
    () => {
      mockStatusError = new Error("offline");
      return {};
    },
  ],
])("is not offered in %s", async (_, arrange) => {
  await show(arrange());
  expect((await menu(ANSWER)).options).toEqual(["Copy message", "Cancel"]);
});

it("on Android waits for the window's focus, and lets the text be selected without a keyboard", async () => {
  jest.replaceProperty(Platform, "OS", "android");
  const remove = jest.fn();
  const listen = jest.spyOn(AppState, "addEventListener").mockReturnValue({ remove } as never);
  const onReplied = jest.fn();
  const onReply = jest.fn();
  const sheet = (visible: boolean) => (
    <ReplyToPartSheet
      visible={visible}
      text={"one\r\ntwo"}
      onClose={() => {}}
      onReply={onReply}
      onReplied={onReplied}
    />
  );
  await act(async () => {
    tree = create(sheet(true));
  });
  expect(picker().props).toMatchObject({ editable: true, showSoftInputOnFocus: false });
  await pick("two", "two");
  await press("Reply with selection");
  expect(onReply).toHaveBeenCalledWith("two");
  await act(async () => tree.update(sheet(false)));
  expect(onReplied).not.toHaveBeenCalled();
  const [event, focused] = listen.mock.calls.at(-1)!;
  expect(event).toBe("focus");
  await act(async () => focused("active"));
  expect(onReplied).toHaveBeenCalledTimes(1);
});
