import { beforeEach, expect, jest, test } from "@jest/globals";
import * as Notifications from "expo-notifications";
import {
  notificationTarget,
  startNotificationRouting,
  subscribeNotificationTarget,
} from "../src/lib/notification-routing";

jest.mock("expo-notifications", () => ({
  DEFAULT_ACTION_IDENTIFIER: "default",
  addNotificationResponseReceivedListener: jest.fn(),
  getLastNotificationResponse: jest.fn(),
  clearLastNotificationResponse: jest.fn(),
}));

const add = jest.mocked(Notifications.addNotificationResponseReceivedListener);
const last = jest.mocked(Notifications.getLastNotificationResponse);
const clear = jest.mocked(Notifications.clearLastNotificationResponse);
const response = (path: string, date = Date.now(), actionIdentifier = "default") =>
  ({
    actionIdentifier,
    notification: { date, request: { content: { data: { path } } } },
  }) as unknown as Notifications.NotificationResponse;

beforeEach(() => {
  jest.clearAllMocks();
  last.mockReturnValue(null);
  add.mockReturnValue({ remove: jest.fn() });
});

test("accepts only supported backend paths, never arbitrary URLs", () => {
  expect(notificationTarget({ path: "/o/org-1/c/chat-1" })).toEqual({
    kind: "chat",
    chatId: "chat-1",
  });
  expect(notificationTarget({ path: "/c/chat_2" })).toEqual({ kind: "chat", chatId: "chat_2" });
  // Chat identity resolves via GetChat even if its old org segment is invalid.
  expect(notificationTarget({ path: "/o/%2F/c/moved" })).toEqual({ kind: "chat", chatId: "moved" });
  expect(notificationTarget({ path: "/o/%C0/c/moved" })).toEqual({ kind: "chat", chatId: "moved" });
  expect(notificationTarget({ path: "/inbox" })).toEqual({ kind: "inbox" });
  expect(notificationTarget({ path: "/o/org/inbox?projects=all" })).toEqual({
    kind: "inbox",
    orgSegment: "org",
  });
  expect(notificationTarget({ path: "/o/team%2Db/workflows/runs/one" })).toEqual({
    kind: "inbox",
    orgSegment: "team-b",
  });
  for (const path of [
    "https://evil.test/c/a",
    "//evil.test/c/a",
    "/c/../admin",
    "/c/a?x=1",
    "/c/%2f",
    "/o/%2F/inbox",
    "/o/%C0/inbox",
    "/other",
  ]) {
    expect(notificationTarget({ path })).toBeNull();
  }
});

test("holds a cold tap until signed in and consumes it once", () => {
  last.mockReturnValue(response("/c/cold"));
  const stop = startNotificationRouting();
  const listener = jest.fn();
  const unsubscribe = subscribeNotificationTarget(listener);
  expect(listener).toHaveBeenCalledWith({ kind: "chat", chatId: "cold" });
  expect(clear).toHaveBeenCalledTimes(1);
  unsubscribe();
  const another = jest.fn();
  const unsubscribeAgain = subscribeNotificationTarget(another);
  expect(another).not.toHaveBeenCalled();
  unsubscribeAgain();
  stop();
});

test("delivers a warm tap while subscribed, retaining taps while signed out", () => {
  const stop = startNotificationRouting();
  const handle = add.mock.calls[0][0];
  const listener = jest.fn();
  const unsubscribe = subscribeNotificationTarget(listener);
  handle(response("/c/warm"));
  expect(listener).toHaveBeenCalledWith({ kind: "chat", chatId: "warm" });
  unsubscribe();
  handle(response("/c/held"));
  const next = jest.fn();
  const unsubscribeNext = subscribeNotificationTarget(next);
  expect(next).toHaveBeenCalledWith({ kind: "chat", chatId: "held" });
  unsubscribeNext();
  stop();
});

test("preserves the Inbox organization for cold and warm notification taps", () => {
  last.mockReturnValue(response("/o/team%2Db/inbox"));
  const stop = startNotificationRouting();
  const listener = jest.fn();
  const unsubscribe = subscribeNotificationTarget(listener);
  expect(listener).toHaveBeenNthCalledWith(1, { kind: "inbox", orgSegment: "team-b" });
  add.mock.calls[0][0](response("/o/team-c/workflows/runs/run-1"));
  expect(listener).toHaveBeenNthCalledWith(2, { kind: "inbox", orgSegment: "team-c" });
  unsubscribe();
  stop();
});

test("ignores expired responses and unsupported actions", () => {
  const stop = startNotificationRouting();
  const handle = add.mock.calls[0][0];
  const listener = jest.fn();
  const unsubscribe = subscribeNotificationTarget(listener);
  handle(response("/c/old", Date.now() - 86_400_001));
  handle(response("/c/action", Date.now(), "other"));
  expect(listener).not.toHaveBeenCalled();
  unsubscribe();
  stop();
});

test("drops a held response that expires before sign in", () => {
  jest.useFakeTimers();
  const stop = startNotificationRouting();
  add.mock.calls[0][0](response("/c/held"));
  jest.advanceTimersByTime(86_400_001);
  const listener = jest.fn();
  const unsubscribe = subscribeNotificationTarget(listener);
  expect(listener).not.toHaveBeenCalled();
  unsubscribe();
  stop();
  jest.useRealTimers();
});
