// Copyright (c) 2026 Reliant Labs

/**
 * The nav's items (U6d, the owner's hybrid; prototype): every destination
 * once, with its href, its match and its all-projects behaviour. hybrid.ts
 * arranges them.
 *
 * All projects (several, or every one, in the switcher): Overview is the
 * projects' summary; Observability's views and Dashboards are the org-wide
 * pages (an in-page app filter); every other app page shows every project
 * in scope too (Forge/Console/severalProjects.tsx), at the focused project's
 * URL; the chat list groups by project.
 *
 * Settings' sections are not here but in settings.tsx, which only hybrid.ts
 * imports: they are Settings' own list (Settings/SettingsNavigation), and a
 * nav built from these items alone (the public demo's) must not pull it in.
 */

import {
  Activity,
  ArrowUpRight,
  BadgeCheck,
  CalendarDays,
  Compass,
  Megaphone,
  MessageSquareQuote,
  Radar,
  Radio,
  SquareKanban,
  SquareCheckBig,
  Target,
  BookOpen,
  Bot,
  Boxes,
  ChartLine,
  ClipboardCheck,
  Cpu,
  Flame,
  Sparkles,
  GitPullRequest,
  MonitorPlay,
  Network,
  Puzzle,
  Route,
  ScrollText,
  Split,
  Ticket,
  Waypoints,
  Zap,
  Plug,
  ShieldCheck,
  CreditCard,
  Database,
  Ellipsis,
  Globe,
  HardDrive,
  KeyRound,
  LayoutDashboard,
  LayoutGrid,
  ListChecks,
  ListOrdered,
  Lightbulb,
  MailWarning,
  Layers,
  Rocket,
  Receipt,
  Server,
  Settings,
  Table2,
  UserRound,
  Wrench,
} from "lucide-react";
import { navigation, topLevelNavigation } from "@reliantlabs/app-core/navigation";
import { navIcons } from "../navIcons";
import { WorkflowsIcon } from "@/components/icons/WorkflowsIcon";
import type { ComponentType, ReactNode } from "react";

import { connectorsPath, goalsPath, gtmLibraryPath, gtmPath, tasksPath, homePath, inboxPath, phonePath, projectChatsPath, projectPath, projectsPath, runsPath, sandboxesPath, settingsPath, usageBillingPath, withSearch, workflowLibraryPath, type GtmPage } from "@/lib/paths";
import { changesUIEnabled } from "@/lib/changesFeature";
import { runbooksUIEnabled } from "@/lib/runbooksFeature";
import { isWorkflowsAreaPath, workflowsTabForPath } from "@/lib/workflowsArea";

import { consoleNavEntries, consoleNavEntryLights, consoleNavEntryTarget, type ConsoleNavEntry, type ConsoleNavGroup } from "../../../Forge/Console/consoleNavRegistry";
import {
  authPath,
  consolePath,
  ML_EARLY_ACCESS_VIEWS,
  ML_VIEW_LABELS,
  ML_VIEWS,
  obsOverviewPath,
  OBS_NAV_LABELS,
  orgPath,
  type AnalyticsTab,
  type ConsolePage,
  type ConsoleTarget,
  type MlView,
  type ObsNavView,
} from "../../../Forge/Console/paths";
import { isAt, isAtOrBelow } from "../navLocation";
import { adminActions } from "./adminActions";
import { isChatPage } from "../shellProject";
import { gtmWaitingCount } from "../../../Gtm/shared/waiting";
import type { GtmAttentionCounts, NavArea, NavBadge, NavBadgeOf, NavCtx, NavGroup, NavHeading, NavItem, NavRow, NavSlot } from "./types";

const icon = (Icon: ComponentType<{ className?: string; "aria-hidden"?: "true" }>): ReactNode => <Icon className="size-4" aria-hidden="true" />;

// ── Helpers ─────────────────────────────────────────────────────────────────

const hasApp = (ctx: NavCtx) => !!ctx.app;

/** A console page of the focused app, in the app's env scope. */
const consoleHref = (page: ConsoleTarget) => (ctx: NavCtx) =>
  ctx.app ? withSearch(consolePath(ctx.app, page), { env: ctx.console?.env }) : undefined;

const pageIs = (...kinds: ConsolePage["kind"][]) => (ctx: NavCtx) => !!ctx.page && kinds.includes(ctx.page.kind);

function consoleRow(id: string, label: string, page: ConsolePage, rowIcon: ReactNode | undefined, kinds: ConsolePage["kind"][]): NavRow {
  return { kind: "row", id, label, icon: rowIcon, href: consoleHref(page), match: pageIs(...kinds), page: page.kind, available: hasApp };
}

export const heading = (id: string, label: string): NavHeading => ({ kind: "heading", id, label });
export const slot = (id: NavSlot["slot"]): NavSlot => ({ kind: "slot", id: `slot-${id}`, slot: id });

// ── The project ─────────────────────────────────────────────────────────────

/** ONE landing page per project (Home + Overview merged): its app's Overview, or the project's page; the summary across several. */
export const overview: NavRow = {
  kind: "row",
  id: "overview",
  testId: "sidebar-home-button",
  tour: "nav-overview",
  label: "Overview",
  icon: icon(LayoutDashboard),
  href: (ctx) => {
    if (ctx.mode !== "one") return projectsPath();
    if (ctx.app) return consolePath(ctx.app, { kind: "overview" });
    return ctx.projectId ? projectPath(ctx.projectId) : projectsPath();
  },
  match: (ctx) =>
    ctx.page?.kind === "overview" ||
    (ctx.mode !== "one" && isAt(ctx.pathname, projectsPath())) ||
    (!!ctx.projectId && isAt(ctx.pathname, projectPath(ctx.projectId))),
};

/** Buckets and managed Postgres (PAGES makes the page top-level). */
export const storage = consoleRow("storage", "Storage", { kind: "storage" }, icon(HardDrive), ["storage"]);
/** The app's database browser (`/data`), "Databases" under Data ▾ (U17). */
export const databases = consoleRow("databases", "Databases", { kind: "data" }, icon(Table2), ["data"]);
export const releases = consoleRow("releases", navigation.releases.label, { kind: "releases" }, icon(navIcons[navigation.releases.icon]), ["releases", "release"]);

/** The Environments page's previews view (`?show=previews`), a URL of its own. */
const showsPreviews = (ctx: NavCtx) => ctx.search.show === "previews";
const isPreviewEnv = (ctx: NavCtx) =>
  ctx.page?.kind === "environment" && (ctx.console?.envs ?? []).some((env) => env.preview && env.name === (ctx.page as { env: string }).env);

export const environments: NavRow = {
  ...consoleRow("environments", "Environments", { kind: "environments" }, icon(Layers), ["environments", "environment"]),
  match: (ctx) => (ctx.page?.kind === "environments" && !showsPreviews(ctx)) || (ctx.page?.kind === "environment" && !isPreviewEnv(ctx)),
};

export const previews: NavRow = {
  kind: "row",
  id: "previews",
  label: "Previews",
  flatIcon: icon(GitPullRequest),
  href: (ctx) => (ctx.app ? withSearch(consolePath(ctx.app, { kind: "environments" }), { env: ctx.console?.env, show: "previews" }) : undefined),
  match: (ctx) => (ctx.page?.kind === "environments" && showsPreviews(ctx)) || isPreviewEnv(ctx),
  page: "environments",
  available: hasApp,
};

/**
 * Services ▾ (U17, owner 2026-12-17; was Deployments ▾): what runs and how it
 * got there. Its label opens the Services list (a service and a workload are
 * its pages too); beneath it the releases list, the long-lived environments,
 * the previews. Promote and roll back stay on those pages.
 */
export const servicesGroup: NavGroup = {
  kind: "group",
  id: "services",
  tour: "nav-services",
  label: "Services",
  icon: icon(Boxes),
  href: consoleHref({ kind: "services" }),
  match: pageIs("services", "service", "workload"),
  page: "services",
  available: hasApp,
  children: [releases, environments, previews],
};
export const secrets = consoleRow("secrets", "Secrets", { kind: "secrets" }, icon(KeyRound), ["secrets"]);
export const domains = consoleRow("domains", "Domains", { kind: "domains" }, icon(Globe), ["domains"]);
/**
 * Auth: who can sign in to the app (its managed identity) and how. Beside
 * Data and Storage; "Sign-in users" left Configure for it (U6d).
 */
export const auth: NavRow = {
  kind: "row",
  id: "auth",
  label: "Auth",
  icon: icon(UserRound),
  href: (ctx) => (ctx.app ? withSearch(authPath(ctx.app), { env: ctx.console?.env }) : undefined),
  match: pageIs("auth", "users"),
  page: "auth",
  available: hasApp,
};

/** Data ▾ (U17): the app's database, its buckets, who signs in to it, and its admin actions (behind ADMIN_ACTIONS_UI). */
export const dataGroup: NavGroup = {
  kind: "group",
  id: "data",
  tour: "nav-data",
  label: "Data",
  icon: icon(Database),
  available: hasApp,
  children: [databases, storage, auth, adminActions],
};

/**
 * Inbox: a top-level row with its count, under Overview (owner, 15:02Z), and
 * again inside Agents › (agentsInbox, owner 2026-11-24), so a chat's drill-in
 * reaches it in one click. The Inbox page is not an Agents route: on /inbox
 * the nav is the top level and this row is the one lit.
 */
export const inbox: NavSlot = slot("inbox");
/**
 * Agents' Inbox row: the same slot (row, count, route) under its own id, ids
 * being unique within a config. The two never draw together: the top level
 * and the Agents drill-in replace one another.
 */
export const agentsInbox: NavSlot = { kind: "slot", id: "slot-agents-inbox", slot: "inbox" };
/** Its href and match, for the slot's row and the tests. */
export const inboxRow: NavRow = { kind: "row", id: "inbox", label: navigation.inbox.label, icon: icon(navIcons[navigation.inbox.icon]), href: () => inboxPath(), match: (ctx) => isAtOrBelow(ctx.pathname, inboxPath()) };
// ── Tasks ───────────────────────────────────────────────────────────────────

const tasksWaitingBadge: NavBadgeOf = (ctx) =>
  ctx.tasksWaiting && ctx.tasksWaiting > 0 ? { type: "count", value: ctx.tasksWaiting, label: ctx.tasksWaiting === 1 ? "task waiting on you" : "tasks waiting on you" } : undefined;

/**
 * Tasks ▾, under the Inbox: the org's tasks (components/Work), with Goals
 * inside it. Org-gated like GTM (`ctx.features.tasks`). Its count is the tasks
 * waiting on the person; they are not in the Inbox's.
 */
export const tasksGroup: NavGroup = {
  kind: "group",
  id: "tasks",
  label: "Tasks",
  icon: icon(SquareCheckBig),
  href: () => tasksPath(),
  match: (ctx) => isAtOrBelow(ctx.pathname, tasksPath()),
  available: (ctx) => ctx.features?.tasks === true,
  badge: tasksWaitingBadge,
  children: [{ kind: "row", id: "goals", label: "Goals", flatIcon: icon(Target), href: () => goalsPath(), match: (ctx) => isAtOrBelow(ctx.pathname, goalsPath()) }],
};

/** The audit log: every change to the app, from releases to settings. Its short label, with the full name as its hint. */
export const activity: NavRow = { ...consoleRow("activity", "Activity", { kind: "activity" }, icon(Activity), ["activity"]), hint: "Activity (audit log)" };
/** What this project's hosting costs (the org's is Usage & billing, in the footer). */
export const projectUsage = consoleRow("project-usage", "Usage", { kind: "usage" }, icon(Receipt), ["usage"]);

/** Configure ▾: Domains and Usage (U17, owner: Secrets and Activity moved to Security). */
export const configureGroup: NavGroup = {
  kind: "group",
  id: "configure",
  tour: "nav-configure",
  label: "Configure",
  icon: icon(Wrench),
  available: hasApp,
  children: [domains, projectUsage],
};

// ── Security (U6d; U17) ─────────────────────────────────────────────────────

/**
 * Security ▾ (U17, owner 2026-12-17): the pages that register into it
 * (consoleNavRegistry.ts, `group: "security"`: Vulnerabilities and SBOMs,
 * from the Security pages' own module), then Secrets, then Activity, the
 * audit log, last. Secrets and Activity are always mounted, so the group
 * shows in every app, registered rows or not.
 */
export const securityGroup: NavGroup = {
  kind: "group",
  id: "security",
  tour: "nav-security",
  label: "Security",
  icon: icon(ShieldCheck),
  available: hasApp,
  children: (ctx) => [...registeredRows(ctx, "security"), secrets, activity],
};

// ── Dashboards (one place only: bug 4) ──────────────────────────────────────

const hubKeys = (ctx: NavCtx) => ctx.console?.productAnalytics?.keys ?? [];

/** A dashboard page no row of its own lights: not an Analytics tab, not one of the app's listed dashboards. */
function isUnlistedDashboard(ctx: NavCtx): boolean {
  const page = ctx.page;
  if (page?.kind !== "dashboard" || hubKeys(ctx).includes(page.key)) return false;
  return !(ctx.console?.customDashboards ?? []).some((d) => d.dashKind === page.dashKind && d.key === page.key);
}

const dashboardsAvailable = (ctx: NavCtx) => hasApp(ctx) || ctx.mode !== "one";

/**
 * Dashboards ▾, Observability's first row (U17; was a top-level group): its
 * label opens the Dashboards page, and beneath it the app's own dashboards
 * (its repo's, saved ones). The only place dashboards are listed; across
 * several projects, the org-wide page.
 */
export const dashboards: NavGroup = {
  kind: "group",
  id: "dashboards",
  label: "Dashboards",
  flatIcon: icon(LayoutGrid),
  available: dashboardsAvailable,
  href: (c) => (c.mode !== "one" ? orgPath({ kind: "obs-view", view: "dashboards" }) : consoleHref({ kind: "dashboards" })(c)),
  match: (c) =>
    (c.page?.kind === "obs-view" && c.page.view === "dashboards") ||
    isUnlistedDashboard(c) ||
    (c.orgPage?.kind === "obs-view" && c.orgPage.view === "dashboards"),
  children: (ctx) => [
    ...(ctx.console?.customDashboards ?? []).map(
      (dashboard): NavRow => ({
        kind: "row",
        id: `dashboard-${dashboard.dashKind}-${dashboard.key}`,
        label: dashboard.title,
        flatIcon: icon(ChartLine),
        href: consoleHref({ kind: "dashboard", dashKind: dashboard.dashKind, key: dashboard.key }),
        match: (c) => c.page?.kind === "dashboard" && c.page.dashKind === dashboard.dashKind && c.page.key === dashboard.key,
      }),
    ),
  ],
};

// ── Observability ───────────────────────────────────────────────────────────

/** One Observability view: the focused app's, or the org-wide page across several projects. */
/** The flat nav's icon for each Observability view (NavRow `flatIcon`). */
const OBS_VIEW_ICONS: Record<ObsNavView, Parameters<typeof icon>[0]> = {
  graph: Network,
  rpc: Route,
  errors: navIcons[navigation.issues.icon],
  sessions: MonitorPlay,
  logs: ScrollText,
  traces: Waypoints,
  ai: Bot,
  review: ClipboardCheck,
  metrics: ChartLine,
  profiles: Flame,
  dashboards: LayoutGrid,
  alerts: navIcons[navigation.alerts.icon],
};

function obsRow(view: ObsNavView, extra: Partial<NavRow> = {}): NavRow {
  return {
    kind: "row",
    id: `obs-${view}`,
    label: OBS_NAV_LABELS[view],
    flatIcon: icon(OBS_VIEW_ICONS[view]),
    // Across several projects, the org page, with the console's environment (it narrows to that env in every app).
    href: (ctx) => (ctx.mode !== "one" ? withSearch(orgPath({ kind: "obs-view", view }), { env: ctx.console?.env }) : consoleHref({ kind: "obs-view", view })(ctx)),
    match: (ctx) =>
      (ctx.page?.kind === "obs-view" && ctx.page.view === view) || (ctx.orgPage?.kind === "obs-view" && ctx.orgPage.view === view),
    available: (ctx) => hasApp(ctx) || ctx.mode !== "one",
    ...extra,
  };
}

/** Site insights (was Speed insights): a site's speed, SEO and accessibility, one page with a tab each. */
const siteInsights: NavRow = {
  kind: "row",
  id: "site-insights",
  label: "Site insights",
  flatIcon: icon(Zap),
  href: consoleHref({ kind: "site-insights" }),
  match: pageIs("site-insights"),
  page: "site-insights",
  available: hasApp,
};

/** The console's firing alerts, on Alerts and on Observability's own row. */
const firingBadge: NavBadgeOf = (ctx) => {
  const firing = ctx.console?.alertsFiring ?? 0;
  return firing > 0 ? { type: "count", value: firing, tone: "danger", label: firing === 1 ? "alert firing" : "alerts firing" } : undefined;
};

const alertsRow = obsRow("alerts", { badge: firingBadge });

/**
 * Runbooks: what the team knows about each alert, service and dependency
 * (Forge/Observability/Runbooks). Listed behind the web config's RUNBOOKS_UI,
 * and always while one of its pages is open (an alert's runbook_url).
 */
const runbooksRow: NavRow = {
  kind: "row",
  id: "obs-runbooks",
  label: "Runbooks",
  flatIcon: icon(BookOpen),
  href: consoleHref({ kind: "runbooks" }),
  match: pageIs("runbooks", "runbook"),
  page: "runbooks",
  available: (ctx) => hasApp(ctx) && (runbooksUIEnabled() || pageIs("runbooks", "runbook")(ctx)),
};

/**
 * "More views", a fold at the end of Observability (U17, owner): the views
 * used less often than the six above it, Profiles where it has data.
 */
export const moreViewsGroup: NavGroup = {
  kind: "group",
  id: "obs-more",
  label: "More views",
  flatIcon: icon(Ellipsis),
  available: (ctx) => hasApp(ctx) || ctx.mode !== "one",
  children: [
    obsRow("metrics"),
    obsRow("graph"),
    obsRow("rpc"),
    obsRow("profiles", { available: (ctx) => (hasApp(ctx) || ctx.mode !== "one") && ctx.console?.optionalViews?.profiles !== false }),
    obsRow("ai"),
    obsRow("review"),
  ],
};

/** Session replay: its page is an Observability view, its row in Insights (U17). */
export const sessionsRow = obsRow("sessions");

/** The Observability Overview: golden signals, top errors, slowest endpoints, firing alerts (OVERVIEW agent's page). */
const isObsOverview = (ctx: NavCtx) => ctx.page?.kind === "obs-overview" || ctx.orgPage?.kind === "observability";

/**
 * Observability ▾ (U17, owner 2026-12-17; was a drill-in): it opens in place.
 * Its label opens its Overview (the app's, or the org-wide page across
 * several projects) and carries the firing-alerts count, open or folded.
 * Beneath it Dashboards, the five views used most, the pages registered
 * into it (consoleNavRegistry.ts `group: "observability"`: the Uptime &
 * Status page), then "More views".
 */
export const observabilityGroup: NavGroup = {
  kind: "group",
  id: "observability",
  tour: "nav-observability",
  label: topLevelNavigation.observe.label,
  icon: icon(navIcons[topLevelNavigation.observe.icon]),
  href: (ctx) =>
    ctx.mode !== "one" ? withSearch(orgPath({ kind: "observability" }), { env: ctx.console?.env }) : ctx.app ? withSearch(obsOverviewPath(ctx.app), { env: ctx.console?.env }) : undefined,
  match: isObsOverview,
  page: "obs-overview",
  available: (ctx) => hasApp(ctx) || ctx.mode !== "one",
  badge: firingBadge,
  children: (ctx) => [dashboards, obsRow("logs"), obsRow("traces"), obsRow("errors"), alertsRow, runbooksRow, ...registeredRows(ctx, "observability"), moreViewsGroup],
};

// ── ML ──────────────────────────────────────────────────────────────────────

/** The flat nav's icon for each ML page (NavRow `flatIcon`). */
const ML_VIEW_ICONS: Record<MlView, typeof Activity> = {
  overview: LayoutDashboard,
  runs: Rocket,
  evals: ListChecks,
  models: Boxes,
  inference: Sparkles,
  fleet: Server,
  queues: ListOrdered,
  recommendations: Lightbulb,
  setup: Layers,
};

function mlRow(view: MlView): NavRow {
  return {
    kind: "row",
    id: `ml-${view}`,
    label: ML_VIEW_LABELS[view],
    flatIcon: icon(ML_VIEW_ICONS[view]),
    href: () => orgPath({ kind: "ml", view }),
    match: (ctx) => ctx.orgPage?.kind === "ml" && ctx.orgPage.view === view,
    // A stage the page is in, not something asking for attention (NavBadge `label`).
    ...(ML_EARLY_ACCESS_VIEWS.includes(view) ? { badge: () => ({ type: "label" as const, text: "Early access" }) } : {}),
  };
}

export const mlRows: readonly NavRow[] = ML_VIEWS.map(mlRow);

/** The ML tab's pages: all are org pages (Forge/Ml). */
export const isMlRoute = (ctx: NavCtx): boolean => ctx.orgPage?.kind === "ml";

/**
 * ML › (forge docs/proposals/ml-workloads.md §8): a drill-in, under
 * Insights ▾ (U17): on its pages its rows take the nav column. Shown to every signed-in org, entitled or not, so the
 * feature can be found: without the "ml" entitlement every page is the one
 * access page (Forge/Ml/MlAccessPage). Its pages are the org's, so it needs
 * no app.
 */
export const mlArea: NavArea = {
  kind: "area",
  id: "ml",
  label: "ML",
  icon: icon(Cpu),
  match: isMlRoute,
  href: mlRows[0].href,
  children: mlRows,
};

// ── Insights (U17: Analytics and ML) ────────────────────────────────────────

const analyticsTabOf = (ctx: NavCtx): AnalyticsTab | null =>
  ctx.page?.kind === "analytics" ? (ctx.page.tab ?? "overview") : ctx.page?.kind === "events" ? "events" : null;

/** Which nav group a registered entry joins: Security's, Observability's, or Insights (every other entry). */
const groupOf = (entry: ConsoleNavEntry): ConsoleNavGroup => (entry.group === "security" || entry.group === "observability" ? entry.group : "product-analytics");

/**
 * The rows other modules register (consoleNavRegistry.ts; Experiments, first)
 * into `group`, each while the app has it: after Experiments in Insights,
 * before "More views" in Observability, or first in Security.
 */
function registeredRows(ctx: NavCtx, group: ConsoleNavGroup): NavRow[] {
  const model = ctx.console;
  if (!model) return [];
  return consoleNavEntries()
    .filter((entry) => groupOf(entry) === group && (entry.available?.(model) ?? true))
    .map((entry) => ({
      kind: "row" as const,
      id: `registered-${entry.id}`,
      label: entry.label,
      flatIcon: entry.icon ?? icon(Puzzle),
      href: consoleHref(consoleNavEntryTarget(entry)),
      match: (c: NavCtx) => consoleNavEntryLights(entry, c.page),
    }));
}

/**
 * Experiments: the project's Forge Changes (Forge/Experiments). Listed behind
 * the web config's CHANGES_UI, and always while one of its pages is open.
 */
const experimentsRow: NavRow = {
  ...consoleRow("experiments", "Feature flags & experiments", { kind: "experiments" }, undefined, ["experiments", "experiment"]),
  flatIcon: icon(Split),
};
const experimentsShown = (ctx: NavCtx): boolean => changesUIEnabled() || pageIs("experiments", "experiment")(ctx);

/**
 * Product analytics (U17): one row for the Analytics page, whose own tabs are
 * Product overview, Users, Product, Acquisition and Events & metrics (they
 * were five rows of Analytics ▾). It is lit on each tab and on the built-in
 * hub's dashboards.
 */
export const productAnalytics: NavRow = {
  kind: "row",
  id: "analytics",
  tour: "nav-analytics",
  label: navigation.analytics.label,
  flatIcon: icon(navIcons[navigation.analytics.icon]),
  href: consoleHref({ kind: "analytics" }),
  match: (ctx) => analyticsTabOf(ctx) !== null || (ctx.page?.kind === "dashboard" && hubKeys(ctx).includes(ctx.page.key)),
  page: "analytics",
  available: hasApp,
};

/**
 * Insights ▾ (U17, owner 2026-12-17; was Analytics ▾ and ML ›): who uses the
 * app and how — Product analytics, Experiments (CHANGES_UI) and the rows
 * registered into it, ML › (still a drill-in to the org's pages, so it shows
 * with no app too), Sessions and Site insights (their pages keep their
 * Observability URLs).
 */
export const insightsGroup: NavGroup = {
  kind: "group",
  id: "insights",
  label: topLevelNavigation.insights.label,
  icon: icon(navIcons[topLevelNavigation.insights.icon]),
  children: (ctx) => [
    productAnalytics,
    ...(experimentsShown(ctx) ? [experimentsRow] : []),
    ...registeredRows(ctx, "product-analytics"),
    mlArea,
    sessionsRow,
    siteInsights,
  ],
};

// ── Agents ──────────────────────────────────────────────────────────────────

export const workflowsGroup: NavGroup = {
  kind: "group",
  id: "workflows",
  label: "Workflows",
  icon: icon(WorkflowsIcon),
  trail: "workflows-pill",
  children: [
    { kind: "row", id: "workflows-runs", label: navigation.runs.label, flatIcon: icon(navIcons[navigation.runs.icon]), href: () => runsPath(), match: (ctx) => workflowsTabForPath(ctx.pathname) === "runs" },
    { kind: "row", id: "workflows-library", label: "Library", flatIcon: icon(BookOpen), href: () => workflowLibraryPath(), match: (ctx) => workflowsTabForPath(ctx.pathname) === "workflows" },
  ],
};

/** "Machines" in the UI is "Agent sandboxes" now (round 5); under Agents, "Sandboxes". */
export const sandboxes: NavRow = {
  kind: "row",
  id: "sandboxes",
  label: "Sandboxes",
  icon: icon(Server),
  href: () => sandboxesPath(),
  match: (ctx) => isAtOrBelow(ctx.pathname, sandboxesPath()),
  // Machine housekeeping lives on the sandboxes' pages, not in the Inbox.
  trail: "sandboxes-housekeeping",
};

/** Settings' Integrations and Tools (MCP) URLs, which are the Connectors page. */
function isOnConnectors(pathname: string): boolean {
  return isAtOrBelow(pathname, settingsPath("integrations")) || isAtOrBelow(pathname, settingsPath("mcp"));
}

/** Connectors: the accounts and tools agents use, as one list. */
export const connectors: NavRow = {
  kind: "row",
  id: "connectors",
  label: "Connectors",
  icon: icon(Plug),
  href: () => connectorsPath(),
  match: (ctx) => isAtOrBelow(ctx.pathname, connectorsPath()) || isOnConnectors(ctx.pathname),
};

/** The routes that are Agents: the chats (home, a project's, one chat, New chat), Phone, Workflows, the sandboxes, Connectors. */
export const isAgentsRoute = (ctx: NavCtx): boolean =>
  isChatPage(ctx.pathname) || isAtOrBelow(ctx.pathname, phonePath()) || isWorkflowsAreaPath(ctx.pathname) || isAtOrBelow(ctx.pathname, sandboxesPath()) || connectors.match!(ctx);

/** Agents' rows; the chat list last, so in the drill-in it takes the rest of the column. */
// AI providers left Agents (U6e, owner): it lives in Settings only.
// Inbox joined it under New chat (owner, 2026-11-24); it stays at the top level too.
const agentsChildren: readonly NavItem[] = [slot("new-chat"), agentsInbox, slot("phone"), workflowsGroup, sandboxes, connectors, slot("chat-list")];

const AgentsIcon = navIcons[topLevelNavigation.agents.icon];

/** Agents › — one of the two drill-ins; its mark is Reliant's, to set it apart. */
export const agentsArea: NavArea = {
  kind: "area",
  id: "agents",
  label: topLevelNavigation.agents.label,
  icon: <AgentsIcon className="size-4 shrink-0" />,
  match: isAgentsRoute,
  // Its first page: the chats (the project's, or every project's).
  href: (ctx) => (ctx.mode === "one" && ctx.projectId ? projectChatsPath(ctx.projectId) : homePath()),
  trail: "chats-need-you",
  children: agentsChildren,
};

// ── GTM ─────────────────────────────────────────────────────────────────────

/** GTM's rows: each a page under /gtm (components/Gtm). */
function gtmRow(page: GtmPage, label: string, Icon: typeof Activity, badge?: NavBadgeOf): NavRow {
  return { kind: "row", id: `gtm-${page}`, label, flatIcon: icon(Icon), href: () => gtmPath(page), match: (ctx) => isAtOrBelow(ctx.pathname, gtmPath(page)), badge };
}

/** A number for work that stays put until a person acts. */
const gtmWaiting = (n: number): NavBadge | undefined => (n > 0 ? { type: "count", value: n, label: "waiting for you" } : undefined);
/** A dot for a suggestion a person may take up. */
const gtmSuggested = (n: number, label: string): NavBadge | undefined => (n > 0 ? { type: "dot", label } : undefined);
const gtmBadge = (of: (counts: GtmAttentionCounts) => NavBadge | undefined): NavBadgeOf => (ctx) => ctx.gtmAttention && of(ctx.gtmAttention);

/** The area's badge: its rows' numbers added up, else a dot when a row has one. */
const gtmAreaBadge = gtmBadge((c) => gtmWaiting(gtmWaitingCount(c)) ?? gtmSuggested(c.proposedStrategies + c.newSignals, "New suggestions"));

/** The strategy library is Strategies' library view (`/gtm/strategy?view=library`), with a row of its own. */
const inStrategyLibrary = (ctx: NavCtx) => isAtOrBelow(ctx.pathname, gtmPath("strategy")) && ctx.search.view === "library";

/**
 * GTM › — a drill-in like Agents: Overview, In review, Needs response, Strategies, Strategy library,
 * Campaigns, Workflows, Calendar, Events, Channels, Positioning & facts, Voice, Signals, Settings. Org-gated:
 * shown only when the server says the org may see it (`ctx.features.gtm`,
 * components/Gtm/shared/access.ts); hidden while that answer is missing.
 */
export const gtmArea: NavArea = {
  kind: "area",
  id: "gtm",
  label: "GTM",
  icon: icon(Megaphone),
  match: (ctx) => isAtOrBelow(ctx.pathname, gtmPath()),
  href: () => gtmPath(),
  available: (ctx) => ctx.features?.gtm === true,
  badge: gtmAreaBadge,
  children: [
    { kind: "row", id: "gtm-overview", label: "Overview", flatIcon: icon(LayoutDashboard), href: () => gtmPath(), match: (ctx) => isAt(ctx.pathname, gtmPath()) },
    // The page lists both: posts and emails in review, and sends whose outcome is unknown.
    gtmRow("review", "In review", ClipboardCheck, gtmBadge((c) => gtmWaiting(c.inReview + c.sendsInDoubt))),
    gtmRow("inbox", "Needs response", MailWarning, gtmBadge((c) => gtmWaiting(c.needsResponse))),
    // Strategies stays dark on the library: that row is lit instead.
    { ...gtmRow("strategy", "Strategies", Compass, gtmBadge((c) => gtmSuggested(c.proposedStrategies, "Proposed strategies"))), match: (ctx) => isAtOrBelow(ctx.pathname, gtmPath("strategy")) && !inStrategyLibrary(ctx) },
    { kind: "row", id: "gtm-library", label: "Strategy library", flatIcon: icon(BookOpen), href: () => gtmLibraryPath(), match: inStrategyLibrary },
    gtmRow("campaigns", "Campaigns", SquareKanban),
    gtmRow("workflows", "Workflows", WorkflowsIcon),
    gtmRow("calendar", "Calendar", CalendarDays),
    gtmRow("events", "Events", Ticket),
    gtmRow("channels", "Channels", Radio),
    gtmRow("positioning", "Positioning & facts", BadgeCheck),
    gtmRow("voice", "Voice", MessageSquareQuote),
    gtmRow("signals", "Signals", Radar, gtmBadge((c) => gtmSuggested(c.newSignals, "New signals"))),
    gtmRow("settings", "Settings", Settings),
  ],
};

// ── The footer ──────────────────────────────────────────────────────────────

export const usageBilling: NavRow = {
  kind: "row",
  id: "usage-billing",
  label: "Usage & billing",
  icon: icon(CreditCard),
  href: () => usageBillingPath(),
  match: (ctx) => isAt(ctx.pathname, usageBillingPath()),
};

/**
 * Settings' sections take the column here (navConfig/settings.tsx), except
 * Agent sandboxes: Agents owns that page and must be the only area lit there.
 * Keep this matcher independent of Settings' modules for the public demo.
 */
export const isSettingsRoute = (ctx: NavCtx) =>
  isAtOrBelow(ctx.pathname, settingsPath()) && !isAtOrBelow(ctx.pathname, sandboxesPath()) && !isOnConnectors(ctx.pathname);

/** Settings: a plain link (U6d, owner); bare /settings opens the section last visited. */
export const settings: NavRow = {
  kind: "row",
  id: "settings",
  label: navigation.settings.label,
  icon: icon(navIcons[navigation.settings.icon]),
  href: () => settingsPath(),
  match: isSettingsRoute,
  action: "update-button",
  testId: "sidebar-settings-button",
};

/**
 * Help's slot (sidebar/HelpMenu draws it in the app). Its label, icon and
 * test id are HelpMenu's trigger's, drawn only when a host disables the slot.
 */
export const help: NavSlot = { ...slot("help"), label: navigation.help.label, icon: icon(navIcons[navigation.help.icon]), testId: "nav-help" };

/**
 * The footer. Help sits beside Settings: the journeys, the docs and the
 * shortcuts, and the way back to a dismissed Setup Guide.
 */
export const footer: readonly NavItem[] = [usageBilling, help, settings];

export const externalMark = <ArrowUpRight className="size-3.5" aria-hidden="true" />;
