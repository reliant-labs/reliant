// The destinations the web and native clients both present, or will once native
// has its four tabs (reliant-labs/control-plane#7187). This is their identity
// only: id, name, meaning of the icon, canonical path and top-level group. Each
// client keeps its own hierarchy, slots, badges, permissions, flags, routing and
// icon components, so a client may nest a destination elsewhere (web keeps Inbox
// above Agents as well as inside it). test/navigation-contract.ts holds both
// clients to these values.
//
// `path` is web's org-less form: "/inbox", never "/o/<org>/inbox". `:app` stands
// for the forge project name; null means there is no page to link to.
//
// WEB ONLY, on purpose. Add one here only when native gets it:
// - Overview, Services, Environments, Previews, Observability's Overview,
//   Dashboards, Logs, Traces, Runbooks, Uptime & Status page and More views:
//   deep console pages that #7187 opens in the browser.
// - Experiments, ML, Sessions and Site insights: #7187 links to web before any
//   native view of them.
// - Tests' Overview, Coverage, Flaky tests and Cost; SBOMs: native reads only the
//   recorded runs and the vulnerability summary.
// - Databases, Storage, Auth, Admin actions, Secrets, Activity, Domains, Usage,
//   and Usage & billing: data, admin and billing surfaces; #7187 rules out a
//   native admin console.
// - Workflows' Library, Agent sandboxes, Connectors and Phone: authoring,
//   machine and integration management, or a call surface native lacks.
// - Tasks, Goals and GTM: org-gated areas with no native screen.
// - Settings' sections: account, provider and org settings native links to
//   rather than copies.
//
// NOT DESTINATIONS: New chat, chat search, the project and workspace pickers and
// workspace creation are actions and scope controls, which each client owns.

export type TopLevelDestination = "agents" | "observe" | "insights" | "more";

export type NavigationDestination =
  | "chats"
  | "inbox"
  | "runs"
  | "alerts"
  | "issues"
  | "releases"
  | "vulnerabilities"
  | "test-runs"
  | "analytics"
  | "settings"
  | "help";

/** What an icon means; each client maps it to its own icon set. */
export type NavigationIcon =
  | "agents"
  | "gauge"
  | "bar-chart"
  | "more"
  | "chats"
  | "inbox"
  | "history"
  | "bell"
  | "bug"
  | "tag"
  | "pie-chart"
  | "settings"
  | "help";

type TopLevelItem = {
  id: TopLevelDestination;
  label: string;
  /** For a phone's tab bar, where `label` does not fit. */
  shortLabel?: string;
  icon: NavigationIcon;
};

export type NavigationItem = {
  id: NavigationDestination;
  label: string;
  /** What the destination lists, where that is not its label: native heads its lists with it. */
  records?: string;
  icon: NavigationIcon;
  path: `/${string}` | null;
  parent: TopLevelDestination;
};

export const topLevelNavigation = {
  agents: { id: "agents", label: "Agents", icon: "agents" },
  observe: { id: "observe", label: "Observability", shortLabel: "Observe", icon: "gauge" },
  insights: { id: "insights", label: "Insights", icon: "bar-chart" },
  more: { id: "more", label: "More", icon: "more" },
} as const satisfies { [Id in TopLevelDestination]: TopLevelItem & { id: Id } };

export const navigation = {
  chats: { id: "chats", label: "Chats", icon: "chats", path: "/", parent: "agents" },
  inbox: { id: "inbox", label: "Inbox", icon: "inbox", path: "/inbox", parent: "agents" },
  runs: { id: "runs", label: "Runs", icon: "history", path: "/workflows/runs", parent: "agents" },
  alerts: { id: "alerts", label: "Alerts", icon: "bell", path: "/forge/observability/alerts", parent: "observe" },
  // Web calls the page Errors; what it lists, and what native calls them, are issues.
  issues: { id: "issues", label: "Errors", records: "issues", icon: "bug", path: "/forge/observability/errors", parent: "observe" },
  // Native shows the org's recent promotions, the record of what was released where.
  releases: { id: "releases", label: "Releases", records: "promotions", icon: "tag", path: "/forge/p/:app/releases", parent: "observe" },
  vulnerabilities: { id: "vulnerabilities", label: "Vulnerabilities", icon: "bug", path: "/forge/p/:app/security/vulnerabilities", parent: "observe" },
  // Recorded test runs, not workflow runs; web lists them under Tests.
  "test-runs": { id: "test-runs", label: "Runs", icon: "history", path: "/forge/p/:app/tests/runs", parent: "observe" },
  analytics: { id: "analytics", label: "Product analytics", icon: "pie-chart", path: "/forge/p/:app/analytics", parent: "insights" },
  settings: { id: "settings", label: "Settings", icon: "settings", path: "/settings", parent: "more" },
  // A menu on web, so there is no page to link to.
  help: { id: "help", label: "Help", icon: "help", path: null, parent: "more" },
} as const satisfies { [Id in NavigationDestination]: NavigationItem & { id: Id } };

/**
 * What follows `/o/<org>` in web's org form of an org-free path: web reshapes the
 * console's `/forge` prefixes there (frontends/web/src/lib/paths/org.ts).
 */
export function orgRelativePath(path: string): string {
  if (path === "/") return "";
  return path.replace(/^\/forge\/p\//, "/apps/").replace(/^\/forge(?=\/observability\/)/, "");
}

/** The last segment of a destination's path: its name in a URL built on another base. */
export function navigationSegment(id: Exclude<NavigationDestination, "help">): string {
  const path: string = navigation[id].path;
  return path.slice(path.lastIndexOf("/") + 1);
}
