// Copyright (c) 2026 Reliant Labs

/**
 * Whose navigation it was, while a new call's chat is on its way: the
 * person's (they left, and the call must not pull them back) or the app's own
 * phone hand-off, which moves a page still loading to the Chats list under
 * them. The hand-off says so here (routes.tsx); every other one is theirs.
 */

import { orgFreePath } from "../../lib/paths/org";

let page: string | null = null;
let handoff: string | null = null;

/** A path as a page: without its org, its query or a trailing slash. */
function pageOf(path: string): string {
  return orgFreePath(path.split(/[?#]/)[0]).replace(/(.)\/+$/, "$1");
}

/** The app is about to move this phone to `href` by itself. */
export function appMovesTo(href: string): void {
  handoff = pageOf(href);
}

/** Records the page now on screen; whether the person went there from another one. */
export function personMovedTo(pathname: string): boolean {
  const next = pageOf(pathname);
  if (next === page) return false;
  const theirs = page !== null && next !== handoff;
  page = next;
  handoff = null;
  return theirs;
}

/** Whether `pathname` is a page of the chat `chatId`. */
export function isPageOfChat(pathname: string, chatId: string): boolean {
  return pathname.split("/").includes(encodeURIComponent(chatId));
}

/** Tests: forget the page. */
export function resetCallPageForTests(): void {
  page = null;
  handoff = null;
}
