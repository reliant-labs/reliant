import { expect, it, jest } from "@jest/globals";
import { notifyManager, QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, create } from "react-test-renderer";
import { QueuedMessages } from "../src/components/queued-messages";
import { Action } from "../src/components/action";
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
  expect(tree.root.findAllByType(Action).filter((a) => a.props.label === "Cancel")).toHaveLength(2);
  mockList.mockResolvedValue({ messages: [rows[1]] });
  await act(async () => {
    tree.root
      .findAllByType(Action)
      .find((a) => a.props.label === "Cancel")!
      .props.onPress();
  });
  expect(mockCancel).toHaveBeenCalledWith({ chatId: "chat", messageId: "one" }, expect.anything());
  expect(tree.root.findAllByType(Action).filter((a) => a.props.label === "Cancel")).toHaveLength(1);
  mockList.mockResolvedValue({ messages: [] });
  await act(async () => {
    tree.update(render(["delivered"]));
  });
  expect(tree.root.findAllByType(Action)).toHaveLength(0);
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
  await act(async () => {
    tree.root
      .findAllByType(Action)
      .find((a) => a.props.label === "Interrupt & send now")!
      .props.onPress();
  });
  expect(mockInterrupt).toHaveBeenCalledWith(
    { chatId: "chat", threadId: "root-thread" },
    expect.anything(),
  );
  expect(tree.root.findAllByType(Action).some((a) => a.props.label === "Cancel")).toBe(true);
  act(() => tree.unmount());
  client.clear();
});
