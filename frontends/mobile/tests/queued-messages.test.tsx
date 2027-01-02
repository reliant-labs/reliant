import { expect, it, jest } from "@jest/globals";
import { notifyManager, QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Text } from "react-native";
import { act, create, type ReactTestRenderer } from "react-test-renderer";
import { QueuedMessages } from "../src/components/queued-messages";
import { AgentMessageKind } from "../src/gen/reliant/v1/chat_pb";

notifyManager.setScheduler((callback) => callback());

const mockList = jest.fn<(...args: unknown[]) => Promise<{ messages: any[] }>>();
const mockCancel =
  jest.fn<(...args: unknown[]) => Promise<{ success: boolean; message: string }>>();
const mockInterrupt = jest.fn<(...args: unknown[]) => Promise<object>>();
jest.mock("../src/lib/chats", () => ({
  chats: {
    listQueuedAgentMessages: (...args: unknown[]) => mockList(...(args as [])),
    cancelQueuedAgentMessage: (...args: unknown[]) => mockCancel(...(args as [])),
    interruptThread: (...args: unknown[]) => mockInterrupt(...(args as [])),
  },
}));

const buttons = (tree: ReactTestRenderer, label = "") =>
  tree.root.findAll(
    (node) =>
      typeof node.props.onPress === "function" &&
      String(node.props.accessibilityLabel).startsWith(label),
    { deep: false },
  );
const press = (tree: ReactTestRenderer, label: string) =>
  act(async () => buttons(tree, label)[0].props.onPress());
const shownText = (tree: ReactTestRenderer) =>
  tree.root.findAllByType(Text).map((node) => [node.props.children].flat().join(""));

it("reads the mailbox, reconciles a drain, and cancels only the selected row", async () => {
  const rows = ["one", "two"].map((id) => ({
    id,
    body: id,
    senderKind: AgentMessageKind.HUMAN_MESSAGE,
    attachments: [],
  }));
  mockList.mockResolvedValue({ messages: rows });
  mockCancel.mockResolvedValue({ success: true, message: "" });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const render = (messages: unknown) => (
    <QueryClientProvider client={client}>
      <QueuedMessages
        chatId="chat"
        threadId="root-thread"
        enabled
        running
        status="connected"
        messages={messages}
        onChanged={() => {}}
      />
    </QueryClientProvider>
  );
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(render([]));
  });
  expect(mockList).toHaveBeenCalledWith(
    { chatId: "chat", threadId: "root-thread" },
    expect.anything(),
  );
  // Folded, the queue is one line, with no way to cancel a message not shown.
  expect(shownText(tree)).toContain("2 queued · one");
  expect(buttons(tree, "Cancel queued message")).toHaveLength(0);
  await press(tree, "2 messages queued");
  expect(buttons(tree, "Cancel queued message")).toHaveLength(2);
  mockList.mockResolvedValue({ messages: [rows[1]] });
  await press(tree, "Cancel queued message: one");
  expect(mockCancel).toHaveBeenCalledWith({ chatId: "chat", messageId: "one" }, expect.anything());
  expect(buttons(tree, "Cancel queued message")).toHaveLength(1);
  mockList.mockResolvedValue({ messages: [] });
  await act(async () => {
    tree.update(render(["delivered"]));
  });
  expect(buttons(tree)).toHaveLength(0);
  act(() => tree.unmount());
  client.clear();
});

it("interrupts the whole queue and does not remove rows until a read confirms delivery", async () => {
  mockList.mockResolvedValue({
    messages: [
      { id: "one", body: "wait", senderKind: AgentMessageKind.HUMAN_MESSAGE, attachments: [] },
    ],
  });
  mockInterrupt.mockResolvedValue({ undeliverableToolCalls: [] });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(
      <QueryClientProvider client={client}>
        <QueuedMessages
          chatId="chat"
          threadId="root-thread"
          enabled
          running
          status="connected"
          messages={null}
          onChanged={() => {}}
        />
      </QueryClientProvider>,
    );
  });
  // One short message needs no opening: both actions are on its line.
  expect(shownText(tree)).toContain("wait");
  await press(tree, "Interrupt and send now");
  expect(mockInterrupt).toHaveBeenCalledWith(
    { chatId: "chat", threadId: "root-thread" },
    expect.anything(),
  );
  expect(buttons(tree, "Cancel queued message: wait")).toHaveLength(1);
  act(() => tree.unmount());
  client.clear();
});

it("opens to the full text and attachments, and offers no interrupt to an idle agent", async () => {
  const body = "a long message ".repeat(30).trim();
  mockList.mockResolvedValue({
    messages: [
      { id: "one", body, senderKind: AgentMessageKind.HUMAN_MESSAGE, attachments: ["a"] },
      { id: "two", body: "", senderKind: AgentMessageKind.HUMAN_MESSAGE, attachments: ["b", "c"] },
    ],
  });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  let tree!: ReactTestRenderer;
  await act(async () => {
    tree = create(
      <QueryClientProvider client={client}>
        <QueuedMessages
          chatId="chat"
          threadId="root-thread"
          enabled
          running={false}
          status="connected"
          messages={null}
          onChanged={() => {}}
        />
      </QueryClientProvider>,
    );
  });
  const line = () =>
    tree.root.findAllByType(Text).find((node) => String(node.props.children).includes("queued"))!;
  expect(line().props.numberOfLines).toBe(1);
  expect(buttons(tree, "Interrupt")).toHaveLength(0);
  await press(tree, "2 messages queued");
  const full = tree.root.findAllByType(Text).find((node) => node.props.children === body)!;
  expect(full.props.numberOfLines).toBeUndefined();
  expect(shownText(tree)).toEqual(expect.arrayContaining(["1 attachment", "2 attachments"]));
  await press(tree, "2 messages queued");
  expect(shownText(tree)).not.toContain(body);
  act(() => tree.unmount());
  client.clear();
});
