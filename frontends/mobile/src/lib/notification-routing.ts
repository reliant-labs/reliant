import { navigation } from "@reliantlabs/app-core/navigation";
import * as Notifications from "expo-notifications";
import { Platform } from "react-native";
import { parseDestination } from "./destinations";

export type NotificationTarget =
  | { kind: "chat"; chatId: string }
  | { kind: "inbox"; orgSegment?: string };

// The backend's notify/text.go emits these paths. Never hand a payload URL to
// Linking or the router: a notification can only select a known app screen.
export function notificationTarget(data: unknown): NotificationTarget | null {
  if (!data || typeof data !== "object" || !("path" in data)) return null;
  const path = data.path;
  if (typeof path !== "string" || path.length > 512) return null;
  // Canonical Inbox paths share the typed destination model. Other paths still
  // use the notification allowlist below: notably chat IDs follow moved chats,
  // and the historical org prefix on a chat is intentionally not decoded.
  const destination = parseDestination(path);
  if (destination?.kind === "inbox") return destination;
  const org = /^\/o\/((?:[A-Za-z0-9_-]|%[0-9A-Fa-f]{2}){1,192})(?=\/)/.exec(path);
  const route = org ? path.slice(org[0].length) : path;
  const chat = /^\/c\/([A-Za-z0-9_-]{1,64})$/.exec(route);
  if (chat) return { kind: "chat", chatId: chat[1] };
  // Workflow and GTM screens are not yet available on mobile; open the list
  // in the notification's org, not whichever org the user was viewing.
  if (
    route !== navigation.inbox.path &&
    route !== `${navigation.inbox.path}?projects=all` &&
    !/^\/(?:gtm|workflows)(?:\/[A-Za-z0-9_-]{1,64}){0,5}$/.test(route)
  )
    return null;
  if (!org) return { kind: "inbox" };
  try {
    const orgSegment = decodeURIComponent(org[1]);
    return /^[A-Za-z0-9_-]{1,192}$/.test(orgSegment) ? { kind: "inbox", orgSegment } : null;
  } catch {
    return null;
  }
}

// Match the server's one-day push TTL, including time spent awaiting sign-in.
const MAX_AGE_MS = 24 * 60 * 60 * 1000;
let pending: { target: NotificationTarget; date: number } | null = null;
let listener: ((target: NotificationTarget) => void) | null = null;

function fresh(date: number): boolean {
  return Number.isFinite(date) && date <= Date.now() && Date.now() - date <= MAX_AGE_MS;
}

/** Subscribe only while signed in; a tap during sign-in is retained until then. */
export function subscribeNotificationTarget(
  next: (target: NotificationTarget) => void,
): () => void {
  listener = next;
  if (pending) {
    const held = pending;
    pending = null;
    if (fresh(held.date)) next(held.target);
  }
  return () => {
    if (listener === next) listener = null;
  };
}

/** Start once at the root, including while the auth screen is visible. */
export function startNotificationRouting(): () => void {
  if (Platform.OS === "web") return () => {};
  const handle = (response: Notifications.NotificationResponse) => {
    // Clear before delivery so a remount or a cold-start read cannot replay it.
    Notifications.clearLastNotificationResponse();
    if (response.actionIdentifier !== Notifications.DEFAULT_ACTION_IDENTIFIER) return;
    const target = notificationTarget(response.notification.request.content.data);
    const date = response.notification.date;
    if (!target || !fresh(date)) return;
    if (listener) listener(target);
    else pending = { target, date };
  };
  const subscription = Notifications.addNotificationResponseReceivedListener(handle);
  const initial = Notifications.getLastNotificationResponse();
  if (initial) handle(initial);
  return () => subscription.remove();
}
