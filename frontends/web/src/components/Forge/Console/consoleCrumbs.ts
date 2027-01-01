// Copyright (c) 2026 Reliant Labs

/**
 * The words around a console page: its breadcrumb trail (ConsoleFrame's bar)
 * and the plain line under its title (PAGE_SUBTITLES). Pure, so both are
 * testable without rendering.
 *
 *  - consoleCrumbs: the console's own trail, after the app's name.
 *  - groupedCrumbs: the led console's rework of it (ledConsole.tsx), naming
 *    the group of the shell's nav a page sits in (Layout/sidebar/navConfig/
 *    items.tsx): "Observability › Errors", "Services › Releases".
 */

import { navigation } from "@reliantlabs/app-core/navigation";

import { shortVersion } from "../Releases/releaseModel";
import { testIdParts } from "../Tests/flakyModel";
import type { ProductAnalyticsHub } from "./consoleNavModel";
import { consoleNavEntries } from "./consoleNavRegistry";
import { adminActionSegment, ANALYTICS_TAB_LABELS, AUTH_TAB_LABELS, consolePath, OBS_NAV_LABELS, OBS_NAV_VIEWS, SITE_INSIGHTS_VIEW_LABELS, withSearch, type ConsolePage, type ObsNavView } from "./paths";

export type Crumb = { label: string; href?: string };

/** The plain line under each page's technical name, by page key (an Observability view, "overview", "releases", "data"). */
export const PAGE_SUBTITLES: Readonly<Record<string, string>> = {
  overview: "How the app is doing right now",
  errors: "Problems your users hit, grouped by cause",
  alerts: "Rules that tell you when something crosses a line",
  traces: "Step-by-step timeline of one request",
  ai: "Your AI features' conversations and users: turns, tokens, cost and failures",
  review: "The AI traces and conversations queued for you to score",
  rpc: "Every API call, how often it runs and how fast",
  sessions: "Watch what a visitor did, with their errors marked",
  releases: "Every version you shipped, and where it runs now",
  data: "Browse the rows in your app's database",
  logs: "Every line your services printed, searchable",
  metrics: "Any number your services report, over time",
  profiles: "Where your code spends its CPU time",
  graph: "Which services call which, and how healthy each call is",
  dashboards: "Saved charts, yours and the ones Forge made",
  services: "Everything your app runs, live: status, instances, CPU, memory and requests",
  usage: "What your app's hosting costs this month, per environment",
  events: "The product events and metrics your app sends",
  analytics: "Who your users are, what they do, and where they come from",
  "site-insights": "How fast, findable and accessible each page of your site is for real visitors",
  storage: "Your app's object storage buckets: files, uploads and assets",
  experiments: "Turn things on for some people, and compare versions",
  runbooks: "What your team knows about each alert, service and dependency",
  // Never "what your users see": the page may be private (StatusPage/publication.ts).
  "status-page": "Each component’s state, and the incidents you post about them",
  "admin-actions": "Run your app's own admin operations on an environment, with a reason and an audit record",
};

/**
 * The trail's root on a page across several projects, in the app's place:
 * the scope's one name, the one the sidebar and the page's facts use. The
 * group's or the tag's name ("Storefront") when the shell shows one; "All
 * projects" only for all of them; a count only for a choice of several that
 * has no name.
 */
export function scopeRootLabel({ mode, count, lensName }: { mode: "many" | "all"; count: number; lensName?: string | null }): string {
  if (mode === "all") return "All projects";
  return lensName || `${count} projects`;
}

/** The breadcrumb trail for `page`, after the project. The last crumb is the page itself. */
export function consoleCrumbs(project: string, page: ConsolePage, env: string, dashboardTitle?: string): Crumb[] {
  const href = (target: ConsolePage) => withSearch(consolePath(project, target), { env });
  switch (page.kind) {
    case "overview":
      return [{ label: "Overview" }];
    case "workload":
      // The workload's environment is pinned by its path: the trail leads back to the Overview scoped to it.
      return [{ label: "Overview", href: withSearch(consolePath(project, { kind: "overview" }), { env: page.env }) }, { label: page.name }];
    case "releases":
      return [{ label: navigation.releases.label }];
    case "release":
      return [{ label: navigation.releases.label, href: href({ kind: "releases" }) }, { label: shortVersion(page.version) }];
    case "obs-overview":
      return [{ label: "Observability" }, { label: "Overview" }];
    case "obs-view":
      return [{ label: "Observability", href: href({ kind: "obs-view", view: OBS_NAV_VIEWS[0] }) }, { label: OBS_NAV_LABELS[page.view] }];
    case "dashboard":
      return [
        { label: "Observability", href: href({ kind: "obs-view", view: OBS_NAV_VIEWS[0] }) },
        { label: "Dashboards", href: href({ kind: "obs-view", view: "dashboards" }) },
        { label: dashboardTitle || page.key },
      ];
    case "storage":
      return [{ label: "Storage" }];
    case "data":
      return [{ label: "Data" }];
    case "users":
      return [{ label: "Users" }];
    case "environments":
      return [{ label: "Environments" }];
    case "environment":
      return [{ label: "Environments", href: href({ kind: "environments" }) }, { label: page.env }];
    case "secrets":
      return [{ label: "Secrets" }];
    case "domains":
      return [{ label: "Domains" }];
    case "activity":
      return [{ label: "Activity" }];
    case "services":
      return [{ label: "Services" }];
    case "service":
      return [{ label: "Services", href: href({ kind: "services" }) }, { label: page.name }];
    case "usage":
      return [{ label: "Usage" }];
    case "events":
      return [{ label: navigation.analytics.label }, { label: "Events & metrics" }];
    case "analytics":
      return [{ label: "Analytics", href: href({ kind: "analytics" }) }, { label: ANALYTICS_TAB_LABELS[page.tab ?? "overview"] }];
    case "speed-insights":
      return consoleCrumbs(project, { kind: "site-insights" }, env, dashboardTitle);
    case "site-insights":
      return [{ label: "Insights" }, { label: "Site insights", href: href({ kind: "site-insights" }) }, { label: SITE_INSIGHTS_VIEW_LABELS[page.view ?? "speed"] }];
    case "extension":
      return [{ label: consoleNavEntries().find((entry) => entry.id === page.id)?.label ?? page.segment }];
    case "tests":
      return [{ label: "Tests" }, { label: "Overview" }];
    case "tests-coverage":
      return [{ label: "Tests", href: href({ kind: "tests" }) }, { label: "Coverage" }];
    case "tests-runs":
      return [{ label: "Tests", href: href({ kind: "tests" }) }, { label: navigation["test-runs"].label }];
    case "tests-run":
      return [{ label: "Tests", href: href({ kind: "tests" }) }, { label: navigation["test-runs"].label, href: href({ kind: "tests-runs" }) }, { label: page.run }];
    case "tests-flaky":
      return [{ label: "Tests", href: href({ kind: "tests" }) }, { label: "Flaky tests" }];
    case "tests-flaky-test":
      return [{ label: "Tests", href: href({ kind: "tests" }) }, { label: "Flaky tests", href: href({ kind: "tests-flaky" }) }, { label: testIdParts(page.test).name }];
    case "tests-cost":
      return [{ label: "Tests", href: href({ kind: "tests" }) }, { label: "Cost" }];
    case "auth":
      return [{ label: "Auth", href: href({ kind: "auth" }) }, { label: AUTH_TAB_LABELS[page.tab ?? "users"] }];
    case "experiments":
      return [{ label: "Feature flags & experiments" }];
    case "experiment":
      return [{ label: "Feature flags & experiments", href: href({ kind: "experiments" }) }, { label: "Flag" }];
    case "vulnerabilities":
      return [{ label: "Security" }, { label: navigation.vulnerabilities.label }];
    case "vulnerability":
      return [{ label: "Security" }, { label: navigation.vulnerabilities.label, href: href({ kind: "vulnerabilities" }) }, { label: page.advisory }];
    case "sboms":
      return [{ label: "Security" }, { label: "SBOMs" }];
    case "admin-actions":
      return [{ label: "Admin actions" }];
    case "admin-action":
      return [{ label: "Admin actions", href: href({ kind: "admin-actions" }) }, { label: adminActionSegment(page.procedure).split(".").pop() ?? page.procedure }];
    case "runbooks":
      return [{ label: "Observability", href: href({ kind: "obs-view", view: OBS_NAV_VIEWS[0] }) }, { label: "Runbooks" }];
    case "runbook":
      return [
        { label: "Observability", href: href({ kind: "obs-view", view: OBS_NAV_VIEWS[0] }) },
        { label: "Runbooks", href: href({ kind: "runbooks" }) },
        { label: page.name },
      ];
    case "status-page":
      return [{ label: "Observability", href: href({ kind: "obs-view", view: OBS_NAV_VIEWS[0] }) }, { label: "Uptime & Status page" }];
  }
}

/** The group each view sits in, for the breadcrumb: the shell's (Layout/sidebar/navConfig/items.tsx; U17). */
const GROUP_OF: Partial<Record<ObsNavView, string>> = {
  errors: "Observability",
  alerts: "Observability",
  traces: "Observability",
  rpc: "Observability",
  logs: "Observability",
  metrics: "Observability",
  profiles: "Observability",
  graph: "Observability",
  // Session replay's row is in Insights, its URL still Observability's.
  sessions: "Insights",
};

const isHubPage = (page: ConsolePage, hub: ProductAnalyticsHub | undefined) => !!hub && page.kind === "dashboard" && hub.keys.includes(page.key);

/**
 * The led console's breadcrumb: a view under its group ("Issues ›
 * Errors", "More tools › Logs") instead of "Observability". Null keeps the
 * console's own trail (`own`).
 */
export function groupedCrumbs(page: ConsolePage, own: Crumb[], productAnalytics?: ProductAnalyticsHub): Crumb[] | null {
  if (page.kind === "obs-view") {
    const group = GROUP_OF[page.view];
    return group ? [{ label: group }, { label: OBS_NAV_LABELS[page.view] }] : [{ label: OBS_NAV_LABELS[page.view] }];
  }
  if (isHubPage(page, productAnalytics)) return [{ label: "Analytics" }, ...own.slice(-1)];
  // Events & metrics is a tab of Analytics, as in the shell's nav.
  if (page.kind === "events") return [{ label: "Analytics" }, { label: "Events & metrics" }];
  // Releases and Environments sit under the shell nav's Services ▾ (U17), whose own page is the Services list.
  if (page.kind === "releases" || page.kind === "release" || page.kind === "environments" || page.kind === "environment") {
    return own[0]?.label === "Services" ? own : [{ label: "Services" }, ...own];
  }
  if (page.kind === "dashboard") {
    const rest = own.filter((crumb) => crumb.label !== "Observability");
    return rest[0]?.label === "Dashboards" ? rest : [{ label: "Dashboards" }, ...rest];
  }
  return null;
}
