// Copyright (c) 2026 Reliant Labs

/** The push worker itself (public/push-notifications/sw.js), run as a browser runs it: a plain script with a `self`. */

import { readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it, vi } from "vitest";

const SOURCE = readFileSync(join(process.cwd(), "public/push-notifications/sw.js"), "utf8");

type Answer = "showing" | "free" | "busy" | null;

function fakeWindow(answer: Answer) {
  const opened: string[] = [];
  return {
    opened,
    focus: vi.fn(async () => {}),
    postMessage: (message: { type: string; path: string }, transfer?: { reply: (answer: unknown) => void }[]) => {
      if (message.type === "reliant:push-ask" && answer !== null) transfer![0].reply(answer);
      if (message.type === "reliant:push-open") opened.push(message.path);
    },
  };
}

class FakeChannel {
  port1: { onmessage?: (event: { data: unknown }) => void } = {};
  port2 = { reply: (data: unknown) => this.port1.onmessage?.({ data }) };
}

type WorkerState = boolean | "open-error" | "read-error" | "open-throw" | "transaction-throw" | "abort";

/** The one value the worker reads, or a browser that cannot read its state. */
function fakeIndexedDB(silent: WorkerState) {
  const answer = (request: { onsuccess?: () => void; onerror?: () => void }, fail: boolean) => {
    queueMicrotask(() => (fail ? request.onerror?.() : request.onsuccess?.()));
    return request;
  };
  const store = { get: () => answer({ result: silent === true || undefined } as object, silent === "read-error") };
  const database = {
    transaction: () => {
      if (silent === "transaction-throw") throw new Error("unavailable");
      const transaction = {
        onabort: undefined as (() => void) | undefined,
        objectStore: () => store,
      };
      if (silent === "abort") {
        queueMicrotask(() => transaction.onabort?.());
      }
      return transaction;
    },
    close: () => {},
  };
  return {
    open: () => {
      if (silent === "open-throw") throw new Error("unavailable");
      return answer({ result: database } as object, silent === "open-error");
    },
  };
}

function worker(windows: ReturnType<typeof fakeWindow>[] = [], silent: WorkerState = false) {
  const handlers: Record<string, (event: unknown) => void> = {};
  const showNotification = vi.fn(async (_title: string, _options: { tag?: string; data: { path: string } }) => {});
  const openWindow = vi.fn(async () => {});
  const unsubscribe = vi.fn(async () => true);
  const unregister = vi.fn(async () => true);
  const self = {
    addEventListener: (type: string, handler: (event: unknown) => void) => void (handlers[type] = handler),
    skipWaiting: vi.fn(),
    location: { origin: "https://app.example" },
    indexedDB: fakeIndexedDB(silent),
    registration: { showNotification, unregister, pushManager: { getSubscription: async () => ({ unsubscribe }) } },
    clients: { matchAll: async () => windows, openWindow },
  };
  new Function("self", "MessageChannel", SOURCE)(self, FakeChannel);
  const fire = async (type: string, event: object) => {
    let done: Promise<unknown> = Promise.resolve();
    handlers[type]({ ...event, waitUntil: (promise: Promise<unknown>) => void (done = promise) });
    await done;
  };
  return {
    handlers,
    showNotification,
    openWindow,
    unsubscribe,
    unregister,
    push: (text?: string) => fire("push", { data: text === undefined ? null : { json: () => JSON.parse(text) as unknown } }),
    click: (path: unknown) => fire("notificationclick", { notification: { close: vi.fn(), data: { path } } }),
  };
}

describe("the push worker", () => {
  it("never handles a page load, a fetch or a cache", () => {
    expect(Object.keys(worker().handlers).sort()).toEqual(["install", "notificationclick", "push"]);
    expect(SOURCE).not.toMatch(/\bcaches\b|clients\.claim/);
  });

  it("shows the title, tagged by the message", async () => {
    const w = worker();
    await w.push(`{"id":"m-1","title":"An agent is waiting","path":"/o/org-1/inbox"}`);
    const [title, options] = w.showNotification.mock.calls[0];
    expect(title).toBe("An agent is waiting");
    expect(options).toMatchObject({ tag: "m-1", data: { path: "/o/org-1/inbox" } });
  });

  it.each([undefined, "{", "null", `{"title":1,"path":2,"id":{}}`])("still shows something for %s", async (text) => {
    const w = worker();
    await w.push(text);
    expect(w.showNotification).toHaveBeenCalledTimes(1);
    expect(w.showNotification.mock.calls[0][1].data.path).toBe("/inbox");
  });

  it("shows nothing for a person who left, and ends their subscription", async () => {
    const w = worker([], true);
    w.unsubscribe.mockRejectedValueOnce(new Error("offline"));
    await w.push(`{"id":"m-1","title":"An agent is waiting","path":"/o/org-1/inbox"}`);
    expect(w.showNotification).not.toHaveBeenCalled();
    expect(w.unsubscribe).toHaveBeenCalled();
    expect(w.unregister).toHaveBeenCalled();
  });

  it.each(["open-error", "read-error", "open-throw", "transaction-throw", "abort"] as const)(
    "shows nothing and retries cleanup when state fails with %s, even after a failed release",
    async (failure) => {
      const w = worker([], failure);
      w.unsubscribe.mockRejectedValueOnce(new Error("offline"));
      w.unregister.mockRejectedValueOnce(new Error("offline"));
      await w.push(`{"id":"m-1","title":"An agent is waiting"}`);
      expect(w.showNotification).not.toHaveBeenCalled();
      expect(w.unsubscribe).toHaveBeenCalledTimes(1);
      expect(w.unregister).toHaveBeenCalledTimes(1);

      await w.push(`{"id":"m-2","title":"The previous person's message"}`);
      expect(w.showNotification).not.toHaveBeenCalled();
      expect(w.unsubscribe).toHaveBeenCalledTimes(2);
      expect(w.unregister).toHaveBeenCalledTimes(2);
    },
  );

  it.each(["/o/org-1/inbox?projects=all", "/o/org-1/c/1?thread=2#end"])(
    "opens %s unchanged, from the push to a new window when none is open",
    async (path) => {
      const w = worker();
      await w.push(JSON.stringify({ id: "m-1", title: "t", path }));
      await w.click(w.showNotification.mock.calls[0][1].data.path);
      expect(w.openWindow).toHaveBeenCalledExactlyOnceWith(path);
    },
  );

  it.each(["https://evil.example/x", "//evil.example/x", "/\\evil.example/x", "javascript:alert(1)", undefined])(
    "opens the Inbox, never another site, for %s",
    async (path) => {
      const w = worker();
      await w.click(path);
      expect(w.openWindow).toHaveBeenCalledExactlyOnceWith("/inbox");
    },
  );

  it("prefers the window already showing the page, and only focuses it", async () => {
    const [free, showing] = [fakeWindow("free"), fakeWindow("showing")];
    const w = worker([free, showing]);
    await w.click("/inbox");
    expect(showing.focus).toHaveBeenCalled();
    expect([...free.opened, ...showing.opened]).toEqual([]);
    expect(w.openWindow).not.toHaveBeenCalled();
  });

  it("uses a free window past a busy one", async () => {
    const [busy, free] = [fakeWindow("busy"), fakeWindow("free")];
    await worker([busy, free]).click("/o/org-2/inbox?projects=all");
    expect(free.opened).toEqual(["/o/org-2/inbox?projects=all"]);
    expect(free.focus).toHaveBeenCalled();
    expect(busy.focus).not.toHaveBeenCalled();
  });

  it("leaves busy and silent windows alone", async () => {
    const windows = [fakeWindow("busy"), fakeWindow(null)];
    const w = worker(windows);
    await w.click("/inbox");
    expect(w.openWindow).toHaveBeenCalledExactlyOnceWith("/inbox");
    expect(windows.flatMap((x) => x.opened)).toEqual([]);
  });
});
