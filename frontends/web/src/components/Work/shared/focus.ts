// Copyright (c) 2026 Reliant Labs

/**
 * A keyboard user's place. A button disabled while its write runs, a row that
 * leaves the page and a field that closes all drop focus to the top of the
 * page; these put it back.
 */

import { useEffect, useRef, useState } from "react";

const lost = () => document.activeElement === null || document.activeElement === document.body;

const FOCUSABLE = 'a[href], button:not(:disabled), input:not(:disabled), textarea:not(:disabled), [tabindex]:not([tabindex="-1"])';

/** A container made focusable for as long as it has focus. */
function borrowed(home: HTMLElement): HTMLElement {
  if (!home.hasAttribute("tabindex")) {
    home.tabIndex = -1;
    home.classList.add("outline-none");
    home.addEventListener(
      "blur",
      () => {
        home.removeAttribute("tabindex");
        home.classList.remove("outline-none");
      },
      { once: true },
    );
  }
  return home;
}

/** About half a second: what an act changes is drawn over several frames. */
const FRAMES = 30;

/**
 * For the frames in which a change is drawn, focus that drops to the page goes
 * to what `find` answers (told whether this is its last chance); so does focus
 * on `standIn`, what held it meanwhile. The person's own key or click ends it.
 */
export function followFocus(find: (last: boolean) => HTMLElement | null | undefined, standIn?: () => Element | null | undefined): void {
  let frames = FRAMES;
  let moved = false;
  const stop = () => {
    moved = true;
  };
  const heard = ["keydown", "pointerdown"] as const;
  heard.forEach((type) => document.addEventListener(type, stop, true));
  const restore = () => {
    frames -= 1;
    if (!moved && (lost() || document.activeElement === standIn?.())) find(frames === 0)?.focus({ preventScroll: true });
    if (!moved && frames > 0) requestAnimationFrame(restore);
    else heard.forEach((type) => document.removeEventListener(type, stop, true));
  };
  setTimeout(restore, 0);
}

/**
 * Call before an act; call what it returns when the act is over: focus goes
 * back to the control. If the act took its row off the page, it goes to the
 * next row, or the previous one when that was the last; with no row left, to
 * what is around it.
 */
export function holdPlace(): () => void {
  const from = document.activeElement;
  if (!(from instanceof HTMLElement) || from === document.body) return () => undefined;
  const around: HTMLElement[] = [];
  for (let node = from.parentElement; node && node !== document.body; node = node.parentElement) around.push(node);
  const row = from.closest("li");
  const beside = [row?.nextElementSibling, row?.previousElementSibling];
  return () =>
    followFocus((last) => {
      if (row && !row.isConnected) {
        const next = beside.find((node) => node?.isConnected)?.querySelector<HTMLElement>(FOCUSABLE);
        if (next) return next;
      }
      if (from.isConnected && !from.matches(":disabled")) return from;
      // A button still disabled is waited for until the last frame.
      if (from.isConnected && !last) return null;
      const home = around.find((node) => node.isConnected);
      return home && borrowed(home);
    });
}

/**
 * For a dialog with an autofocused field: the Modal would take that field for
 * what had focus before it opened, so the opener is remembered here.
 */
export function useReturnFocus() {
  const [opener] = useState(() => document.activeElement as HTMLElement | null);
  useEffect(
    () => () =>
      void setTimeout(() => {
        if (lost() && opener?.isConnected) opener.focus({ preventScroll: true });
      }, 0),
    [opener],
  );
}

/** A ref for the control that opens something in place: focused when it closes. */
export function useFocusOnClose<T extends HTMLElement>(open: boolean) {
  const ref = useRef<T>(null);
  const was = useRef(false);
  useEffect(() => {
    if (was.current && !open) ref.current?.focus({ preventScroll: true });
    was.current = open;
  }, [open]);
  return ref;
}
