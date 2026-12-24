/**
 * The kind of page a feedback message was sent from, read from the route.
 *
 * The control plane takes a fixed set (`FeedbackPage`), never a URL, a title
 * or an id: the path is read here, in memory, and only the kind leaves the
 * page. The window shows the same kind's name ("…the kind of page you are on
 * (Chat)"), so what the person reads is what is sent. A path this does not
 * know is OTHER.
 *
 * Both forms of a path are read the same way: the org form (`/o/<org>/…`,
 * lib/paths/org.ts) and the phone's own screens (`/m/…`).
 */

import { FeedbackPage } from "@/gen/controlplane/services/user/v1/user_pb";
import { orgFreePath } from "@/lib/paths/org";

/** What the window calls each kind, in "the kind of page you are on (…)". */
export const FEEDBACK_PAGE_NAMES: Record<FeedbackPage, string> = {
  [FeedbackPage.UNSPECIFIED]: "Other",
  [FeedbackPage.HOME]: "Home",
  [FeedbackPage.CHAT]: "Chat",
  [FeedbackPage.PROJECTS]: "Projects",
  [FeedbackPage.INBOX]: "Inbox",
  [FeedbackPage.WORKFLOWS]: "Workflows",
  [FeedbackPage.SANDBOXES]: "Sandboxes",
  [FeedbackPage.CONNECTORS]: "Connectors",
  [FeedbackPage.APP]: "App",
  [FeedbackPage.OBSERVABILITY]: "Observability",
  [FeedbackPage.GTM]: "GTM",
  [FeedbackPage.BILLING]: "Usage & billing",
  [FeedbackPage.SETTINGS]: "Settings",
  [FeedbackPage.OTHER]: "Other",
};

/** `path` is `base`, or a page below it. */
const under = (path: string, base: string) => path === base || path.startsWith(`${base}/`);

/** The phone's own screens (`/m/…`), as the kind of page each one is. */
function phonePage(path: string): FeedbackPage {
  if (path === "/m" || path === "/m/chats") return FeedbackPage.HOME;
  // A workflow chat's run screen is a run.
  if (/^\/m\/chats\/[^/]+\/workflow$/.test(path)) return FeedbackPage.WORKFLOWS;
  if (under(path, "/m/chats") || path === "/m/new") return FeedbackPage.CHAT;
  if (under(path, "/m/inbox")) return FeedbackPage.INBOX;
  if (under(path, "/m/runs") || under(path, "/m/workflows") || under(path, "/m/automations")) return FeedbackPage.WORKFLOWS;
  if (under(path, "/m/daemons")) return FeedbackPage.SANDBOXES;
  if (under(path, "/m/projects")) return FeedbackPage.PROJECTS;
  if (under(path, "/m/settings") || under(path, "/m/account") || under(path, "/m/github")) return FeedbackPage.SETTINGS;
  return FeedbackPage.OTHER;
}

/** The kind of page `pathname` (the route on screen) is. */
export function feedbackPageOf(pathname: string): FeedbackPage {
  const path = orgFreePath(pathname).replace(/\/+$/, "") || "/";
  if (path === "/m" || path.startsWith("/m/")) return phonePage(path);

  if (path === "/") return FeedbackPage.HOME;
  // The chat home filtered to one project is still the chat home.
  if (path.startsWith("/project/")) return FeedbackPage.HOME;
  if (path.startsWith("/c/") || path === "/new") return FeedbackPage.CHAT;
  if (under(path, "/projects")) return FeedbackPage.PROJECTS;
  if (under(path, "/inbox")) return FeedbackPage.INBOX;
  if (under(path, "/workflows") || under(path, "/workflow")) return FeedbackPage.WORKFLOWS;
  if (under(path, "/connectors")) return FeedbackPage.CONNECTORS;
  if (under(path, "/gtm")) return FeedbackPage.GTM;
  if (under(path, "/usage")) return FeedbackPage.BILLING;

  // Observability: the org's (`/forge/observability`) and an app's (`/forge/p/<app>/observability`).
  if (under(path, "/forge/observability") || /^\/forge\/p\/[^/]+\/observability(\/|$)/.test(path)) return FeedbackPage.OBSERVABILITY;
  // Every other page of an app's console, and the console's own entry points.
  if (under(path, "/forge/p") || path === "/forge" || under(path, "/forge/env") || under(path, "/forge/domains")) return FeedbackPage.APP;

  // Agent sandboxes are Settings' machines section (and its old aliases).
  if (under(path, "/settings/machines") || under(path, "/settings/environments") || under(path, "/machines")) return FeedbackPage.SANDBOXES;
  if (under(path, "/settings/billing")) return FeedbackPage.BILLING;
  if (under(path, "/settings")) return FeedbackPage.SETTINGS;
  return FeedbackPage.OTHER;
}
