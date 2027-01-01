/**
 * Virtualization and scroll-follow for the chat transcript.
 *
 * The transcript must do three things at once, and every earlier attempt got
 * one of them wrong:
 *
 *   1. Render only what is near the viewport — a long chat is thousands of
 *      rows, and mounting all of them stalls the main thread.
 *   2. Stay pinned to the bottom while the newest row streams, WITHOUT a
 *      visible lurch.
 *   3. Hold the reader's place when they have scrolled up — including when
 *      rows above them are measured, grow, or older pages are prepended.
 *
 * react-virtuoso did 1 and 3, but corrected 2 a frame late: it only scrolled
 * after the bottom drifted past `atBottomThreshold`, and issued that scroll
 * from requestAnimationFrame — so every streamed delta painted below the fold
 * first and snapped into view after. That staircase WAS the jitter: measured
 * on the real timeline, every painted frame of a stream landed off the bottom
 * (worst 186px for plain text, 644px when tool/diff cards expanded mid-turn).
 *
 * @tanstack/virtual-core with `anchorTo: "end"` does all three, and corrects
 * in the right place: row resizes are measured in a ResizeObserver and the
 * scroll adjustment is applied SYNCHRONOUSLY in that callback — after layout,
 * before paint — so the frame that paints the growth already paints it at the
 * bottom. It also compensates rows measured or resized ABOVE the viewport
 * (holding a scrolled-up reader still, including in WebKit, which has no CSS
 * scroll anchoring), deliberately leaves alone a row that merely spans the
 * fold (the streaming message), and defers corrections during iOS momentum.
 *
 * So the virtualizer is the ONLY writer of scrollTop. The footer (thinking
 * indicator, approval prompt) is not a row, but its measured height is fed in
 * as `paddingEnd`, so "the end" the virtualizer pins to includes it.
 *
 * Floating chrome (the mobile chat screen, floatingChrome.tsx) overlays the
 * scroller's top and bottom edges. Its heights are fed in as part of
 * paddingStart / paddingEnd and as the scroll paddings, so "the end" is the
 * last row resting fully ABOVE the composer and a jump aligns a row BELOW the
 * top bar — the geometry the virtualizer reasons about is the real one, not a
 * CSS padding it cannot see.
 *
 * Following is position-based: within END_THRESHOLD_PX of the end means
 * following. Scrolling up stops it; reaching the bottom resumes it. A held
 * primary-button press in the transcript suspends it until release, so a
 * drag-selection is never scrolled under a still cursor.
 */

import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { elementScroll, useVirtualizer, type ReactVirtualizer, type VirtualItem, type Virtualizer } from "@tanstack/react-virtual";

/** Within this many px of the end counts as "at the bottom" (following). */
export const END_THRESHOLD_PX = 4;

/** How long the scroll that opens a transcript at its end may take to land. */
const OPENING_MS = 1000;

/**
 * While a press is held, no position counts as "at the end": the
 * virtualizer's at-end checks compare a non-negative distance against this.
 */
const SUSPENDED_THRESHOLD_PX = -1;

/**
 * Starting height guess for an unmeasured row; corrected on first measure.
 * Measured on the visual baseline's fixture chat in the one chat style
 * (simplified, 1440×900): median row 48px, mean 125px (a fold or a short
 * answer is 37–67px; a long answer with a code block runs to 800). 96 sits
 * between them, so a scroll-back lands nearer than the old 160 did.
 */
const ESTIMATED_ROW_PX = 96;

/**
 * Rows rendered beyond the viewport each way.
 *
 * Measured, not guessed (2000 messages, wheel-scrolling up through history):
 * 2–3 rows beat react-virtuoso on every smoothness number; 6 fell
 * back to Virtuoso's level; 8 was clearly worse (p99 175ms, 227ms stalls),
 * because each wheel step mounts that many more markdown rows. Text selection
 * does not need a larger window: rows are measured and positioned, a held
 * press suspends following, and a re-render no longer rebuilds a row's DOM.
 */
const OVERSCAN_ROWS = 3;

/**
 * What the virtualizer still means to do to the scroll position: a scroll it
 * goes on correcting over the next frames, and an adjustment it could not make
 * yet. It can also hold a correction back while the scroller cannot take a
 * write (`_holdOffset`: how far its own offsets run ahead of scrollTop
 * meanwhile). Private in its types; it has no call to give them up.
 */
interface PendingScroll {
  scrollState: { align: string } | null;
  _clampedAdjustment: unknown;
  _holdOffset: number;
}

/** How long after the reader's wheel, touch or key a move up is still theirs. */
const READER_MS = 1000;

const KEYS_UP = new Set(["ArrowUp", "PageUp", "Home"]);

export interface TimelineVirtualizer {
  /** The React adapter's virtualizer: its containerRef sizes the virtual space. */
  virtualizer: ReactVirtualizer<HTMLDivElement, HTMLDivElement>;
  /** Ref for the element with `overflow-y: auto`. */
  scrollerRef: (element: HTMLDivElement | null) => void;
  /**
   * Ref for the footer. Render it inside the virtual container, absolutely
   * positioned at `bottom: 0`; its height is measured and reserved as
   * paddingEnd, so the virtualizer's end includes it.
   */
  footerRef: (element: HTMLDivElement | null) => void;
  /** The scroller element, once mounted. */
  scroller: HTMLDivElement | null;
  /** Whether the viewport is at the bottom (drives the scroll-to-bottom button). */
  atBottom: boolean;
  /** Jump to the very bottom (footer included); following resumes there. */
  scrollToBottom: () => void;
}

function distanceFromEnd(element: HTMLElement): number {
  return element.scrollHeight - element.clientHeight - element.scrollTop;
}

/**
 * How far below the start of the list the reader is: more than scrollTop while
 * the virtualizer holds a correction back (WebKit with a wheel or a finger in
 * motion), say a page of older messages that has just been added above.
 */
export function distanceFromStart(element: HTMLElement, virtualizer: object): number {
  return element.scrollTop + ((virtualizer as PendingScroll)._holdOffset || 0);
}

function sizeOf(element: HTMLElement): string {
  return `${element.scrollHeight}/${element.clientHeight}`;
}

/**
 * Whether a row's resize should move scrollTop by the same delta, so what the
 * reader sees stays still.
 *
 * The library's default is the same for a row measured for the first time
 * (compensate when its top is above the viewport) and for a row that spans the
 * fold (never: the streaming message grows at its bottom, below the anchor).
 * It differs for a row ENTIRELY above the viewport that re-measures: the
 * default skips it while scrolling backward. In a chat, scrolling backward is
 * reading history, and the row that re-measures above the viewport then is
 * one that just mounted and whose content arrived: an image replacing its
 * loading box (70px -> 517px). Uncompensated, that growth pushed everything
 * the reader was looking at down by the same amount, mid-scroll — the jag
 * the chat showed with images, measured at up to 461px a frame. A row wholly
 * above the viewport is never what the reader is looking at, so its resize is
 * always compensated, in either direction.
 */
export function shouldHoldReaderOnResize(
  item: Pick<VirtualItem, "key" | "start" | "end">,
  instance: { scrollOffset: number | null; itemSizeCache: Map<VirtualItem["key"], number> },
): boolean {
  const offset = instance.scrollOffset ?? 0;
  if (!instance.itemSizeCache.has(item.key)) return item.start < offset;
  return item.end <= offset;
}

export function useTimelineVirtualizer(params: {
  count: number;
  getItemKey: (index: number) => string;
  /**
   * Space reserved above the first row (the scroll-back loading header, plus
   * the floating top bar's height where the chrome floats).
   */
  paddingStart: number;
  /**
   * Height of what floats over the top of the viewport (the floating top bar
   * and the pinned user-message header). A jump that aligns a row to the
   * start lands it below them instead of underneath.
   */
  scrollPaddingStart: number;
  /**
   * Height of what floats over the bottom of the viewport (the floating
   * composer band); 0 where the composer docks below the scroller. Reserved
   * after the footer, so at the end the last row and the footer rest fully
   * above it, and reaching the end — not merely the scroller's bottom edge —
   * is what counts as following.
   */
  endInset?: number;
  /**
   * The viewport itself changes height as rows arrive (the call screen's rings
   * make room for the words). Position alone then says "not at the end" for a
   * reader who never scrolled, so following goes by what they did: it lasts
   * until they scroll away, and starts again at the end.
   */
  holdEnd?: boolean;
}): TimelineVirtualizer {
  const { count, getItemKey, paddingStart, scrollPaddingStart, endInset = 0, holdEnd = false } = params;
  const [scroller, setScroller] = useState<HTMLDivElement | null>(null);
  const [footer, setFooter] = useState<HTMLDivElement | null>(null);
  const [footerHeight, setFooterHeight] = useState(0);
  const [atBottom, setAtBottom] = useState(true);
  const atBottomRef = useRef(true);
  // When the opening scroll to the end began; null once it has landed. Until
  // then the reader is on the way to the end, wherever scrollTop is.
  const openingSinceRef = useRef<number | null>(null);
  // State, not a ref: the threshold is an option the adapter re-applies on
  // every render, so the suspension has to be part of what we render with.
  const [pressHeld, setPressHeld] = useState(false);
  const pressHeldRef = useRef(false);
  pressHeldRef.current = pressHeld;
  // holdEnd: the reader is at the end, or would be were it not for a change of size.
  const holdingRef = useRef(false);
  // The scrollTop a reader who left is measured from: where the end was.
  const heldTopRef = useRef(0);
  const instanceRef = useRef<Virtualizer<HTMLDivElement, HTMLDivElement> | null>(null);
  // Until when a move up is the reader's: they turned the wheel, say.
  const readerUntilRef = useRef(-Infinity);
  // The size as last read in the ResizeObserver callback.
  const sizeRef = useRef("");
  /**
   * holdEnd: reads from the scroller itself whether the reader has left the
   * end, and whether they did so just now. The browser moves scrollTop up too,
   * when the rows or the viewport shrink, so a move counts as theirs after
   * their own input, or while the size is as last read. The virtualizer goes by
   * the last scroll event, which may be yet to come, and would take them back
   * to the end; so it is told, and gives up what it meant to do.
   */
  const readerLeaves = (instance: Virtualizer<HTMLDivElement, HTMLDivElement>): boolean => {
    const element = instance.scrollElement;
    if (!element) return false;
    if (distanceFromEnd(element) <= END_THRESHOLD_PX) holdingRef.current = true;
    else if (
      holdingRef.current &&
      element.scrollTop < heldTopRef.current - 1 &&
      (performance.now() < readerUntilRef.current || sizeOf(element) === sizeRef.current)
    ) {
      holdingRef.current = false;
      instance.scrollOffset = distanceFromStart(element, instance);
      Object.assign<object, Omit<PendingScroll, "_holdOffset">>(instance, { scrollState: null, _clampedAdjustment: null });
      return true;
    } else return false;
    heldTopRef.current = element.scrollTop;
    return false;
  };
  const readerLeavesRef = useRef(readerLeaves);
  readerLeavesRef.current = readerLeaves;
  // setState only on a CHANGE: this runs on every scroll event, and an
  // unconditional setState would re-render the transcript on each one, undoing
  // directDomUpdates.
  const tellAtBottom = useCallback((next: boolean) => {
    if (next) openingSinceRef.current = null;
    if (next === atBottomRef.current) return;
    atBottomRef.current = next;
    setAtBottom(next);
  }, []);
  // Before the virtualizer takes the new rows, and decides whether to follow them.
  if (holdEnd && instanceRef.current) readerLeaves(instanceRef.current);

  const virtualizer = useVirtualizer<HTMLDivElement, HTMLDivElement>({
    count,
    getScrollElement: () => scroller,
    estimateSize: () => ESTIMATED_ROW_PX,
    getItemKey,
    overscan: OVERSCAN_ROWS,
    paddingStart,
    scrollPaddingStart,
    scrollPaddingEnd: endInset,
    // The footer lives in this reserved space, so the end includes it; the
    // floating composer band covers the space below it.
    paddingEnd: footerHeight + endInset,
    // Bottom-anchored: growth at the end while at the end keeps the end in
    // view; edits above the viewport keep the reader's row still; a prepend
    // (an older page) holds position.
    anchorTo: "end",
    // A NEW row arriving while at the end stays in view. Instant, never
    // smooth: a smooth scroll is retargeted by every streamed delta and reads
    // as rubber-banding.
    followOnAppend: "auto",
    scrollToFn: (offset, options, instance) => {
      if (holdEnd) {
        const align = (instance as unknown as PendingScroll).scrollState?.align;
        if (align && align !== "end") holdingRef.current = false; // a jump to a message
        else if (readerLeaves(instance)) return;
      }
      elementScroll(offset, options, instance);
      heldTopRef.current = instance.scrollElement?.scrollTop ?? 0;
    },
    scrollEndThreshold: pressHeld ? SUSPENDED_THRESHOLD_PX : END_THRESHOLD_PX,
    // Corrections in the ResizeObserver callback itself (pre-paint), not a
    // frame later. This is the library default; stated because it IS the fix.
    useAnimationFrameWithResizeObserver: false,
    // Scroll-only updates write row transforms and the container height
    // straight to the DOM; React re-renders the transcript only when the
    // RANGE of rendered rows changes. Without this, every scroll event
    // re-rendered every visible row (markdown included) — measured worst
    // stalls of ~230ms at 2000 messages versus Virtuoso's ~80.
    // Rows must therefore not set `transform`, and the container must not set
    // `height`, in JSX: the virtualizer owns both.
    directDomUpdates: true,
    directDomUpdatesMode: "transform",
    // Re-render through a plain state update, not flushSync. Rows are
    // measured from their ref callbacks, inside React's commit, and each
    // measurement notifies: with flushSync every one re-rendered the
    // transcript then and there, so mounting a screenful of rows (a chat
    // switch) re-rendered it once per row, ~50ms of a ~100ms commit. A state
    // update made during the commit is still applied before the browser
    // paints (React flushes sync work before it yields), once.
    useFlushSync: false,
    onChange: (instance) => {
      const element = instance.scrollElement;
      if (!element) return;
      if (holdEnd) readerLeaves(instance);
      tellAtBottom((holdEnd && holdingRef.current) || distanceFromEnd(element) <= END_THRESHOLD_PX);
    },
  });

  instanceRef.current = virtualizer;

  // An instance field, not an option: set once, on the instance the adapter
  // keeps for the component's life.
  virtualizer.shouldAdjustScrollPositionOnItemSizeChange = (item, _delta, instance) =>
    shouldHoldReaderOnResize(item, instance);

  // Open at the bottom, through the virtualizer: scrollToEnd() targets the
  // last row and then RECONCILES across frames as rows are measured and turn
  // out taller than the estimate, until the position holds. A direct
  // scrollTop write here would land short (rows still at their estimates) and
  // leave the virtualizer's own offset stale, so it would never count as "at
  // the end" and would not follow — the timeline opened ~800px short and
  // stayed there. Layout effect, so the first paint is already near the end.
  const openedRef = useRef(false);
  useLayoutEffect(() => {
    if (!scroller || openedRef.current || count === 0) return;
    openedRef.current = true;
    openingSinceRef.current = performance.now();
    virtualizer.scrollToEnd({ behavior: "auto" });
  }, [scroller, count, virtualizer]);

  // A reader who scrolls while the transcript opens has chosen where to be.
  useEffect(() => {
    if (!scroller) return;
    const chose = () => {
      openingSinceRef.current = null;
    };
    const events = ["wheel", "touchmove", "pointerdown", "keydown"] as const;
    for (const event of events) scroller.addEventListener(event, chose, { passive: true });
    return () => {
      for (const event of events) scroller.removeEventListener(event, chose);
    };
  }, [scroller]);

  // A held press suspends following; release restores it.
  useEffect(() => {
    if (!scroller) return;
    const onPointerDown = (event: PointerEvent) => {
      // Primary button only — a right-click for the context menu is not a
      // read. The scroller itself is its scrollbar: grabbing it is a scroll.
      if (event.button !== 0 || event.target === scroller) return;
      setPressHeld(true);
    };
    const onPointerUp = () => {
      if (pressHeldRef.current) setPressHeld(false);
    };
    scroller.addEventListener("pointerdown", onPointerDown);
    // On the window: the release can land anywhere, including outside the app.
    window.addEventListener("pointerup", onPointerUp);
    window.addEventListener("pointercancel", onPointerUp);
    return () => {
      scroller.removeEventListener("pointerdown", onPointerDown);
      window.removeEventListener("pointerup", onPointerUp);
      window.removeEventListener("pointercancel", onPointerUp);
    };
  }, [scroller]);

  // Measure the footer and reserve its height as paddingEnd. When it grows
  // while at the end (the thinking indicator appearing), the virtualizer's
  // total grows by the same amount and its end-anchoring keeps the end in
  // view. The measurement lands in a ResizeObserver callback; the re-render
  // it causes applies the new paddingEnd before the next paint.
  useLayoutEffect(() => {
    if (!footer) return;
    const measure = () => setFooterHeight(Math.round(footer.getBoundingClientRect().height));
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(footer);
    return () => observer.disconnect();
  }, [footer]);

  // paddingEnd grew while at the end (the footer appeared, or the floating
  // composer band grew a line): the end moved, so follow it. Layout effect,
  // so the correction lands before paint.
  const paddingEnd = footerHeight + endInset;
  const previousPaddingEndRef = useRef(paddingEnd);
  useLayoutEffect(() => {
    const grew = paddingEnd - previousPaddingEndRef.current;
    previousPaddingEndRef.current = paddingEnd;
    if (!scroller || grew <= 0 || pressHeldRef.current) return;
    // At the end BEFORE this growth means the gap now equals the growth.
    if (distanceFromEnd(scroller) - grew <= END_THRESHOLD_PX) {
      virtualizer.scrollToEnd({ behavior: "auto" });
    }
  }, [paddingEnd, scroller, virtualizer]);

  // paddingStart changed (the floating top bar gained or lost its status
  // line): every row moved by the difference, and the virtualizer does not
  // compensate a padding change the way it does a row resize. Keep the reader
  // where they were — at the end, still at the end (following); elsewhere,
  // on the same text.
  const previousPaddingStartRef = useRef(paddingStart);
  useLayoutEffect(() => {
    const delta = paddingStart - previousPaddingStartRef.current;
    previousPaddingStartRef.current = paddingStart;
    if (!scroller || delta === 0 || count === 0) return;
    // A chat whose messages are already loaded mounts before the floating bar
    // is measured: that first measurement must not end the opening scroll at
    // the top of the chat.
    const opening = openingSinceRef.current !== null && performance.now() - openingSinceRef.current < OPENING_MS;
    if ((atBottomRef.current || opening) && !pressHeldRef.current) {
      virtualizer.scrollToEnd({ behavior: "auto" });
    } else {
      virtualizer.scrollBy(delta, { behavior: "auto" });
    }
  }, [paddingStart, scroller, count, virtualizer]);

  // Layout is read in the ResizeObserver callback, before paint, so a change of
  // size never shows.
  useLayoutEffect(() => {
    if (!holdEnd || !scroller || count === 0 || typeof ResizeObserver === "undefined") return;
    const space = scroller.firstElementChild;
    holdingRef.current = atBottomRef.current;
    heldTopRef.current = scroller.scrollTop;
    const onScroll = () => {
      readerLeavesRef.current(virtualizer);
      // Told here: the virtualizer says nothing of a position it was given already.
      tellAtBottom(holdingRef.current);
    };
    const theirs = () => void (readerUntilRef.current = performance.now() + READER_MS);
    const onWheel = (event: WheelEvent) => {
      if (event.deltaY < 0) theirs();
    };
    let fingerY = 0;
    const onTouchStart = (event: TouchEvent) => void (fingerY = event.touches[0]?.clientY ?? 0);
    const onTouchMove = (event: TouchEvent) => {
      const y = event.touches[0]?.clientY ?? 0;
      if (y > fingerY) theirs(); // the finger goes down, the page up
      fingerY = y;
    };
    const onKeyDown = (event: KeyboardEvent) => {
      if (KEYS_UP.has(event.key) || (event.key === " " && event.shiftKey)) theirs();
    };
    // The scroller itself is its scrollbar.
    const onPointerDown = (event: PointerEvent) => {
      if (event.target === scroller) readerUntilRef.current = Infinity;
    };
    const onPointerUp = () => {
      if (readerUntilRef.current === Infinity) theirs();
    };
    // Not every browser says that a scrollbar was let go.
    const onPointerMove = (event: PointerEvent) => {
      if (event.buttons === 0) onPointerUp();
    };
    const observer = new ResizeObserver(() => {
      readerLeavesRef.current(virtualizer);
      // Not the reader: from here on this is where the end is held from.
      if (holdingRef.current) heldTopRef.current = scroller.scrollTop;
      sizeRef.current = sizeOf(scroller);
      if (holdingRef.current && !pressHeldRef.current && distanceFromEnd(scroller) > END_THRESHOLD_PX) virtualizer.scrollToEnd({ behavior: "auto" });
    });
    observer.observe(scroller);
    if (space) observer.observe(space);
    // Capture: before the virtualizer's own listener, whose onChange reads the answer.
    scroller.addEventListener("scroll", onScroll, { capture: true, passive: true });
    scroller.addEventListener("wheel", onWheel, { passive: true });
    scroller.addEventListener("touchstart", onTouchStart, { passive: true });
    scroller.addEventListener("touchmove", onTouchMove, { passive: true });
    scroller.addEventListener("keydown", onKeyDown);
    scroller.addEventListener("pointerdown", onPointerDown);
    window.addEventListener("pointerup", onPointerUp);
    window.addEventListener("pointercancel", onPointerUp);
    window.addEventListener("pointermove", onPointerMove, { passive: true });
    return () => {
      holdingRef.current = false;
      observer.disconnect();
      scroller.removeEventListener("scroll", onScroll, { capture: true });
      scroller.removeEventListener("wheel", onWheel);
      scroller.removeEventListener("touchstart", onTouchStart);
      scroller.removeEventListener("touchmove", onTouchMove);
      scroller.removeEventListener("keydown", onKeyDown);
      scroller.removeEventListener("pointerdown", onPointerDown);
      window.removeEventListener("pointerup", onPointerUp);
      window.removeEventListener("pointercancel", onPointerUp);
      window.removeEventListener("pointermove", onPointerMove);
    };
    // The number of rows does not matter, only whether there are any.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [holdEnd, scroller, count === 0, virtualizer, tellAtBottom]);

  const scrollToBottom = useCallback(() => {
    // From here on the end is held again, whatever the reader did before.
    readerUntilRef.current = -Infinity;
    if (scroller) heldTopRef.current = scroller.scrollTop;
    holdingRef.current = true;
    if (count > 0) virtualizer.scrollToEnd({ behavior: "auto" });
  }, [count, scroller, virtualizer]);

  return {
    virtualizer,
    scrollerRef: setScroller,
    footerRef: setFooter,
    scroller,
    atBottom,
    scrollToBottom,
  };
}
