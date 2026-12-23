/**
 * The Monaco prefetch never competes with the page being opened: it starts
 * after the router's first navigation resolved AND the page's own requests
 * have stopped, not on the window's `load` event (which fires before the
 * route's chunks are requested).
 */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const getMonaco = vi.hoisted(() => vi.fn(() => Promise.resolve({})));
vi.mock("../monacoManager", () => ({ monacoManager: { getMonaco } }));

import { MAX_WAIT_MS, prefetchMonacoAfterFirstPage, QUIET_MS } from "../monacoPrefetch";

let resourceFinished: () => void;
class FakeObserver {
  constructor(callback: () => void) {
    resourceFinished = callback;
  }
  observe() {}
  disconnect() {
    resourceFinished = () => {};
  }
}

function fakeRouter() {
  const listeners = new Set<() => void>();
  return {
    subscribe: (_event: "onResolved", listener: () => void) => {
      listeners.add(listener);
      return () => void listeners.delete(listener);
    },
    resolve: () => [...listeners].forEach((listener) => listener()),
  };
}

beforeEach(() => {
  vi.useFakeTimers();
  vi.stubGlobal("PerformanceObserver", FakeObserver);
  vi.stubGlobal("requestIdleCallback", (callback: () => void) => setTimeout(callback, 0));
  resourceFinished = () => {};
  getMonaco.mockClear();
  window.history.replaceState(null, "", "/projects");
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  window.history.replaceState(null, "", "/");
});

describe("prefetchMonacoAfterFirstPage", () => {
  it("does not start on the load event, however long the first page takes", () => {
    prefetchMonacoAfterFirstPage(fakeRouter());
    window.dispatchEvent(new Event("load"));
    vi.advanceTimersByTime(10 * MAX_WAIT_MS);
    expect(getMonaco).not.toHaveBeenCalled();
  });

  it("waits for the page's own requests to stop, then loads once", () => {
    const router = fakeRouter();
    prefetchMonacoAfterFirstPage(router);
    router.resolve();
    for (let i = 0; i < 3; i++) {
      vi.advanceTimersByTime(QUIET_MS - 100);
      resourceFinished();
    }
    expect(getMonaco).not.toHaveBeenCalled();
    vi.advanceTimersByTime(QUIET_MS + 1);
    expect(getMonaco).toHaveBeenCalledOnce();
    router.resolve();
    vi.advanceTimersByTime(2 * MAX_WAIT_MS);
    expect(getMonaco).toHaveBeenCalledOnce();
  });

  it("still loads on a page that never goes quiet", () => {
    const router = fakeRouter();
    prefetchMonacoAfterFirstPage(router);
    router.resolve();
    for (let waited = 0; waited <= MAX_WAIT_MS; waited += 1_000) {
      resourceFinished();
      vi.advanceTimersByTime(1_000);
    }
    expect(getMonaco).toHaveBeenCalledOnce();
  });

  it("loads nothing on a surface with no editor", () => {
    window.history.replaceState(null, "", "/m/chats");
    const router = fakeRouter();
    prefetchMonacoAfterFirstPage(router);
    router.resolve();
    vi.advanceTimersByTime(2 * MAX_WAIT_MS);
    expect(getMonaco).not.toHaveBeenCalled();
  });
});
