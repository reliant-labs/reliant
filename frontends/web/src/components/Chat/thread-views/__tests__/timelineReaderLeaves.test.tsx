/**
 * holdEnd (the call screen): a reader who leaves the end makes the hook write
 * into the virtualizer's private state. Run against the real virtualizer, so
 * an update that renames or removes a field it touches fails here.
 */

import { act, renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useTimelineVirtualizer } from "../useTimelineVirtualizer";

beforeEach(() => {
  // jsdom has none, and without one the hook does not hold the end.
  vi.stubGlobal("ResizeObserver", class {
    observe() {}
    unobserve() {}
    disconnect() {}
  });
  return () => vi.unstubAllGlobals();
});

/** At the end of a 3000px transcript. */
function scrollerAtEnd(): HTMLDivElement {
  const el = document.createElement("div");
  Object.defineProperty(el, "scrollHeight", { configurable: true, value: 3000 });
  Object.defineProperty(el, "clientHeight", { configurable: true, value: 800 });
  Object.defineProperty(el, "scrollTop", { configurable: true, writable: true, value: 2200 });
  el.scrollTo = () => {};
  return el;
}

describe("useTimelineVirtualizer, a reader leaving the held end", () => {
  it.each([0, 40])("tells the virtualizer where they are, with %ipx of correction held back", (held) => {
    const scroller = scrollerAtEnd();
    const { result, rerender } = renderHook(() =>
      useTimelineVirtualizer({ count: 10, getItemKey: (i) => String(i), paddingStart: 0, scrollPaddingStart: 0, holdEnd: true }),
    );
    act(() => result.current.scrollerRef(scroller));
    const virtualizer = result.current.virtualizer as unknown as Record<string, unknown>;
    for (const field of ["scrollState", "_clampedAdjustment", "_holdOffset"]) expect(field in virtualizer, field).toBe(true);

    virtualizer._holdOffset = held;
    act(() => {
      scroller.dispatchEvent(new WheelEvent("wheel", { deltaY: -700 }));
      scroller.scrollTop = 1500;
    });
    // The next render reads the scroller, before any scroll event.
    rerender();
    expect(virtualizer.scrollOffset).toBe(1500 + held);
    expect(virtualizer.scrollState).toBeNull();
  });
});
