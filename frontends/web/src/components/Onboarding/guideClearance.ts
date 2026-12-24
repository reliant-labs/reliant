// Copyright (c) 2026 Reliant Labs

/**
 * Where a card floating in the shell's bottom-right corner sits: 16px in,
 * lifted above whatever must stay clickable under it: the chat composer, and
 * what is marked `data-guide-clear` (a page's sticky action bar, the shell's
 * footer with the call's rows). The app's Setup Guide (OnboardingChecklist.tsx)
 * and the public demo's card (src/demoLayer) share it, so they sit in the same
 * place.
 */

import { useLayoutEffect, useState } from "react";


/** What the guide stays above: the composer, and any bar a page marks. */
export const GUIDE_CLEAR_SELECTOR = "[data-onboarding='chat-input'], [data-guide-clear]";
/** Its distance from the window's edges, and from what it clears. */
export const EDGE_PX = 16;
const GAP_PX = 12;
/** The panel's width: the room the corner reserves, open or closed, so opening it never moves it. */
const PANEL_WIDTH_PX = 360;
/** Room kept above the panel: the page's 48px header bar, where its actions are. */
export const TOP_CLEAR_PX = 64;

type Box = Pick<DOMRect, "top" | "bottom" | "left" | "right" | "width" | "height">;

/**
 * The guide's bottom offset: 16px, or above the highest element it must clear
 * that reaches its column and sits on the window's bottom edge. Pure, for tests.
 */
export function guideBottom(rects: ReadonlyArray<Box>, viewport: { width: number; height: number }): number {
  const columnLeft = viewport.width - EDGE_PX - Math.min(PANEL_WIDTH_PX, viewport.width - 2 * EDGE_PX);
  let bottom = EDGE_PX;
  for (const r of rects) {
    if (r.width === 0 || r.height === 0) continue;
    if (r.right <= columnLeft) continue;
    // Only what is pinned to the bottom of the window: a bar mid-page scrolls away.
    if (r.bottom < viewport.height - 160) continue;
    bottom = Math.max(bottom, Math.ceil(viewport.height - r.top + GAP_PX));
  }
  return bottom;
}

/**
 * Keeps `guideBottom` current: on resize, when a composer grows (ResizeObserver),
 * and when one mounts or unmounts (a MutationObserver, at most every 200ms).
 */
export function useGuideClearance(active: boolean): number {
  const [bottom, setBottom] = useState(EDGE_PX);
  useLayoutEffect(() => {
    if (!active) return;
    let resize: ResizeObserver | null = null;
    let watched: Element[] = [];
    const measure = () => {
      const elements = Array.from(document.querySelectorAll(GUIDE_CLEAR_SELECTOR));
      if (elements.length !== watched.length || elements.some((el, i) => el !== watched[i])) {
        resize?.disconnect();
        watched = elements;
        if (typeof ResizeObserver !== "undefined") {
          resize = new ResizeObserver(() => measure());
          for (const el of elements) resize.observe(el);
        }
      }
      setBottom(
        guideBottom(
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
  }, [active]);
  return bottom;
}
