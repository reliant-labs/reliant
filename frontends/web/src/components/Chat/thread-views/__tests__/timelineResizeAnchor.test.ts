/**
 * shouldHoldReaderOnResize: which row resizes move scrollTop with them.
 *
 * The case it exists for: scrolling back through history, a row just above
 * the viewport finishes loading its image and grows. The library's default
 * leaves scrollTop alone while scrolling backward, so the growth shoved the
 * text the reader was looking at down by the image's height. Everything else
 * matches the default, notably a row spanning the fold (the streaming message,
 * which grows below the anchor) is never compensated.
 */

import { describe, expect, it } from "vitest";
import { shouldHoldReaderOnResize } from "../useTimelineVirtualizer";

/** The viewport's top at 1000px; `measured` keys have been measured before. */
function instance(measured: string[] = []) {
  return {
    scrollOffset: 1000,
    scrollAdjustments: 0,
    itemSizeCache: new Map(measured.map((key) => [key, 100])),
  };
}

const row = (key: string, start: number, end: number) => ({ key, start, end });

describe("shouldHoldReaderOnResize", () => {
  it("compensates a re-measured row wholly above the viewport", () => {
    expect(shouldHoldReaderOnResize(row("a", 800, 900), instance(["a"]))).toBe(true);
    expect(shouldHoldReaderOnResize(row("a", 900, 1000), instance(["a"]))).toBe(true);
  });

  it("never compensates a re-measured row spanning the viewport's top edge", () => {
    expect(shouldHoldReaderOnResize(row("a", 950, 1050), instance(["a"]))).toBe(false);
  });

  it("never compensates a row in or below the viewport", () => {
    expect(shouldHoldReaderOnResize(row("a", 1000, 1100), instance(["a"]))).toBe(false);
    expect(shouldHoldReaderOnResize(row("b", 1200, 1300), instance())).toBe(false);
  });

  it("compensates a first measurement whose top is above the viewport, spanning or not", () => {
    expect(shouldHoldReaderOnResize(row("b", 950, 1050), instance())).toBe(true);
    expect(shouldHoldReaderOnResize(row("b", 500, 600), instance())).toBe(true);
  });

  it("reads the viewport top including adjustments not yet written", () => {
    const pending = { ...instance(["a"]), scrollAdjustments: 200 };
    // At 1000 this row spans the edge; with 200px of pending correction the
    // viewport's top is 1200, so it is wholly above.
    expect(shouldHoldReaderOnResize(row("a", 950, 1050), pending)).toBe(true);
  });
});
