// Copyright (c) 2026 Reliant Labs

/**
 * Where a card floating in the shell's bottom-right corner sits: 16px in,
 * lifted above whatever must stay clickable under it: the chat composer, and
 * what is marked `data-guide-clear` (a page's sticky action bar, the shell's
 * footer with the call's rows). The app's Setup Guide (OnboardingChecklist.tsx)
 * and the public demo's card (src/demoLayer) share it, so they sit in the same
 * place.
 */

import { useLayoutEffect, useRef, useState } from "react";


/** Any bar a page marks. */
export const MARKED_SELECTOR = "[data-guide-clear]";
/** What the guide stays above: the composer, and any bar a page marks. */
export const GUIDE_CLEAR_SELECTOR = `[data-onboarding='chat-input'], ${MARKED_SELECTOR}`;
/** Its distance from the window's edges, and from what it clears. */
export const EDGE_PX = 16;
const GAP_PX = 12;
/** How near the window's edge a bar is when it is pinned there, perhaps with another row between. */
const NEAR_EDGE_PX = 160;
/** The panel's width: the room the corner reserves, open or closed, so opening it never moves it. */
const PANEL_WIDTH_PX = 360;
/** Room kept above the panel: the page's 48px header bar, where its actions are. */
export const TOP_CLEAR_PX = 64;

type Box = Pick<DOMRect, "top" | "bottom" | "left" | "right" | "width" | "height">;

interface Viewport {
  width: number;
  height: number;
}

/** What floats at the window's bottom, when it is not the guide. */
export interface Floating {
  /** Its distance from the window's edges with nothing to clear. */
  edge?: number;
  /** How far in from the right it reaches: Infinity for anything not in the corner. */
  width?: number;
  /** What it stays above. */
  clear?: string;
}

/**
 * The guide's bottom offset: 16px, or above the highest element it must clear
 * that reaches its column and sits on the window's bottom edge. Pure, for tests.
 */
export function guideBottom(rects: ReadonlyArray<Box>, viewport: Viewport, { edge = EDGE_PX, width = PANEL_WIDTH_PX }: Floating = {}): number {
  const columnLeft = viewport.width - edge - Math.min(width, viewport.width - 2 * edge);
  let bottom = edge;
  for (const r of rects) {
    if (r.width === 0 || r.height === 0) continue;
    if (r.right <= columnLeft) continue;
    // Only what is pinned to the bottom of the window: a bar mid-page scrolls away.
    if (r.bottom < viewport.height - NEAR_EDGE_PX) continue;
    bottom = Math.max(bottom, Math.ceil(viewport.height - r.top + GAP_PX));
  }
  return bottom;
}

/** How far down toasts start, to be under the marked rows at the window's top (a phone's call). 0: there is none. Pure, for tests. */
export function toastTop(rects: ReadonlyArray<Box>): number {
  return rects.reduce((top, r) => (r.height > 0 && r.top < NEAR_EDGE_PX ? Math.max(top, Math.ceil(r.bottom + GAP_PX)) : top), 0);
}

/** The bottom offset of the guide, or of what floats elsewhere at the window's bottom (`floating`). */
export function useGuideClearance(active: boolean, floating: Floating = {}): number {
  return useClearance(active, floating.clear ?? GUIDE_CLEAR_SELECTOR, (rects, viewport) => guideBottom(rects, viewport, floating), floating.edge ?? EDGE_PX);
}

/** `toastTop`, kept current. */
export function useToastClearance(active: boolean): number {
  return useClearance(active, MARKED_SELECTOR, toastTop, 0);
}

/**
 * Keeps an offset from the elements `selector` finds current: on resize, when a
 * composer grows (ResizeObserver), and when one mounts or unmounts (a
 * MutationObserver, at most every 200ms).
 */
function useClearance(active: boolean, selector: string, offsetOf: (rects: Box[], viewport: Viewport) => number, clear: number): number {
  const [offset, setOffset] = useState(clear);
  const latest = useRef(offsetOf);
  latest.current = offsetOf;
  useLayoutEffect(() => {
    if (!active) return;
    let resize: ResizeObserver | null = null;
    let watched: Element[] = [];
    const measure = () => {
      const elements = Array.from(document.querySelectorAll(selector));
      if (elements.length !== watched.length || elements.some((el, i) => el !== watched[i])) {
        resize?.disconnect();
        watched = elements;
        if (typeof ResizeObserver !== "undefined") {
          resize = new ResizeObserver(() => measure());
          for (const el of elements) resize.observe(el);
        }
      }
      setOffset(
        latest.current(
          elements.map((el) => el.getBoundingClientRect()),
          { width: window.innerWidth, height: window.innerHeight },
        ),
      );
    };
    measure();
    let pending: ReturnType<typeof setTimeout> | null = null;
    const soon = () => {
      if (pending) return;
      pending = setTimeout(() => {
        pending = null;
        measure();
      }, 200);
    };
    const mutations = new MutationObserver(soon);
    mutations.observe(document.body, { childList: true, subtree: true });
    window.addEventListener("resize", measure);
    return () => {
      if (pending) clearTimeout(pending);
      mutations.disconnect();
      resize?.disconnect();
      window.removeEventListener("resize", measure);
    };
  }, [active, selector]);
  return active ? offset : clear;
}
