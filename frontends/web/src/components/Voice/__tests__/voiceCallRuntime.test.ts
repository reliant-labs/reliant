// Copyright (c) 2026 Reliant Labs

/** What the app gives a call of the browser's: the question before the page goes, and the call's chat known at once. */

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { ChatSchema, StartChatResponseSchema } from "../../../gen/reliant/v1/chat_pb";

const startChat = vi.hoisted(() => vi.fn());
vi.mock("../../../lib/connect", async (original) => ({
  ...(await original<typeof import("../../../lib/connect")>()),
  connectClient: () => ({ startChat }),
}));

import { getChatFromCache } from "../../../hooks/chat-queries";
import { queryClient } from "../../../lib/query-client";
import { resetSessionOwnerForTests, setSessionOwner } from "../../../lib/auth/sessionOwner";
import { browserVoiceCallDeps } from "../voiceCallRuntime";
import { withAppNavigation } from "../../../lib/appNavigation";

afterEach(() => {
  vi.unstubAllGlobals();
  queryClient.clear();
  resetSessionOwnerForTests();
});

describe("before the page goes", () => {
  let navigation: EventTarget;
  let release = () => {};
  beforeEach(() => {
    navigation = new EventTarget();
    vi.stubGlobal("navigation", navigation);
  });
  afterEach(() => release());

  const navigates = (navigationType: string, sameDocument = false, downloadRequest: string | null = null) => {
    const controller = new AbortController();
    navigation.dispatchEvent(Object.assign(new Event("navigate"), { navigationType, downloadRequest, destination: { sameDocument }, signal: controller.signal }));
    return controller;
  };
  const withAppNavigate = (type: string) => withAppNavigation(() => navigates(type));
  /** Whether the browser asks. */
  const asks = () => !window.dispatchEvent(new Event("beforeunload", { cancelable: true }));
  const hold = () => (release = browserVoiceCallDeps().askBeforeLeaving!());

  it("asks on a reload or a closed tab, until the call is over", () => {
    hold();
    expect(asks()).toBe(true);
    navigates("push", true); // another page of the app
    navigates("push", false, "report.csv"); // a download
    expect(asks()).toBe(true);
    release();
    expect(asks()).toBe(false);
  });

  it.each(["reload", "push", "replace", "traverse"])("asks for a browser/user %s even when navigate fires", (type) => {
    hold();
    navigates(type);
    expect(asks()).toBe(true);
  });

  it.each(["reload", "push", "replace"])("does not ask for an explicitly app-initiated %s, and asks again after", (type) => {
    hold();
    withAppNavigation(() => navigates(type));
    expect(asks()).toBe(false);
    expect(asks()).toBe(true);
  });

  it("asks again after a navigation is stopped before unloading", () => {
    hold();
    const pending = withAppNavigate("push");
    pending.abort();
    expect(asks()).toBe(true);
  });

  it.each(["navigateerror", "navigatesuccess"])("asks again after %s without unloading", (event) => {
    hold();
    withAppNavigate("push");
    navigation.dispatchEvent(new Event(event));
    expect(asks()).toBe(true);
  });

  it("does not let an old navigation's cancellation clear a new exemption", () => {
    hold();
    const previous = withAppNavigate("push");
    withAppNavigate("reload");
    previous.abort();
    expect(asks()).toBe(false);
    expect(asks()).toBe(true);
  });

  it("asks nothing where the two cannot be told apart, or in the desktop app", () => {
    vi.stubGlobal("navigation", undefined);
    hold();
    expect(asks()).toBe(false);
    vi.stubGlobal("navigation", navigation);
    vi.stubGlobal("electronAPI", {});
    hold();
    expect(asks()).toBe(false);
  });
});

describe("the call's new chat", () => {
  const made = () => create(StartChatResponseSchema, { chat: create(ChatSchema, { id: "c1", title: "Voice call", phoneChat: true }) });

  it("is known before its page asks for it", async () => {
    setSessionOwner("user-1");
    startChat.mockResolvedValue(made());
    await browserVoiceCallDeps().clients.chat.startChat({});
    expect(getChatFromCache("c1")).toMatchObject({ id: "c1", title: "Voice call" });
  });

  it("is not told to the account that signed in meanwhile", async () => {
    setSessionOwner("user-1");
    startChat.mockImplementation(async () => {
      setSessionOwner("user-2");
      return made();
    });
    await browserVoiceCallDeps().clients.chat.startChat({});
    expect(getChatFromCache("c1")).toBeUndefined();
  });
});
