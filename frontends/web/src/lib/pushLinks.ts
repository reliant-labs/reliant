// Copyright (c) 2026 Reliant Labs

/**
 * A clicked push notification, in a window that was already open.
 *
 * The worker (public/push-notifications/sw.js) asks every open window whether
 * it may use it for the link ("reliant:push-ask"), then tells one to open it
 * ("reliant:push-open"), or opens a new window when none may.
 *
 * The link is a path that names its org, `/o/<org id>/<page>`, and is opened
 * unchanged: the org route switches this tab to that org, and a phone is
 * handed to the page's mobile twin where there is one (lib/mobileRedirect).
 * Everything org-related about a notification's click is here and there.
 */

import { defaultParseSearch } from "@tanstack/react-router";

import { callActive, useVoiceCallStore } from "@/components/Voice/voiceCallStore";
import { getActiveOrgId } from "@/store/activeOrgStore";
import { PROJECTS_CARRIED } from "@/routeSchemas";
import { isElectron } from "./constants";
import { mobilePathFor, shouldRedirectToMobileNow } from "./mobileRedirect";
import { orgFreePath, orgOfPath } from "./paths/org";
import { currentRouteOrg } from "./routeOrg";
import { hasUnsavedWork, watchEditedFields } from "./unsavedWork";

/** "showing": this window is on that page already. "free": it may be moved there. "busy": leave it alone. */
export type PushLinkAnswer = "showing" | "free" | "busy";

/** Steps of a flow whose state is in the page: never navigated away from. */
const FLOWS = /^\/(auth|oauth|connections\/oauth|onboarding|reset-password|verify-email|upgrade|claim|accept-invite)(\/|$)/;

/**
 * Whether a window's query is what opening `link`'s would leave there, in any
 * order or encoding. The router carries the projects on screen from page to
 * page, so those count only when the link names them.
 */
function sameQuery(link: string, shown: string): boolean {
  const wanted = defaultParseSearch(link) as Record<string, unknown>;
  const has = defaultParseSearch(shown) as Record<string, unknown>;
  const carried = (key: string) => (PROJECTS_CARRIED as readonly string[]).includes(key) && !(key in wanted);
  const text = (query: Record<string, unknown>) =>
    JSON.stringify(Object.entries(query).filter(([key]) => !carried(key)).sort(([a], [b]) => (a < b ? -1 : 1)));
  return text(wanted) === text(has);
}

/** Whether the page at `pathname` + `search` is what `path` opens, in the org it names. */
function isShowing(path: string, pathname: string, search: string): boolean {
  const target = new URL(path, "https://app.invalid");
  const page = orgFreePath(target.pathname);
  // On a phone the page is its mobile twin, but only where there is one:
  // mobilePathFor answers the chat list for a page (GTM) that has none.
  const onPhone = shouldRedirectToMobileNow({ pathname: page, search: target.search });
  const opens = onPhone ? new URL(mobilePathFor(page, target.search), target) : { pathname: page, search: target.search };
  if (orgFreePath(pathname) !== opens.pathname || !sameQuery(opens.search, search)) return false;
  const org = orgOfPath(target.pathname);
  if (org === null) return true;
  const current = currentRouteOrg();
  return current ? org === current.id || org === current.slug : org === getActiveOrgId();
}

export function answerPushLink(path: string, location: { pathname: string; search: string } = window.location): PushLinkAnswer {
  if (isShowing(path, location.pathname, location.search)) return "showing";
  if (FLOWS.test(location.pathname) || callActive(useVoiceCallStore.getState().phase) || hasUnsavedWork()) return "busy";
  return "free";
}

interface RouterLike {
  navigate: (options: { href: string }) => unknown;
}

/** Let the push worker use this window for a clicked notification; returns the undo. */
export function listenForPushLinks(router: RouterLike): () => void {
  // The desktop app has its own notifications and registers no worker.
  if (typeof navigator === "undefined" || !navigator.serviceWorker || isElectron()) return () => {};
  watchEditedFields();
  const onMessage = (event: MessageEvent) => {
    const data = event.data as { type?: unknown; path?: unknown } | null;
    if (typeof data?.path !== "string" || !data.path.startsWith("/") || data.path.startsWith("//")) return;
    if (data.type === "reliant:push-ask") event.ports[0]?.postMessage(answerPushLink(data.path));
    if (data.type === "reliant:push-open") void router.navigate({ href: data.path });
  };
  const container = navigator.serviceWorker;
  container.addEventListener("message", onMessage);
  // Listening with addEventListener, messages wait until this is called.
  container.startMessages();
  return () => container.removeEventListener("message", onMessage);
}
