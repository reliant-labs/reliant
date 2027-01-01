import { afterEach, beforeEach, expect, it, jest } from "@jest/globals";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { AppState, type AppStateStatus } from "react-native";
import { act, create, type ReactTestRenderer } from "react-test-renderer";

import { ChatActivity, type Chat } from "../src/gen/reliant/v1/chat_pb";
import { useDismissUnread } from "../src/lib/use-dismiss-unread";

const mockDismiss = jest.fn<(request: { chatId: string }) => Promise<unknown>>();
jest.mock("../src/lib/chats", () => ({
  chats: { dismissChat: (request: { chatId: string }) => mockDismiss(request) },
}));

let appState: AppStateStatus;
const listeners = new Set<(state: AppStateStatus) => void>();
const moveApp = (next: AppStateStatus) =>
  act(async () => {
    appState = next;
    listeners.forEach((listener) => listener(next));
  });

function Open({ showing }: { showing: boolean }) {
  useDismissUnread("chat", showing);
  return null;
}

const waiting = {
  id: "chat",
  unread: true,
  activity: ChatActivity.AWAITING_INPUT,
} as Chat;
const other = { id: "other", unread: true } as Chat;
let client: QueryClient;
let tree: ReactTestRenderer;
const element = (showing: boolean) => (
  <QueryClientProvider client={client}>
    <Open showing={showing} />
  </QueryClientProvider>
);
const show = (showing: boolean) =>
  act(async () => {
    if (tree) tree.update(element(showing));
    else tree = create(element(showing));
  });

beforeEach(() => {
  appState = "active";
  Object.defineProperty(AppState, "currentState", { configurable: true, get: () => appState });
  jest.spyOn(AppState, "addEventListener").mockImplementation(((
    _: string,
    listener: (state: AppStateStatus) => void,
  ) => {
    listeners.add(listener);
    return { remove: () => listeners.delete(listener) };
  }) as typeof AppState.addEventListener);
  mockDismiss.mockReset().mockResolvedValue({ changed: true });
  client = new QueryClient();
  client.setQueryData(["chat-detail", "chat"], waiting);
  client.setQueryData(["recent-chats", ""], { chats: [waiting, other] });
});
afterEach(async () => {
  await act(async () => tree.unmount());
  tree = undefined as unknown as ReactTestRenderer;
  listeners.clear();
  client.clear();
  jest.restoreAllMocks();
});

it("marks the chat on screen read, and leaves it waiting on input", async () => {
  await show(true);
  expect(mockDismiss).toHaveBeenCalledTimes(1);
  expect(mockDismiss).toHaveBeenCalledWith({ chatId: "chat" });
  expect(client.getQueryData(["chat-detail", "chat"])).toEqual({ ...waiting, unread: false });
  expect(client.getQueryData(["recent-chats", ""])).toEqual({
    chats: [{ ...waiting, unread: false }, other],
  });
});

it.each(["background", "inactive"] as const)(
  "does not mark a chat read while the app is %s, only once it is back",
  async (state) => {
    appState = state;
    await show(true);
    expect(mockDismiss).not.toHaveBeenCalled();
    await moveApp("active");
    expect(mockDismiss).toHaveBeenCalledTimes(1);
  },
);

it("does not mark a chat read until it is on screen", async () => {
  await show(false);
  await moveApp("background");
  await moveApp("active");
  expect(mockDismiss).not.toHaveBeenCalled();
  await show(true);
  expect(mockDismiss).toHaveBeenCalledTimes(1);
});

it("keeps a failure quiet and asks again at the next look", async () => {
  mockDismiss.mockRejectedValueOnce(new Error("offline"));
  await show(true);
  await show(true);
  expect(mockDismiss).toHaveBeenCalledTimes(1);
  expect(client.getQueryData(["chat-detail", "chat"])).toBe(waiting);
  await show(false);
  await show(true);
  expect(mockDismiss).toHaveBeenCalledTimes(2);
});
