/**
 * useTimelineVirtualizer with floating chrome insets: the composer band's
 * height is reserved after the footer (so "the end" is the last row resting
 * above the composer), growth there follows a reader at the end, and a change
 * in the top bar's height moves the reader with the rows instead of letting
 * them jump — or silently dropping them off the end.
 */

import { act, renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useTimelineVirtualizer } from "../useTimelineVirtualizer";

const { virtualizer, lastOptions } = vi.hoisted(() => ({
  virtualizer: {
    scrollToEnd: vi.fn(),
    scrollBy: vi.fn(),
    containerRef: () => {},
    scrollElement: null as HTMLElement | null,
  },
  lastOptions: { current: null as null | Record<string, unknown> },
}));

vi.mock("@tanstack/react-virtual", () => ({
  elementScroll: (offset: number, _options: unknown, instance: { scrollElement: HTMLElement }) => {
    instance.scrollElement.scrollTop = offset;
  },
  useVirtualizer: (options: Record<string, unknown>) => {
    lastOptions.current = options;
    return virtualizer;
  },
}));

/** A scroller `distance` px short of the end of a 3000px transcript. */
function scrollerAt(distance: number): HTMLDivElement {
  const el = document.createElement("div");
  Object.defineProperty(el, "scrollHeight", { configurable: true, value: 3000 });
  Object.defineProperty(el, "clientHeight", { configurable: true, value: 800 });
  Object.defineProperty(el, "scrollTop", { configurable: true, writable: true, value: 2200 - distance });
  return el;
}

function setup(initial: { paddingStart: number; endInset: number }, scroller = scrollerAt(0)) {
  const hook = renderHook((props: { paddingStart: number; endInset: number }) =>
    useTimelineVirtualizer({
      count: 10,
      getItemKey: (i) => String(i),
      paddingStart: props.paddingStart,
      scrollPaddingStart: props.paddingStart,
      endInset: props.endInset,
    }),
  { initialProps: initial });
  act(() => hook.result.current.scrollerRef(scroller));
  virtualizer.scrollToEnd.mockClear();
  virtualizer.scrollBy.mockClear();
  return { ...hook, scroller };
}

/** The reader scrolls, and the virtualizer's onChange re-reads "at the end". */
function scrolled(scroller: HTMLDivElement) {
  scroller.dispatchEvent(new Event("wheel"));
  const onChange = lastOptions.current?.onChange as (instance: { scrollElement: HTMLElement }) => void;
  act(() => onChange({ scrollElement: scroller }));
}

beforeEach(() => {
  lastOptions.current = null;
});

describe("useTimelineVirtualizer insets", () => {
  it("reserves the composer band after the footer and as the end's scroll padding", () => {
    setup({ paddingStart: 80, endInset: 120 });
    expect(lastOptions.current?.paddingEnd).toBe(120);
    expect(lastOptions.current?.scrollPaddingEnd).toBe(120);
  });

  it("follows the end when the composer band grows while at the end", () => {
    const { rerender, scroller } = setup({ paddingStart: 80, endInset: 120 });
    // The band grew a line: the DOM's end moved 24px below the reader.
    Object.defineProperty(scroller, "scrollHeight", { configurable: true, value: 3024 });
    rerender({ paddingStart: 80, endInset: 144 });
    expect(virtualizer.scrollToEnd).toHaveBeenCalledTimes(1);
  });

  it("leaves a scrolled-up reader alone when the composer band grows", () => {
    const scroller = scrollerAt(600);
    const { rerender } = setup({ paddingStart: 80, endInset: 120 }, scroller);
    scrolled(scroller);
    Object.defineProperty(scroller, "scrollHeight", { configurable: true, value: 3024 });
    rerender({ paddingStart: 80, endInset: 144 });
    expect(virtualizer.scrollToEnd).not.toHaveBeenCalled();
  });

  it("keeps a reader at the end following when the top bar changes height", () => {
    const { rerender } = setup({ paddingStart: 80, endInset: 120 });
    rerender({ paddingStart: 96, endInset: 120 });
    expect(virtualizer.scrollToEnd).toHaveBeenCalledTimes(1);
    expect(virtualizer.scrollBy).not.toHaveBeenCalled();
  });

  it("keeps opening at the end when the top bar is first measured before the opening scroll has landed", () => {
    // A chat reopened with its messages already loaded: rows mount before the floating bar is measured.
    const scroller = scrollerAt(600);
    const { rerender } = setup({ paddingStart: 0, endInset: 0 }, scroller);
    const onChange = lastOptions.current?.onChange as (instance: { scrollElement: HTMLElement }) => void;
    act(() => onChange({ scrollElement: scroller })); // still on the way
    rerender({ paddingStart: 48, endInset: 120 });
    expect(virtualizer.scrollToEnd).toHaveBeenCalled();
    expect(virtualizer.scrollBy).not.toHaveBeenCalled();
  });

  it("holds a scrolled-up reader on the same text when the top bar changes height", () => {
    const scroller = scrollerAt(600);
    const { rerender, result } = setup({ paddingStart: 80, endInset: 120 }, scroller);
    scrolled(scroller);
    expect(result.current.atBottom).toBe(false);

    rerender({ paddingStart: 96, endInset: 120 });
    expect(virtualizer.scrollBy).toHaveBeenCalledWith(16, expect.anything());
    rerender({ paddingStart: 80, endInset: 120 });
    expect(virtualizer.scrollBy).toHaveBeenLastCalledWith(-16, expect.anything());
    expect(virtualizer.scrollToEnd).not.toHaveBeenCalled();
  });
});

describe("useTimelineVirtualizer holding the end (the call screen)", () => {
  // jsdom has none, and without one the hook does not hold the end.
  let resized = () => {};
  beforeEach(() => {
    vi.stubGlobal("ResizeObserver", class {
      constructor(callback: () => void) { resized = callback; }
      observe() {}
      disconnect() {}
    });
    return () => vi.unstubAllGlobals();
  });

  /** On a call, at the end; `follow` is the virtualizer's scroll to the end, `reads` its onChange. */
  function onCall() {
    const scroller = scrollerAt(0);
    const hook = renderHook(() => useTimelineVirtualizer({ count: 10, getItemKey: (i) => String(i), paddingStart: 0, scrollPaddingStart: 0, holdEnd: true }));
    act(() => hook.result.current.scrollerRef(scroller));
    virtualizer.scrollElement = scroller;
    const options = () => lastOptions.current as { onChange: (i: unknown) => void; scrollToFn: (offset: number, options: object, i: unknown) => void };
    const reads = () => act(() => options().onChange(virtualizer));
    reads();
    return { ...hook, scroller, reads, follow: () => options().scrollToFn(scroller.scrollHeight - 800, {}, virtualizer) };
  }
  const grows = (scroller: HTMLElement, to: number) => Object.defineProperty(scroller, "scrollHeight", { configurable: true, value: to });

  it("does not take back a reader who scrolled up as a line grew, before the scroll event", () => {
    const { result, scroller, reads, follow } = onCall();
    grows(scroller, 3040);
    scroller.dispatchEvent(new WheelEvent("wheel", { deltaY: -700 }));
    scroller.scrollTop = 1500;
    follow();
    expect(scroller.scrollTop).toBe(1500);
    reads();
    expect(result.current.atBottom).toBe(false);
  });

  it("says that the reader left on their scroll itself, though the virtualizer says nothing", () => {
    const { result, scroller } = onCall();
    grows(scroller, 3040);
    scroller.dispatchEvent(new WheelEvent("wheel", { deltaY: -700 }));
    scroller.scrollTop = 1500;
    act(() => void scroller.dispatchEvent(new Event("scroll")));
    expect(result.current.atBottom).toBe(false);
    scroller.scrollTop = 2240;
    act(() => void scroller.dispatchEvent(new Event("scroll")));
    expect(result.current.atBottom).toBe(true);
  });

  it("holds the end when the browser moves the page up, because it got shorter and longer again", () => {
    const { result, scroller, reads, follow } = onCall();
    scroller.scrollTop = 1985; // as far down as it went for a moment
    grows(scroller, 2797);
    act(() => void scroller.dispatchEvent(new Event("scroll")));
    reads();
    expect(result.current.atBottom).toBe(true);
    follow();
    expect(scroller.scrollTop).toBe(1997);
  });

  it("goes back to the end when a card closes and the browser moved the page up", () => {
    const { result, scroller, reads, follow } = onCall();
    grows(scroller, 2853);
    scroller.scrollTop = 1985; // it was shorter still for a moment
    act(() => void scroller.dispatchEvent(new Event("scroll")));
    virtualizer.scrollToEnd.mockImplementationOnce(follow);
    act(() => resized());
    reads();
    expect(scroller.scrollTop).toBe(2053);
    expect(result.current.atBottom).toBe(true);
  });

  it("follows a reader who did not move, and one who went back to the end", () => {
    const { result, scroller, reads, follow } = onCall();
    grows(scroller, 3040);
    reads();
    expect(result.current.atBottom).toBe(true);
    follow();
    expect(scroller.scrollTop).toBe(2240);

    scroller.dispatchEvent(new KeyboardEvent("keydown", { key: "PageUp" }));
    scroller.scrollTop = 1500;
    reads();
    expect(result.current.atBottom).toBe(false);
    act(() => result.current.scrollToBottom());
    follow();
    reads();
    expect(scroller.scrollTop).toBe(2240);
    expect(result.current.atBottom).toBe(true);
  });
});
