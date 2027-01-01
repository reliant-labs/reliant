/**
 * Centralized Zod schemas for every route's search params.
 *
 * These live in a separate file (not in `routes.tsx`) so that tests and
 * non-React code can import them without dragging in the entire route-tree
 * dependency graph (App, Monaco, gRPC clients, etc.). `routes.tsx` imports
 * from here; so does `routes.test.tsx`.
 *
 * tanstack-router already JSON-parses values during parseSearch, so these
 * just validate structure; navigate() with object values round-trips cleanly
 * without any manual encodeURIComponent/JSON.stringify in callers.
 */

import { z } from "zod";
import { START_VALUES } from "./components/Apps/appStart";
import { pickActivitySearch, type ActivitySearch } from "./components/Forge/Activity/activityUrl-model";
import type { LaunchPlan } from "./components/OnboardingFlow/types";
import { DASHBOARD_GROUPS } from "./components/Forge/Observability/Dashboards/dashboardGroups";
import { COMPARE_MODES, REFRESH_INTERVALS } from "./components/Forge/Observability/Dashboards/dashboardModel";
import { RELEASE_TABS, STATUS_FILTERS } from "./components/Forge/Releases/releaseModel";
import { OVERVIEW_KIND_FILTERS, OVERVIEW_STATUS_FILTERS, WORKLOAD_TABS } from "./components/Forge/Workloads/workloadModel";
import { AI_GROUPINGS, ALERTS_TABS, OBS_VIEWS, type ObsSearch } from "./components/Forge/Observability/obsSearch";
import { isBucketName, isSendableKey, MAX_TOKEN_LENGTH, type StorageSearch } from "./components/Forge/Storage/storageUrl-model";
import { DATA_PAGE_SIZES, MAX_OFFSET, type DataSearch } from "./components/Forge/Data/dataUrl-model";
import type { VulnSearch } from "./components/Forge/Security/vulnModel";
import { MIN_SEVERITIES } from "./services/controlPlane/vulnerabilities/types";
import { RUN_SOURCES, RUN_STATUSES, type RunsSearch as TestRunsSearch } from "./components/Forge/Tests/runsModel";
import { FLAKY_STATE_FILTERS, type FlakySearch } from "./components/Forge/Tests/flakyModel";
import { COST_EVENTS, COST_WINDOW_PARAMS, type CostSearch } from "./components/Forge/Tests/costModel";
import { HEALTH_WINDOWS } from "./services/controlPlane/observability/deliveryTypes";
import { ISSUE_PLATFORMS, ISSUE_SORTS } from "./services/controlPlane/observability/issuesTypes";
import { RANGE_PRESETS } from "./services/controlPlane/observability/window";
import { RUNBOOK_KINDS, RUNBOOK_TRUSTS } from "./services/controlPlane/observability/runbooksTypes";
import type { RunbooksSearch } from "./components/Forge/Observability/Runbooks/runbookModel";
import { ADMIN_RUN_STATUSES } from "./services/controlPlane/adminActions/adminActionsTypes";

// The onboarding journey's active step lives in the URL as
// `?tour=<journey>:<step>` (grammar: components/Onboarding/tourParam.ts) —
// absence means no tour. A plain string here: the hook resolves it against
// the journey registry and ignores what it can't, so an unknown or retired
// value is "no tour", never a route error. The root route retains the param
// across navigations (routes.tsx).
const tourParam = z.string().optional().catch(undefined);

/**
 * The onboarding plan as `?plan=` carries it.
 *
 * A key this build does not know is DROPPED, never refused: the plan outlives
 * a release (a bookmark, an open tab, an OAuth round-trip), so a field since
 * removed from LaunchPlan must not fail the route. The other direction, a
 * field on LaunchPlan missing here (which would be silently lost), is a type
 * error below.
 */
export const launchPlanSchema = z.object({
  // Keep in sync with OnboardingIntent in
  // components/OnboardingFlow/types.ts — only the values the rendered
  // wizard can set are accepted here.
  intent: z.enum(["build_app", "existing_codebase", "chat"]).optional(),
  compute: z
    .enum(["cloud_free_trial", "cloud_paid", "local_daemon", "undecided"])
    .optional(),
  repo: z
    .object({
      provider: z.enum(["github", "gitlab", "bitbucket"]),
      url: z.string(),
      branch: z.string().optional(),
    })
    .optional(),
  localPath: z.string().optional(),
  projectName: z.string().optional(),
  workflowId: z.string().optional(),
  modelProvider: z
    .enum([
      "reliant_credits",
      "openai",
      "anthropic",
      "openrouter",
      "copilot",
      "antigravity",
      "other",
      "not_configured",
    ])
    .optional(),
  workflowParams: z.record(z.string(), z.unknown()).optional(),
  // Idempotency key for the onboarding commit point. See LaunchPlan.commitKey
  // — it is in the URL so a reload mid-provision resumes the same commit.
  // (`daemonProvisioning` was removed with the speculative provisioning it
  // recorded.)
  commitKey: z.string().optional(),
  // The checkout step's selections, and the server-confirmed results. All
  // four are in the URL so a reload mid-payment resumes the same purchase
  // rather than restarting it.
  //
  // Settlement is recorded PER LEG (see LaunchPlan.computeSettled): a single
  // `paid` verdict recorded that the bills were settled without recording
  // what was bought, so credit bought on a local plan silently satisfied a
  // cloud subscription the user then chose via Back.
  computePlanId: z.string().optional(),
  aiCreditCents: z.number().optional(),
  computeSettled: z.boolean().optional(),
  creditSettled: z.boolean().optional(),
  // The compute step resolved itself (the user already had a daemon), so it
  // is hidden from the progress bar and Back is suppressed on the next step.
  // See LaunchPlan.computeAutoSkipped.
  computeAutoSkipped: z.boolean().optional(),
});

/* ---------------------------------------------------------------------------
 * Drift guard: launchPlanSchema vs LaunchPlan
 *
 * The plan round-trips through the URL and the schema above drops what it does
 * not declare, so a field present on the LaunchPlan interface but absent here
 * would not fail to compile and would not fail any test — it would vanish the
 * first time it is written to the URL, and onboarding would never get past the
 * step that set it.
 *
 * Everything below is types only: it erases completely and costs nothing at
 * runtime, but `tsc -b` (CI runs `npm run typecheck`) fails on drift. It lives
 * in this source file rather than a test because tsconfig.app.json excludes
 * `*.test.*`, so a guard written in a test file would never be type-checked.
 * ------------------------------------------------------------------------ */

type LaunchPlanSearch = z.infer<typeof launchPlanSchema>;

/**
 * Fails to compile unless `Offenders` is `never`, and names the offending keys
 * in the error text ("Type '\"foo\"' does not satisfy the constraint 'never'").
 */
type AssertNoDrift<_Offenders extends never> = void;

// Key-set equality, checked in both directions.
//
// This is the check that catches the real bug, and plain assignability is NOT
// a substitute for it: TypeScript is structural, so a `Partial<LaunchPlan>`
// carrying an extra field is still assignable to the schema's inferred type.
// An assignability-only guard compiles clean against precisely the drift that
// broke the route. Verified by experiment before writing this.
export type _NoKeyMissingFromSchema = AssertNoDrift<
  Exclude<keyof LaunchPlan, keyof LaunchPlanSearch>
>;
export type _NoKeyMissingFromLaunchPlan = AssertNoDrift<
  Exclude<keyof LaunchPlanSearch, keyof LaunchPlan>
>;

// Value-type agreement on the shared keys. Key-set equality alone would let
// `foo: string` on one side and `foo: boolean` on the other pass, so each
// direction is also checked for assignability. The schema is all-optional by
// design (the plan is filled in step by step), so the comparison is against
// `Partial<LaunchPlan>`.
//
// Asserted against `true` rather than a `void`/`never` pair on purpose:
// `never` is assignable to everything, so a constraint like `T extends void`
// is satisfied by `never` and the check silently passes no matter what.
type AssertTrue<_T extends true> = void;
export type _SchemaMatchesLaunchPlan = AssertTrue<
  LaunchPlanSearch extends Partial<LaunchPlan> ? true : false
>;
export type _LaunchPlanMatchesSchema = AssertTrue<
  Partial<LaunchPlan> extends LaunchPlanSearch ? true : false
>;

export type IndexSearch = z.infer<typeof indexSearchSchema>;
/**
 * `?projects=<id>,<id>`: the chat list's filter of two or more projects
 * (lib/chatProjectFilter; one project is `/project/<id>`, none is all, and
 * `all` says so: the shell's All, lib/urlState/shellScope.ts). It
 * rides on every chat shell and app console page (retainSearchParams on
 * their layout routes), so a tab's selection is in its own URL, never shared
 * with another tab. Comma-separated ids; anything unreadable is no filter,
 * never a route error.
 */
const projectsParam = z
  .union([z.string(), z.number()])
  .transform(String)
  .optional()
  .catch(undefined);

/**
 * `?focus=<catalog key>`: while several or all projects are in view, which
 * one's app sections the nav opens (lib/urlState/shellScope.ts focusParam).
 */
const focusSearchParam = z.union([z.string(), z.number()]).transform(String).optional().catch(undefined);

/** The search keys every chat shell and app console navigation keeps (a navigation that sets one to undefined drops it). */
export const PROJECTS_CARRIED = ["projects", "focus", "group", "tag"] as const;

/**
 * `?group=<id>` and `?tag=<key:value>[,…]`: the shell's lens, a project group
 * or the projects carrying a tag (lib/urlState/shellScope.ts groupParam,
 * tagParam), parsed there; anything unreadable is no lens.
 */
const lensSearchParam = z.union([z.string(), z.number()]).transform(String).optional().catch(undefined);

export const indexSearchSchema = z.object({
  plan: launchPlanSchema.optional(),
  "reset-onboarding": z.boolean().optional(),
  // The backend sets `?github_connected=true` (literal "true") on success.
  // tanstack-router's default parseSearch runs JSON.parse on each value, so
  // it arrives here as a boolean — not a string. Same for any URL where the
  // value happens to be JSON-parseable.
  github_connected: z.boolean().optional(),
  // Set after a GitHub App install/setup return. Distinct from
  // github_connected because no credential was created — the user changed
  // which repositories an existing installation can reach.
  github_installed: z.boolean().optional(),
  github_error: z.string().optional(),
  github_error_msg: z.string().optional(),
  // Dev-only toggles. devForceShow is "true" → boolean true after parseSearch;
  // onboarding-credits is "eligible"/"ineligible" which JSON.parse can't parse,
  // so it stays a string.
  devForceShow: z.boolean().optional(),
  "onboarding-credits": z.string().optional(),
  tour: tourParam,
  // `?start=` opens the new chat with a starter in the composer
  // (components/Apps/appStart.ts): `app` is the app-building composer every
  // "build an app" entry lands on; `repo` and `chat` are the first messages
  // onboarding offers on finishing. HomeNewChat applies it and drops it once
  // the chat is created.
  start: z.enum(START_VALUES).optional(),
  projects: projectsParam,
  focus: focusSearchParam,
  group: lensSearchParam,
  tag: lensSearchParam,
});

/**
 * The search the chat shell and the app console carry across every page
 * (PROJECTS_CARRIED): the chat list's project filter. Validated on their
 * layout routes, so each tab's selection is its own URL.
 */
export const projectsCarrySearchSchema = z.object({ projects: projectsParam, focus: focusSearchParam, group: lensSearchParam, tag: lensSearchParam });

export const authSearchSchema = z.object({
  redirect: z.string().optional(),
});

/**
 * Free text the router may have parsed as JSON: a search for "981" or a
 * version "1.2" arrives as a number, and must stay the text it was.
 */
const textParam = z.union([z.string(), z.number().transform(String)]).optional().catch(undefined);

// Search params for the apps list (Projects' apps, `/projects?show=apps`; once
// `/apps`). `claimed` names the app (the forge project) a
// finished claim just made the user's own, so the page can point at it. It is
// a highlight, not a filter: every app is still listed, and the param is
// dropped once the page has shown it.
export const appsSearchSchema = z.object({
  claimed: z.string().optional(),
  // A claim paused one of the person's two free static sites (they chose which):
  // the name of the paused site, and which one they kept live. The page says what
  // happened and that subscribing undoes it.
  pausedSite: z.string().optional(),
  kept: z.enum(["claimed", "existing"]).optional(),
});

// Search params for `/projects`: the filter (`show`: every project, or only the
// apps, or only the sites) and a search (`q`, which the page starts with;
// components/Projects/ProjectsPage.tsx), plus what
// the Apps page took, since a claim now lands on Projects' apps and the
// retired /apps and /sites redirect there with their query (lib/paths/legacy.ts).
export const projectsSearchSchema = appsSearchSchema.extend({
  show: z.enum(["apps", "sites"]).optional().catch(undefined),
  q: textParam,
  /** With several projects in the shell, the page is their Home; `browse` lists every project instead. */
  browse: z.coerce.number().optional().catch(undefined),
  /** A link to a folded section: `apps` opens "Apps without a project" and scrolls to it. */
  section: z.enum(["apps"]).optional().catch(undefined),
});

// Search params for `/upgrade`. `returnTo` is the URL the user should be sent
// back to after they link a real identity (with an email) onto their existing
// anonymous account — e.g. the admin billing page. Validated at the call site
// (same-origin relative path only) before any redirect; see UpgradeAccount.tsx.
export const upgradeSearchSchema = z.object({
  returnTo: z.string().optional(),
});

// Search params for `/auth/callback`. Two different arrivals land here:
//
//   - OAuth (and any PKCE email link): `code`, exchanged for a session.
//   - A non-PKCE email confirmation link: `token_hash` + `type`, verified
//     directly. Which of the two Supabase sends is decided by the email
//     template in the hosted dashboard, which this repo cannot see or version,
//     so both shapes have to be accepted.
//
// `type` mirrors supabase-js's EmailOtpType. An unknown value is dropped by the
// enum rather than forwarded to verifyOtp.
export const oauthCallbackSearchSchema = z.object({
  code: z.string().optional(),
  token_hash: z.string().optional(),
  type: z
    .enum(["signup", "invite", "magiclink", "recovery", "email_change", "email"])
    .optional(),
  state: z.string().optional(),
  error: z.string().optional(),
  error_description: z.string().optional(),
  source: z.enum(["signin", "link"]).optional(),
  returnTo: z.string().optional(),
});

// Search params for `/auth/github/callback` — the app-owned GitHub OAuth
// connect callback. GitHub redirects here with `code` + `state` on success, or
// `error` + `error_description` on denial. The route exchanges the code via the
// ExchangeGithubOAuthCode RPC (state carries identity), then navigates to the
// decoded returnTo. Owning this route in the SPA (rather than proxying to the
// control-plane GET handler) is what makes the flow work on Firebase, whose
// SPA-rewrites can't proxy to the GKE backend.
// GitHub returns to this one URL from two different flows, and they do not
// carry the same parameters:
//
//   OAuth (web application flow):  ?code=…&state=…
//   App INSTALL (setup redirect):  ?installation_id=…&setup_action=install
//                                  [&code=… when "Request user authorization
//                                  during installation" is enabled]
//
// The install return has NO state, because we never issued one — GitHub
// initiated that redirect. Requiring state unconditionally is what made a
// successful install land on "Invalid GitHub callback".
export const githubOAuthCallbackSearchSchema = z.object({
  code: z.string().optional(),
  state: z.string().optional(),
  error: z.string().optional(),
  error_description: z.string().optional(),
  /** Present only on an App install/setup return. GitHub documents this as
   *  spoofable, so it is treated as a hint to refresh, never as authority. */
  installation_id: z.coerce.string().optional(),
  /** "install" or "update" on a setup redirect; absent for plain OAuth. */
  setup_action: z.string().optional(),
});

/** What the API relays a connection OAuth flow back to the web app with. */
export const connectionOAuthCallbackSearchSchema = z.object({
  code: z.string().optional(),
  state: z.string().optional(),
  /** An error class ("denied", "invalid"), never the provider's own text. */
  error: z.string().optional(),
  redirect_after: z.string().optional(),
});

export const proxyAuthSearchSchema = z.object({
  return: z.string().optional(),
});

// Workflow builder search params — `drill` is a one-shot signal used by the
// onboarding tour to land the user inside a named loop/workflow node after the
// builder loads.
export const workflowSearchSchema = z.object({
  // The project the workflow belongs to, so a refresh or a pasted link
  // resolves it (useRouteProjectResolution) — the builder's routes never
  // mount ModernApp, which is what restores a project anywhere else.
  project: z.string().optional(),
  drill: z.string().optional(),
  tour: tourParam,
  // The chat shown in the editor's chat panel. UI state only: nothing on the
  // server binds a chat to a workflow.
  chat: z.string().optional(),
});

// Settings section identifiers — the source of truth for what `/settings/$section`
// accepts. Kept here (not in SettingsNavigation.tsx) because routes.tsx validates
// the route param against this list and would otherwise have to pull in the
// SettingsNavigation icon graph.
export const SETTINGS_SECTION_IDS = [
  "account",
  // AI providers, models, and local & custom models. Was `general`, a name
  // that said nothing; /settings/general redirects here.
  "ai",
  "shortcuts",
  "prompts",
  // Git worktrees for branched chats. Was `workspaces`, which collided with
  // the product's other "workspace" (a cloud workspace); /settings/workspaces
  // redirects here.
  "branches",
  "projects",
  // The person's time zone (the `timezone` setting, which a `timezone: owner`
  // schedule runs in) and when an agent's change to a trigger activation needs
  // their approval card (the automation.approvals setting).
  "automations",
  "browser",
  "appearance",
  // Where a fresh tab opens (where I left off, or always in a project, group
  // or tag) and whether the scope switcher folds ungrouped projects
  // (Settings/NavigationScopeSettings.tsx, project groups).
  "navigation",
  // Chat, transcript and editor display: response streaming, spawn and
  // tool-call display, the workflow viewer, the file browser and the code
  // editor. Split out of Appearance, which keeps theme, scheme and fonts.
  "chat-editor",
  "notifications",
  "privacy",
  // What Reliant knows about you (MemoryService, MEMORY_DESIGN.md §5.5): the
  // facts it remembers, by namespace and scope, the review queue, your
  // memory switch and, for an org's admins, its sharing setting.
  "memory",
  "mcp",
  "about",
  "tokens",
  // (No "connectors": grants for outside AI apps live on each machine, in
  // Settings → Machines. /settings/connectors redirects there — see
  // settingsConnectorRoutes.tsx.)
  // Every preset across workflows (WORKFLOW_UI.md §14.1 decision 7). A
  // workflow's own presets live on its detail page in the Workflows area.
  "presets",
  "git-connections",
  // Every integration connection (ConnectionService): rename, test, make
  // default, revoke, and which automations name it.
  "integrations",
  "developer",
  // Cloud settings sections — in-app control-plane (controlplane.v1) surfaces.
  // Billing also holds Reliant AI's managed keys and spend (`?tab=ai`).
  "billing",
  // Per-member org permissions. Cloud-only: a self-hosted deployment has no
  // organization to grant within, so SettingsNavigation gates the entry on
  // hasControlPlane. Route: /settings/member-permissions.
  "member-permissions",
  // The org's admin policies (control-plane docs/design/org-policies.md §6):
  // members read them, admins and owners edit them. Cloud-only, beside Members.
  "policies",
  // The AI accounts the active org pays for (control-plane
  // docs/design/org-provider-accounts.md §7): its API keys and team
  // workspaces. Members read them, owners and admins manage them. Cloud-only,
  // beside Members.
  "org-ai-accounts",
  // The AI usage the active org pays for (control-plane
  // docs/design/org-provider-accounts.md §5): its keys, seats and credits by
  // member, account and model, with estimated list costs. billing:read
  // holders read it. Cloud-only, beside AI accounts.
  "org-ai-usage",
  // The active org's Reliant Engine apps (control-plane ServiceAccountService,
  // reliant dev-docs/design/reliant-engine.md §4.1) and their app keys: the
  // Engine quickstart's first step. Cloud-only, beside Members, and listed only
  // for an admin or owner of an org holding the `service_accounts` entitlement
  // (hooks/useEngineAppsAccess.ts). Route: /settings/engine-apps.
  "engine-apps",
  // The features the active org's owners and admins turn on themselves
  // (GTM, on a deployment with GTM_ALL_ORGS: GtmService.SetGtmOrgEnabled).
  // Cloud-only, beside Members, and listed only where the deployment offers
  // a switch (Gtm/shared/orgEnablement.ts). Route: /settings/org-features.
  "org-features",
  // The GitHub App installations linked to the active org (control-plane
  // OrganizationService's GitHub App rpcs, docs/design/org-sharing.md §7.1):
  // what lets the org's automations act as the App's bot and its
  // repositories' GitHub Actions sign in to it. Members read the list, owners
  // and admins link and unlink. Cloud-only, beside the personal GitHub
  // connection. Also where the App's setup redirect lands an org install
  // (GitHubOAuthCallback), with `installation_id` and `link_state`.
  "org-github",
  // Machines. Shown in every build: registered machines, and the outside AI
  // apps granted access to each, exist without a control plane too. Was
  // `environments`; /settings/environments redirects here.
  "machines",
] as const;
export type SettingsSection = (typeof SETTINGS_SECTION_IDS)[number];
export const DEFAULT_SETTINGS_SECTION: SettingsSection = "account";

export function isSettingsSection(value: string | undefined): value is SettingsSection {
  return !!value && (SETTINGS_SECTION_IDS as readonly string[]).includes(value);
}

/**
 * Slugs that are not section ids but that a link may still carry, or a person
 * would reasonably type, mapped to the section they mean. /settings/$section
 * redirects them (settingsSectionRoutes.tsx). Keys are lower case.
 */
export const SETTINGS_SECTION_ALIASES: Readonly<Record<string, SettingsSection>> = {
  // The ids sections had before they were named after their labels.
  general: "ai",
  environments: "machines",
  workspaces: "branches",
  // Singulars and near misses.
  machine: "machines",
  worktrees: "branches",
  providers: "ai",
  editor: "chat-editor",
  chat: "chat-editor",
  "web-browser": "browser",
  memories: "memory",
  // The forge host's own Settings sections, before both hosts shared one
  // Settings (U6): its old links and bookmarks land on the same section here.
  profile: "account",
  organization: "member-permissions",
  members: "member-permissions",
  "github-app": "org-github",
};

// Billing sub-navigation. This was `useState` inside BillingSection, with a
// comment arguing the tab "never touches the router" so it composes under the
// settings shell. That was right while nothing needed to link INTO a tab; it is
// now the thing that drops the user's intent. A user who clicked "Set up
// billing" wanted plans, and after a Stripe or OAuth round-trip unaddressable
// state cannot carry that across.
/**
 * Every tab id the URL will ACCEPT. Wider than what the strip renders:
 * `invoices` is a legacy inbound value kept because external links carry
 * `?tab=invoices`, and dropping it from the enum would make the router strip
 * the param and land those users on Overview with no sign anything was lost.
 */
export const BILLING_TAB_IDS = [
  "overview",
  "plans",
  "invoices",
  "usage",
  "ai",
  "limits",
  // Independent app hosting: the org's agreement and budget, its usage per
  // app and environment, and the free static tier. Org-scoped, unlike the
  // machine and AI tabs, which are the signed-in person's.
  "hosting",
] as const;
export type BillingTab = (typeof BILLING_TAB_IDS)[number];

/**
 * The tabs the strip actually renders. An invoice is the settled record of a
 * period's usage — the same question, "what did I spend and when" — so the two
 * were one tab pretending to be two, and reconciling a number meant checking
 * both.
 */
export const VISIBLE_BILLING_TABS = ["overview", "plans", "usage", "hosting", "ai"] as const;
export type VisibleBillingTab = (typeof VISIBLE_BILLING_TABS)[number];

/**
 * The tab strip in the order a shell shows it. The forge console is about
 * hosting apps, so hosting leads there and is where a bare /settings/billing
 * opens; Reliant leads with the person's own overview.
 */
export function billingTabOrder(forgeShell: boolean): readonly VisibleBillingTab[] {
  return forgeShell ? ["hosting", "overview", "plans", "usage", "ai"] : VISIBLE_BILLING_TABS;
}

/** Where an inbound `?tab=` lands now that invoices has been folded in. */
export function resolveBillingTab(tab?: SettingsTab, forgeShell = false): VisibleBillingTab {
  if (tab === "invoices" || tab === "limits") return "usage";
  if ((VISIBLE_BILLING_TABS as readonly string[]).includes(tab ?? "")) return tab as VisibleBillingTab;
  return billingTabOrder(forgeShell)[0];
}

/**
 * Settings → AI providers' tabs, addressable like Billing's so a link (or a
 * refresh) can land on "Models" rather than always on Providers.
 */
export const AI_SETTINGS_TAB_IDS = ["providers", "models", "local"] as const;
export type AISettingsTab = (typeof AI_SETTINGS_TAB_IDS)[number];

export function resolveAISettingsTab(tab?: SettingsTab): AISettingsTab {
  return (AI_SETTINGS_TAB_IDS as readonly string[]).includes(tab ?? "") ? (tab as AISettingsTab) : "providers";
}

/**
 * Settings → Members' tabs (members/MembersPage.tsx), addressable so a link
 * can open one person's permissions (`?tab=permissions&member=<user id>`).
 * The tabs an admin alone sees are accepted from anyone and resolve to
 * Members for someone else.
 */
export const MEMBERS_TAB_IDS = ["members", "permissions", "activity", "automations", "shared"] as const;
export type MembersTab = (typeof MEMBERS_TAB_IDS)[number];

export function resolveMembersTab(tab?: SettingsTab): MembersTab {
  return (MEMBERS_TAB_IDS as readonly string[]).includes(tab ?? "") ? (tab as MembersTab) : "members";
}

/** Every `?tab=` a settings section accepts; each section resolves its own. */
export const SETTINGS_TAB_IDS = [...BILLING_TAB_IDS, ...AI_SETTINGS_TAB_IDS, ...MEMBERS_TAB_IDS] as const;
export type SettingsTab = (typeof SETTINGS_TAB_IDS)[number];

/**
 * Search params for `/settings` and `/settings/$section`.
 *
 * `checkout` is what Stripe hands back. Both `successUrl` and `cancelUrl` used
 * to be `window.location.href`, so a completed purchase and an abandoned one
 * returned to the identical URL and the app could not tell them apart. It is a
 * PRESENTATION signal only — a user can type it, and entitlement stays
 * webhook-driven — which is why the success state it drives confirms the
 * subscription against the server rather than asserting it.
 */
export const settingsSearchSchema = z.object({
  tab: z.enum(SETTINGS_TAB_IDS).optional(),
  checkout: z.enum(["success", "cancelled"]).optional(),
  // Which plan the user was buying, so the return state can check the right one
  // against the server. Named `planId` and NOT `plan` on purpose: `/` and
  // `/onboarding` already carry a `plan` that is a LaunchPlan OBJECT, and
  // tanstack-router types a `to: "."` search updater against the union of every
  // route's params — a string `plan` here makes those updaters fail to compile
  // across the app.
  planId: z.string().optional(),
  // Where the user came from. `onboarding`: billing offers a route back —
  // previously `returnTo` hard-coded /settings/billing and a user who detoured
  // mid-wizard had no way home. `forge`: an environment whose deploy is queued
  // on billing; the way back is its page. `connectors`: the retired
  // /settings/connectors redirect, so Machines can say where Connectors went.
  // Every other value is a surface that sent the user to billing
  // (hooks/useGoToBilling's BillingOrigin); billing offers the way back.
  from: z
    .enum(["onboarding", "forge", "connectors", "machines", "chat", "runs", "inbox", "reliant-ai", "credit", "upgrade", "claim", "status-page"])
    .optional(),
  // The exact URL to return to, captured at the moment the user left. Carries
  // onboarding's `plan` search param — the wizard's ENTIRE state — so the trip
  // through billing (and Stripe, which is a full cold boot) is resumable.
  // Without it the return navigates to a bare /onboarding, deriveStep sees an
  // empty plan, and the user restarts from step one having already answered.
  // Validated at the point of use, not here: it is a URL from the address bar,
  // so it must be same-origin-checked before being navigated to.
  returnTo: z.string().optional(),
  // The pre-path deep link into one machine. /settings/machines redirects
  // it to /settings/machines/$machineId (settingsSectionRoutes.tsx);
  // declared so validation does not strip it before that redirect reads it.
  daemon: z.string().optional(),
  // An org install of the GitHub App, back from GitHub (GitHubOAuthCallback
  // forwards the App's setup redirect here): the installation GitHub named and
  // the signed state StartGitHubAppInstall issued. /settings/org-github links
  // them (LinkGitHubAppInstallation, which trusts neither) and drops both.
  installation_id: z.coerce.string().optional().catch(undefined),
  link_state: z.string().optional().catch(undefined),
  // The person Settings → Members → Permissions shows (a control-plane user
  // id), so a link opens them and a reload keeps them. Unknown: the page
  // falls back to its default.
  member: z.string().optional().catch(undefined),
  // The slug of a /settings/<slug> URL that matched no section. Set only by
  // that redirect; the page explains it and offers to dismiss.
  notFound: z.string().optional(),
  // The org (id) a billing link is for: a queued deploy's "Set up billing",
  // a new org's next step. Billing acts in the ACTIVE org, so a link for
  // another one never switches silently: BillingOrgGate asks first, and
  // nothing that spends renders until the person has chosen.
  org: z.string().optional(),
});

// Search params for `/onboarding`. A strict subset of `indexSearchSchema` —
// these are the fields actually load-bearing for the onboarding flow. Keeping
// them on a dedicated schema means /onboarding can't accidentally inherit
// stray /-route params, and the schema documents what onboarding cares about.
// `/m/new` accepts an optional `worktreeId` so the chat-list group header's
// "new chat in this workspace" action can target a non-main workspace —
// without it, every mobile chat could only ever be created against main.
// ── The chat shell's own search (control-plane docs/design/unified-shell-and-projects.md §9 R1–R3) ──
//
// Only view state a person would expect a refresh or a Back to keep, and
// nothing else: scroll position, drafts and the file and diff tabs stay
// client state. Each value is optional and an unknown one is dropped (never
// a route error), so a link from a newer build opens on an older one.

/** The right panel's tabs (store/workspaceStateStore.ts RightSidebarTab; held equal by hooks/useChatRoute.ts). */
export const CHAT_PANELS = ["files", "changes", "processes", "tasks", "trace", "browser"] as const;
export type ChatPanel = (typeof CHAT_PANELS)[number];

/** How the transcript shows a turn (Chat/thread-views/useChatThreadMode.ts). */
export const CHAT_VIEWS = ["detailed", "simplified"] as const;
export type ChatView = (typeof CHAT_VIEWS)[number];

/**
 * `/c/<chatId>[/t/<threadId>]`:
 *   panel  the right panel, open on this tab (absent: as this workspace last had it)
 *   view   Detailed or Simplified transcript (absent: the person's preference)
 * The open thread is the path's `/t/<threadId>`, not a search value.
 */
export const chatViewSearchSchema = z.object({
  panel: z.enum(CHAT_PANELS).optional().catch(undefined),
  view: z.enum(CHAT_VIEWS).optional().catch(undefined),
});
export type ChatViewSearch = z.infer<typeof chatViewSearchSchema>;

// An id arrives JSON-parsed (a numeric-looking id as a number): read it back as text.
const idParam = z.preprocess((value) => (typeof value === "number" ? String(value) : value), z.string().min(1).optional()).catch(undefined);

/**
 * `/new`: the draft's context, so a refresh keeps it and "new chat in X" is a link.
 *   project  the project it starts in
 *   machine  the machine it runs on (a daemon id)
 *   ws       the workspace (worktree id); absent: the project's main checkout
 *   app      the app it is about (Chat.app_name), when started from one
 */
export const newChatSearchSchema = z.object({
  general: idParam,
  project: idParam,
  machine: idParam,
  ws: idParam,
  // The app the new chat is about (Chat.app_name; store/newChatAppStore.ts):
  // set by a screen that starts a chat from an app, so a refresh keeps the
  // tag. Anything but a string is dropped rather than failing the route.
  app: z.string().optional().catch(undefined),
  // `?with=<id>,<id>`: RETIRED. It named projects attached to the draft one
  // by one, before a chat was started on one project or one group
  // (lib/chatScope.ts). Still parsed, so an old link opens; never applied,
  // and the route drops it from the URL (hooks/useChatRoute.ts).
  with: z
    .union([z.string(), z.number()])
    .transform(String)
    .optional()
    .catch(undefined),
});
export type NewChatSearch = z.infer<typeof newChatSearchSchema>;

/**
 * `/m/new`: the draft's context, as desktop `/new` names it, so a refresh,
 * Back and a shared link keep it.
 *   project     the project it starts in; it wins over the carried `projects`
 *               (the chat list's scope, kept for Back to the list)
 *   machine     the machine it was set up on (a daemon id)
 *   worktreeId  the workspace; absent: the project's main checkout
 */
export const mobileNewChatSearchSchema = z.object({
  general: idParam,
  project: idParam,
  // The project group the chat starts on, picked on this screen. Its own param:
  // `group` is the chat list's scope, which a pick here leaves alone.
  chatGroup: idParam,
  machine: idParam,
  worktreeId: z.string().optional(),
});

/**
 * Search params for the ENTRIES into the forge console — the bare `/forge`
 * and the retired URLs (Console/ForgeResolve.tsx). The console itself is
 * addressed by the forge project in its path (Console/paths.ts); these name
 * a project the old ways, and only redirect:
 *
 * `project` is a Reliant project id — what every forge URL carried before
 * the console had a path of its own, so bookmarks and old links still carry
 * it.
 *
 * `forgeProject` is a FORGE project name (forge.yaml `name`) — the only name
 * the control plane knows, so it is what a link the control plane writes
 * carries: a queued deploy's action URL is
 * `/forge/env/<env>?forgeProject=<name>`. It is the console's own key, so it
 * redirects without a lookup, and opens even when no Reliant project here
 * declares it (an org admin a teammate sent the link to).
 */
const forgeProjectParam = z.string().optional();

export const forgeResolveSearchSchema = z.object({
  project: z.string().optional(),
  forgeProject: forgeProjectParam,
});

/**
 * Every console page's (`/o/<org>/apps/<name>/…`, `/forge/p/<name>/…`):
 * `project`, the Reliant project id of the checkout behind the console, when
 * several of the person's projects declare the app's name
 * (Console/consoleHost.ts consoleCheckout). The console route retains it, so
 * the console's own links carry it on. An id is a string, whatever it looks like.
 */
export const CONSOLE_CHECKOUT_PARAM = "project";
export const forgeConsoleCheckoutSearchSchema = z.object({
  project: z.union([z.string(), z.number().transform(String)]).optional().catch(undefined),
  // Several projects in the shell: the in-page project filter every page across them shares
  // (Console/severalProjects.tsx useOnlyFilter), on every console page.
  only: z.string().optional().catch(undefined),
});

/**
 * The console's environment scope (Console/envScope.ts): an
 * environment name or `all`, on every console page. Absent, the console
 * resolves the remembered scope (default prod) and writes it back.
 */
const envScopeParam = z.string().optional().catch(undefined);

/** Every console page without page state of its own. */
export const forgeConsoleSearchSchema = z.object({
  env: envScopeParam,
});

/**
 * Usage: the scope, and `period` (this month by default), kept so a link
 * from the earlier several-projects Usage page still parses.
 */
export const forgeConsoleUsageSearchSchema = forgeConsoleSearchSchema.extend({
  period: z.enum(["month", "last-month", "30d", "90d"]).optional().catch(undefined),
});

/** Environments: the scope, and `show=previews` (Deployments › Previews, U6e) for the preview environments alone. */
export const forgeConsoleEnvironmentsSearchSchema = forgeConsoleSearchSchema.extend({
  show: z.enum(["previews"]).optional().catch(undefined),
});

/**
 * Releases: the scope, and the list's filters — text, author, status, and
 * whether to show the releases that never ran in the scoped environment.
 */
export const forgeConsoleReleasesSearchSchema = z.object({
  env: envScopeParam,
  q: textParam,
  author: textParam,
  status: z.enum(STATUS_FILTERS).optional().catch(undefined),
  every: z.boolean().optional().catch(undefined),
  /** The deploy whose output is open in the Deploys section (the Overview's banner links here). */
  deploy: textParam,
});

/** Activity: the console scope and every audit filter, validated by the URL model. */
const activitySearchShape = {
  q: z.unknown().optional(),
  actor: z.unknown().optional(),
  actorKind: z.unknown().optional(),
  verb: z.unknown().optional(),
  kind: z.unknown().optional(),
  target: z.unknown().optional(),
  via: z.unknown().optional(),
  period: z.unknown().optional(),
  from: z.unknown().optional(),
  to: z.unknown().optional(),
} satisfies Record<keyof ActivitySearch, z.ZodTypeAny>;
export const forgeConsoleActivitySearchSchema = z.object({
  env: envScopeParam,
  ...activitySearchShape,
}).transform(({ env, ...search }) => ({ env, ...pickActivitySearch(search) }));

export type _ActivitySchemaCoversSearch = AssertNoDrift<Exclude<keyof ActivitySearch, keyof typeof activitySearchShape>>;
export type _ActivitySearchCoversSchema = AssertNoDrift<Exclude<keyof typeof activitySearchShape, keyof ActivitySearch>>;

/**
 * One release: the scope, the tab, the release Changes compares with, and the
 * environment the environment-bound tabs read (`in`, a name).
 */
export const forgeConsoleReleaseSearchSchema = z.object({
  env: envScopeParam,
  tab: z.enum(RELEASE_TABS).optional().catch(undefined),
  base: textParam,
  in: textParam,
});

/**
 * Secrets: the scope, and the secret open in detail. A NAME, never a value —
 * the surface cannot hold a value, so nothing here could leak into a URL, a
 * history entry or a referrer. Linked because a version history is a thing
 * people send each other ("look at what happened to DATABASE_URL").
 */
export const forgeConsoleSecretsSearchSchema = z.object({
  env: envScopeParam,
  secret: z.string().optional().catch(undefined),
});

/**
 * Storage (components/Forge/Storage): the scope, and the browser's view —
 * which bucket, which level (`prefix`), the open object and the listing page
 * (`token`, opaque). Every view is a link someone can send ("look at this
 * upload"). Keys are arbitrary text, so a numeric-looking one ("2026") is
 * read back as the string it was; the bounds (1024-byte keys, the bucket
 * name's pattern) are Storage/storageUrl-model.ts's, which reads a value that
 * does not fit as absent rather than failing the route.
 */
const storageTextParam = z.union([z.string(), z.number().transform(String)]);
export const forgeConsoleStorageSearchSchema = z.object({
  env: envScopeParam,
  bucket: storageTextParam.refine(isBucketName).optional().catch(undefined),
  prefix: storageTextParam.refine(isSendableKey).optional().catch(undefined),
  object: storageTextParam.refine((key) => key.length > 0 && isSendableKey(key)).optional().catch(undefined),
  token: storageTextParam.refine((token) => token.length <= MAX_TOKEN_LENGTH).optional().catch(undefined),
  // Several projects in the shell (U6c): the in-page project filter (Console/severalProjects.tsx).
  only: z.string().optional().catch(undefined),
});

/** Every StorageSearch key has a schema entry and vice versa. */
export type _StorageSchemaCoversSearch = AssertNoDrift<Exclude<keyof StorageSearch, keyof z.output<typeof forgeConsoleStorageSearchSchema>>>;
export type _StorageSearchCoversSchema = AssertNoDrift<Exclude<Exclude<keyof z.output<typeof forgeConsoleStorageSearchSchema>, "env" | "only">, keyof StorageSearch>>;

/**
 * Security › Vulnerabilities (components/Forge/Security): the scope, and the
 * findings filters — a release instead of the scope's current one, a minimum
 * severity, fixable or not, KEV-listed only, exempt ones too. Every filtered
 * view is a link someone can send ("the fixable criticals in prod"). The
 * environment is the console's one scope (`env`), never a second key.
 */
const flagParam = z.union([z.literal("1"), z.literal(1).transform(() => "1" as const)]).optional().catch(undefined);
export const forgeConsoleVulnerabilitiesSearchSchema = z.object({
  env: envScopeParam,
  release: z.union([z.string().min(1).max(256), z.number().transform(String)]).optional().catch(undefined),
  severity: z.enum(MIN_SEVERITIES).optional().catch(undefined),
  fixable: z.enum(["yes", "no"]).optional().catch(undefined),
  kev: flagParam,
  exempt: flagParam,
});

/** Every VulnSearch key has a schema entry and vice versa. */
export type _VulnSchemaCoversSearch = AssertNoDrift<Exclude<keyof VulnSearch, keyof z.output<typeof forgeConsoleVulnerabilitiesSearchSchema>>>;
export type _VulnSearchCoversSchema = AssertNoDrift<Exclude<Exclude<keyof z.output<typeof forgeConsoleVulnerabilitiesSearchSchema>, "env">, keyof VulnSearch>>;

/** Security › SBOMs: the scope, and one release instead of the scope's current ones. */
export const forgeConsoleSbomsSearchSchema = z.object({
  env: envScopeParam,
  release: z.union([z.string().min(1).max(256), z.number().transform(String)]).optional().catch(undefined),
});

/** A git ref or a lane the router may have parsed as a number ("1234"). */
const testsRefParam = (max: number) => z.union([z.string().min(1).max(max), z.number().transform(String)]).optional().catch(undefined);

/**
 * Tests › Overview (and the base of Runs and Coverage): the console scope
 * (`env`, kept for the rest of the console: the Tests pages ignore it), an
 * environment the reader chose for these pages (`environment`; unset reads
 * every run, Tests/testsScope.tsx), and a branch other than the default one.
 */
export const forgeConsoleTestsSearchSchema = z.object({
  env: envScopeParam,
  environment: testsRefParam(128),
  branch: testsRefParam(256),
});

/**
 * Tests › Runs: the scope, and ListTestRuns' filters (Tests/runsModel.ts
 * RunsSearch) — a branch, a commit (or its prefix), a release, a lane, where
 * the run was recorded, its status, and an environment the reader chose
 * (`environment`, never the console's `env` scope). Every filtered list is a
 * link someone can send ("the failed CI runs of main").
 */
export const forgeConsoleTestsRunsSearchSchema = forgeConsoleTestsSearchSchema.extend({
  commit: testsRefParam(64),
  release: testsRefParam(256),
  lane: testsRefParam(64),
  source: z.enum(RUN_SOURCES).optional().catch(undefined),
  status: z.enum(RUN_STATUSES).optional().catch(undefined),
});

/** Every Tests RunsSearch key has a schema entry and vice versa. */
export type _TestsRunsSchemaCoversSearch = AssertNoDrift<Exclude<keyof TestRunsSearch, keyof z.output<typeof forgeConsoleTestsRunsSearchSchema>>>;
export type _TestsRunsSearchCoversSchema = AssertNoDrift<Exclude<Exclude<keyof z.output<typeof forgeConsoleTestsRunsSearchSchema>, "env">, keyof TestRunsSearch>>;

/** Tests › Flaky tests: the scope, and one flake state (Tests/flakyModel.ts FlakySearch). */
export const forgeConsoleTestsFlakySearchSchema = z.object({
  env: envScopeParam,
  state: z.enum(FLAKY_STATE_FILTERS).optional().catch(undefined),
});

export type _TestsFlakySchemaCoversSearch = AssertNoDrift<Exclude<keyof FlakySearch, keyof z.output<typeof forgeConsoleTestsFlakySearchSchema>>>;
export type _TestsFlakySearchCoversSchema = AssertNoDrift<Exclude<Exclude<keyof z.output<typeof forgeConsoleTestsFlakySearchSchema>, "env">, keyof FlakySearch>>;

/**
 * Tests › Cost: the scope, the window (7d, 30d or 90d; unset is 30d) and one
 * gate kind (a run's `--event` mark; unset is every gate) (Tests/costModel.ts
 * CostSearch).
 */
export const forgeConsoleTestsCostSearchSchema = z.object({
  env: envScopeParam,
  window: z.enum(COST_WINDOW_PARAMS).optional().catch(undefined),
  event: z.enum(COST_EVENTS).optional().catch(undefined),
});

export type _TestsCostSchemaCoversSearch = AssertNoDrift<Exclude<keyof CostSearch, keyof z.output<typeof forgeConsoleTestsCostSearchSchema>>>;
export type _TestsCostSearchCoversSchema = AssertNoDrift<Exclude<Exclude<keyof z.output<typeof forgeConsoleTestsCostSearchSchema>, "env">, keyof CostSearch>>;

/**
 * Tests › Coverage: the scope, the path (repo-relative; a file path rides the
 * search because consolePageOf splits only fixed segments), whose report
 * (`commit`), one lane, and the base diff coverage is taken against.
 */
export const forgeConsoleTestsCoverageSearchSchema = forgeConsoleTestsSearchSchema.extend({
  path: z.string().max(4096).optional().catch(undefined),
  commit: testsRefParam(64),
  lane: testsRefParam(64),
  base: testsRefParam(64),
});
/**
 * Data (components/Forge/Data): the scope, and the browser's view — which
 * database, which table, its filters, sort, visible columns, the first row
 * shown (`offset`; a legacy `page` still opens) and the open row. Every
 * view is a link someone can send ("look at this chat"). The token grammar
 * of `f`, `sort` and `row` is Data/dataUrl-model.ts's; here only the shape is
 * checked, and a key that does not fit is dropped rather than failing the
 * route.
 */
const textListParam = z.array(z.union([z.string(), z.number().transform(String)])).optional().catch(undefined);

export const forgeConsoleDataSearchSchema = z.object({
  env: envScopeParam,
  subject: z.string().max(1600).optional().catch(undefined),
  db: textParam,
  table: textParam,
  f: textListParam,
  sort: textListParam,
  cols: textListParam,
  offset: z.number().int().nonnegative().max(MAX_OFFSET).optional().catch(undefined),
  // Legacy: a page number from a link made before `offset`, read as (page-1)*size.
  page: z.number().int().positive().optional().catch(undefined),
  size: z
    .number()
    .int()
    .refine((size) => (DATA_PAGE_SIZES as readonly number[]).includes(size))
    .optional()
    .catch(undefined),
  row: textParam,
});

/** Every DataSearch key has a schema entry and vice versa. */
export type _DataSchemaCoversSearch = AssertNoDrift<Exclude<keyof DataSearch, keyof z.output<typeof forgeConsoleDataSearchSchema>>>;
export type _DataSearchCoversSchema = AssertNoDrift<Exclude<Exclude<keyof z.output<typeof forgeConsoleDataSearchSchema>, "env">, keyof DataSearch>>;

// ── Observability URL state ────────────────────────────────────────────────

/**
 * The Observability area's URL state (components/Forge/Observability/obsSearch.ts),
 * shared by the env page's tab and the project-level area so one link shape
 * opens either. In the URL because "look at these errors in prod" is a link:
 * which view, which window, the query, the trace someone opened, and every
 * ad-hoc choice — filters and group-by — so a narrowed view can be sent to a
 * colleague as it is.
 *
 * `range` is a PRESET, never timestamps, so a link to the last hour means the
 * last hour when it is opened. `severity` is a comma list (`warn,error`). `q`
 * is the Logs query string, or in Traces the root operation to match.
 * `trace`/`span` name the trace in focus. `f` is attribute filter tokens
 * (`service.version:v1.8`), `groupBy` up to three keys.
 *
 * Every key drops itself (`.catch`) rather than failing the route: a link
 * from a newer build, or a hand-edited one, must open a slightly wider view,
 * not an error page.
 */
export const obsSearchShape = {
  view: z.enum(OBS_VIEWS).optional().catch(undefined),
  range: z.enum(RANGE_PRESETS).optional().catch(undefined),
  service: z.string().optional().catch(undefined),
  rpcService: z.string().max(512).optional().catch(undefined),
  rpcId: z.string().max(1024).optional().catch(undefined),
  declared: z.boolean().optional().catch(undefined),
  internal: z.boolean().optional().catch(undefined),
  severity: z.string().optional().catch(undefined),
  q: z.string().optional().catch(undefined),
  trace: z.string().optional().catch(undefined),
  span: z.string().optional().catch(undefined),
  profileType: z.string().optional().catch(undefined),
  live: z.boolean().optional().catch(undefined),
  errors: z.boolean().optional().catch(undefined),
  minDuration: z.string().optional().catch(undefined),
  lat: z.string().regex(/^\d+(\.\d+)?-\d+(\.\d+)?$/).optional().catch(undefined),
  envs: z.array(z.string()).optional().catch(undefined),
  apps: z.array(z.string()).optional().catch(undefined),
  f: z.array(z.string()).optional().catch(undefined),
  groupBy: z.array(z.string()).optional().catch(undefined),
  alerts: z.enum(ALERTS_TABS).optional().catch(undefined),
  rule: z.string().optional().catch(undefined),
  compare: z.string().optional().catch(undefined),
  cmpWindow: z.enum(HEALTH_WINDOWS).optional().catch(undefined),
  issue: z.string().optional().catch(undefined),
  istatus: z.string().optional().catch(undefined),
  platform: z.enum(ISSUE_PLATFORMS).optional().catch(undefined),
  isort: z.enum(ISSUE_SORTS).optional().catch(undefined),
  assignee: z.string().optional().catch(undefined),
  session: z.string().optional().catch(undefined),
  t: z.number().int().nonnegative().optional().catch(undefined),
  user: z.string().optional().catch(undefined),
  rsession: z.string().regex(/^[A-Za-z0-9_-]{1,128}$/).optional().catch(undefined),
  // The client and build filters: exact names and versions, bounded as the server bounds them.
  browser: z.string().max(64).optional().catch(undefined),
  os: z.string().max(64).optional().catch(undefined),
  fe: z.string().max(256).optional().catch(undefined),
  be: z.string().max(256).optional().catch(undefined),
  build: z.string().max(256).optional().catch(undefined),
  cursor: z.array(z.string()).optional().catch(undefined),
  aiBy: z.enum(AI_GROUPINGS).optional().catch(undefined),
  // An annotation queue's id, bounded as the server bounds it.
  queue: z.string().max(64).optional().catch(undefined),
};

/** Every ObsSearch key has a schema entry and vice versa (the launchPlan drift guard, for the same reason). */
export type _ObsShapeCoversSearch = AssertNoDrift<Exclude<keyof ObsSearch, keyof typeof obsSearchShape>>;
export type _ObsSearchCoversShape = AssertNoDrift<Exclude<keyof typeof obsSearchShape, keyof ObsSearch>>;
export type _ObsShapeMatchesSearch = AssertTrue<
  z.output<z.ZodObject<typeof obsSearchShape>> extends ObsSearch ? true : false
>;

/**
 * A console page hosting an Observability view (Console/ObservabilityHost):
 * the panel's keys minus the two the console moved out of the query — the
 * view is the page's path, and the environment filter is the scope (`env`) —
 * and the org's app filter, which a one-app console has no use for.
 */
const { view: _view, envs: _envs, apps: _apps, ...obsConsoleShape } = obsSearchShape;
export const forgeConsoleObsSearchSchema = z.object({
  env: envScopeParam,
  ...obsConsoleShape,
});

/**
 * The Overview (project home with the workloads): the scope, the window, and
 * the services table's filters — text, status (needs attention) and kind.
 */
export const forgeConsoleOverviewSearchSchema = z.object({
  env: envScopeParam,
  range: z.enum(RANGE_PRESETS).optional().catch(undefined),
  q: textParam,
  status: z.enum(OVERVIEW_STATUS_FILTERS).optional().catch(undefined),
  kind: z.enum(OVERVIEW_KIND_FILTERS).optional().catch(undefined),
  /** The app a claim just made the person's (Claim/useClaimFlow.ts, in the forge shell): shown once, then dropped. */
  claimed: textParam,
});

/** Services and one service: the scope, the window, and (on a service) the custom metric charted. */
export const forgeConsoleServicesSearchSchema = z.object({
  env: envScopeParam,
  range: z.enum(RANGE_PRESETS).optional().catch(undefined),
  metric: textParam,
  // Several projects in the shell (U6c): the in-page project filter (Console/severalProjects.tsx).
  only: z.string().optional().catch(undefined),
  // Services' view (U6e): absent is the table, `charts` every workload's charts (Services/ServiceCharts.tsx).
  view: z.literal("charts").optional().catch(undefined),
});

/**
 * One workload: its tab, and the Logs / Traces / Profiles tabs' own keys (the
 * explorers' vocabulary, as on the Observability pages). The environment is
 * in the path; `env` is still carried so the way back keeps the scope.
 */
/**
 * Analytics (U6c): the scope, plus what the open tab carries — a built-in
 * dashboard's window (`range`), or Events & metrics' own (none).
 */
export const forgeConsoleAnalyticsSearchSchema = z.object({
  env: envScopeParam,
  range: z.enum(RANGE_PRESETS).optional().catch(undefined),
});

/**
 * Site insights (Forge/Analytics/SiteInsightsPage.tsx): the scope, the window,
 * the site (`site`, one site's telemetry service.name; absent, every site),
 * and the Speed view's choices (`device`, `pct`, `metric`), which its model
 * reads back with a default for anything it does not know.
 */
export const forgeConsoleSiteInsightsSearchSchema = z.object({
  env: envScopeParam,
  range: z.enum(RANGE_PRESETS).optional().catch(undefined),
  site: textParam,
  device: textParam,
  pct: textParam,
  metric: textParam,
  only: z.string().optional().catch(undefined),
});

export const forgeConsoleWorkloadSearchSchema = z.object({
  env: envScopeParam,
  tab: z.enum(WORKLOAD_TABS).optional().catch(undefined),
  ...obsConsoleShape,
});

/**
 * Observability › Dashboards: which view (the Overview hub, or `all`: the
 * grouped list), the list's search box and its filters (dashGroup; source:
 * release or workspace; owner: forge, repo or a person). The scope (`env`)
 * narrows the index server-side; these narrow it in place.
 */
export const forgeConsoleDashboardsSearchSchema = z.object({
  env: envScopeParam,
  // Retired: the page's Overview tab is gone (health is the project
  // Overview's). Still parsed so an old `?view=all` link stays valid; ignored.
  view: z.enum(["all"]).optional().catch(undefined),
  q: z.string().optional().catch(undefined),
  // The dashboard group. Never `group`: that is the shell's project group
  // (PROJECTS_CARRIED), validated by the console layout, and parsing it here
  // as a dashboard group dropped every project group's id from the URL, so
  // Dashboards left the group. An old `?group=<dashboard group>` link is read
  // by the page (DashboardsPages.tsx useListSearch).
  dashGroup: z.enum(DASHBOARD_GROUPS).optional().catch(undefined),
  source: z.enum(["builtin", "repo", "custom", "release", "workspace"]).optional().catch(undefined),
  owner: z.string().optional().catch(undefined),
  // Several projects in the shell (U6c): which apps' dashboards the org-wide list shows.
  apps: z.array(z.string()).optional().catch(undefined),
});

/**
 * Observability › Runbooks (Observability/Runbooks/runbookModel.ts
 * RunbooksSearch): the index's text, kind and trust filters, or one binding
 * (`alert`, `service`, `issue`) whose pages it lists. An alert's runbook_url
 * is `…/observability/runbooks?alert=<rule id>&env=<env>`; `env` is the scope.
 */
export const forgeConsoleRunbooksSearchSchema = z.object({
  env: envScopeParam,
  q: z.string().optional().catch(undefined),
  kind: z.enum(RUNBOOK_KINDS).optional().catch(undefined),
  trust: z.enum(RUNBOOK_TRUSTS).optional().catch(undefined),
  alert: z.string().optional().catch(undefined),
  service: z.string().optional().catch(undefined),
  issue: z.string().optional().catch(undefined),
});

export type _RunbooksSchemaCoversSearch = AssertNoDrift<Exclude<keyof RunbooksSearch, keyof z.output<typeof forgeConsoleRunbooksSearchSchema>>>;
export type _RunbooksSearchCoversSchema = AssertNoDrift<Exclude<Exclude<keyof z.output<typeof forgeConsoleRunbooksSearchSchema>, "env">, keyof RunbooksSearch>>;

/** One runbook page: an earlier revision to read (`rev`). */
export const forgeConsoleRunbookSearchSchema = z.object({
  env: envScopeParam,
  rev: z.string().optional().catch(undefined),
});

/**
 * Observability › Uptime & Status page (Observability/StatusPage): the
 * incident open in its detail (`incident`, an id), or the maintenance window
 * (`maintenance`, an id), and whether the incidents list includes resolved
 * ones (`resolved`). `env` is the scope: a status page
 * is one environment's.
 */
export const forgeConsoleStatusPageSearchSchema = z.object({
  env: envScopeParam,
  incident: z.string().optional().catch(undefined),
  maintenance: z.string().optional().catch(undefined),
  resolved: z.boolean().optional().catch(undefined),
});

/**
 * Admin actions (Actions/AdminActionsPages.tsx): the Actions tab (no `view`)
 * or the environment's runs (`view=runs`), narrowed to one status (`status`).
 * One action's page reads `status` for its runs too.
 */
export const forgeConsoleAdminActionsSearchSchema = z.object({
  env: envScopeParam,
  view: z.enum(["runs"]).optional().catch(undefined),
  status: z.enum(ADMIN_RUN_STATUSES).optional().catch(undefined),
});

/**
 * One dashboard: everything Share puts in the link — the time window, the
 * service variable, the comparison, the auto-refresh, full screen — plus an
 * older version (workspace) or the release it shipped in (release). The
 * environment is the console scope (`env`).
 */
export const forgeConsoleDashboardSearchSchema = z.object({
  env: envScopeParam,
  range: z.enum(RANGE_PRESETS).optional().catch(undefined),
  service: z.string().optional().catch(undefined),
  compare: z.enum(COMPARE_MODES).optional().catch(undefined),
  refresh: z.enum(REFRESH_INTERVALS).optional().catch(undefined),
  rpcService: z.string().optional().catch(undefined),
  rpcMethod: z.string().optional().catch(undefined),
  rpcProcedure: z.string().optional().catch(undefined),
  variables: z.record(z.string(), z.string()).optional().catch(undefined),
  breakdown: z.string().optional().catch(undefined),
  hiddenSections: z.array(z.string()).optional().catch(undefined),
  hiddenPanels: z.array(z.string()).optional().catch(undefined),
  releases: z.boolean().optional().catch(undefined),
  alerts: z.boolean().optional().catch(undefined),
  tv: z.boolean().optional().catch(undefined),
  version: z.number().int().positive().optional().catch(undefined),
  release: z.string().optional().catch(undefined),
  // An org-scoped dashboard's project/env picker ("<project>/<env>" names):
  // undeclared, zod would strip it and every routed view would read all envs.
  orgEnvs: z.array(z.string()).optional().catch(undefined),
});

/**
 * The retired URLs' view: a current view, the retired `workloads` (the
 * workloads are the Overview's now, with a page per workload) and the
 * workload it had open, or the retired `usage` (the app's Settings › Billing)
 * — read only so the redirect lands on the right page.
 */
const legacyObsShape = {
  ...obsSearchShape,
  view: z.enum([...OBS_VIEWS, "workloads", "usage"]).optional().catch(undefined),
  workload: z.string().optional().catch(undefined),
};

/**
 * The org-wide /forge/observability[/:view]: the panel's keys, where `envs`
 * (`app/env` names) and `apps` are the filters. `project` and `forgeProject`
 * (a link to ONE app, redirected to its console) and a bare `view` /
 * `workload` (the retired URLs) are read only so those redirects land right
 * (ForgeEntryRoutes).
 */
export const forgeOrgObsSearchSchema = z.object({
  project: z.string().optional(),
  forgeProject: forgeProjectParam,
  ...legacyObsShape,
});

/**
 * The ML tab's pages (/forge/ml/$view, Forge/Ml). `app` narrows Runs, Models
 * and Inference to one app (their requests' `project`). Not `project`: on an
 * org page that key names an app to open (OrgConsoleLayout renders bare and
 * the legacy forward leaves it to the resolver), and this is a filter.
 */
export const forgeOrgMlSearchSchema = z.object({
  app: z.string().optional().catch(undefined),
  /** The open tab of a detail page (a run's "metrics", a node's "devices"). */
  tab: z.string().optional().catch(undefined),
  /** Scopes a run's tabs to one attempt of the phase in the path. */
  attempt: z.coerce.number().int().positive().optional().catch(undefined),
  rank: z.coerce.number().int().nonnegative().optional().catch(undefined),
  /** Comma-separated ids to compare (runs, revisions, eval rows). */
  compare: z.string().optional().catch(undefined),
  /** The selected row whose side panel is open (a finding, a trace, a profile, a sample). */
  sel: z.string().optional().catch(undefined),
  /** A training chart's x axis: step, tokens or time. */
  axis: z.enum(['step', 'tokens', 'time']).optional().catch(undefined),
  suite: z.string().optional().catch(undefined),
  baseline: z.string().optional().catch(undefined),
  task: z.string().optional().catch(undefined),
  /** List grouping and filters: "category", "experiment", a state, a search. */
  group: z.string().optional().catch(undefined),
  filter: z.string().optional().catch(undefined),
  q: z.string().optional().catch(undefined),
  /** The Training list's orchestrator filter: "TrainJob", "JobSet", "RayJob", "RayCluster". */
  orchestrator: z.string().optional().catch(undefined),
});

/**
 * Which tab of one environment's page is open. In the URL because people link
 * each other to an answer ("look at prod's releases"), and a refresh should
 * not throw you back to the default.
 *
 * ABSENT means the environment's default tab — `overview` for a deployed env,
 * `running` for a local one — so a bare link to an environment opens whatever
 * that environment leads with.
 *
 * `live`, `preview`, `changes`, `checks` and `observability` are retired tab
 * names, still accepted so old links land on the default tab rather than
 * failing to parse.
 */
const envPageTab = z
  .enum([
    "overview",
    "identity",
    "running",
    "releases",
    "activity",
    "secrets",
    "domains",
    "changes",
    "checks",
    "live",
    "preview",
    "observability",
  ])
  .optional();

/**
 * /forge/p/$project/environments/$env — one environment, as a configured
 * object. The environment is a PATH segment: it is the page's subject, so the
 * top-bar scope (`env`, kept so links out carry it) does not apply to it.
 * `secret` selects one secret's detail in the Secrets tab (see
 * forgeConsoleSecretsSearchSchema).
 */
const identitySubjectParam = z.string().min(1).max(200).refine((v) => v.trim() === v && ![...v].some((c) => c.charCodeAt(0) < 32 || c.charCodeAt(0) === 127)).optional().catch(undefined);
export const forgeConsoleEnvSearchSchema = z.object({
  env: envScopeParam,
  secret: z.string().optional(),
  tab: envPageTab,
  user: identitySubjectParam.refine((v) => v === undefined || v.length <= 128).catch(undefined),
  q: identitySubjectParam,
  // The org (id) the link was written for: the control plane's queued-deploy
  // action URL names it. The page asks before acting in it when it is not
  // the active org (OrgSwitchGate), and never switches silently.
  org: z.string().optional(),
});

/**
 * /forge/p/$project/users — who can sign in to the scoped environment. `user`
 * (an identity subject) opens one person and `q` searches by email, exactly
 * as the environment page's Identity tab reads them, so a link written for
 * either opens the same person.
 */
export const forgeConsoleUsersSearchSchema = z.object({
  env: envScopeParam,
  user: identitySubjectParam.refine((v) => v === undefined || v.length <= 128).catch(undefined),
  q: identitySubjectParam,
});

/**
 * Experiments (components/Forge/Experiments): the scope, and on one change
 * the "Who gets it?" answer it opens on (a new change, from its form).
 */
export const forgeConsoleExperimentsSearchSchema = z.object({
  env: envScopeParam,
  who: z.enum(["off", "everyone", "some", "compare"]).optional().catch(undefined),
});

/** The retired /forge/env/$env: read only to redirect (Console/paths.ts legacyEnvTarget). */
export const forgeLegacyEnvSearchSchema = z.object({
  project: z.string().optional(),
  forgeProject: forgeProjectParam,
  secret: z.string().optional(),
  tab: z.string().optional(),
  // The org the control plane's action URL names (`?forgeProject=…&org=…`):
  // carried to the environment page, which asks before switching to it.
  org: z.string().optional(),
  ...legacyObsShape,
});

/**
 * The retired per-command routes (/forge/topology, /forge/environments,
 * /forge/status, /forge/secrets). They only redirect now, and keep their old
 * params so a bookmark lands on the same project — and, when it named one,
 * the same environment and secret.
 */
export const forgeLegacySearchSchema = z.object({
  project: z.string().optional(),
  forgeProject: forgeProjectParam,
  env: z.string().optional(),
  secret: z.string().optional(),
});

// ── /workflows ──────────────────────────────────────────────────────────────

/**
 * Every page of the Workflows area carries `project`, for the same reason the
 * forge screens do: the area renders outside ModernApp, which is the only
 * thing that resolves `currentProject` on a page load, so a hard refresh must
 * be able to read the project from the URL (WorkflowsShell resolves it).
 * Absent means "resolve it the normal way", not "no project".
 *
 * `allProjects` is the area's ONE scope: the header's project menu sets it,
 * every tab honours it (the Workflows list, a workflow's Triggers and Recent
 * runs, Runs), and it rides along between tabs with `project`. Absent means
 * the current project — or every project, when there is none.
 *
 * `tour` is here because the onboarding tour's hub step spotlights the
 * Workflows list, and strict search validation would otherwise strip it.
 */
export const workflowsAreaSearchSchema = z.object({
  project: z.string().optional().catch(undefined),
  allProjects: z.boolean().optional().catch(undefined),
  tour: tourParam,
});
export type WorkflowsAreaSearch = Partial<z.output<typeof workflowsAreaSearchSchema>>;

// ── /workflows/library (the Workflows tab) ──────────────────────────────────

/**
 * The Workflows list's filter chips. Absent means All. "on" is what runs by
 * itself (what the Automations tab used to list); "needs-you" is what the
 * Inbox would raise about it; the rest narrow by where the definition lives.
 */
export const WORKFLOWS_SHOW_KEYS = ["on", "needs-you", "yours", "builtin", "failed"] as const;
export type WorkflowsShowKey = (typeof WORKFLOWS_SHOW_KEYS)[number];

/**
 * The list's sort. Absent means by name: a list that reorders itself when
 * the last-run data arrives would move rows under the pointer.
 */
export const LIBRARY_SORT_KEYS = ["name", "recent"] as const;
export type LibrarySortKey = (typeof LIBRARY_SORT_KEYS)[number];

/**
 * /workflows/library (§2.2). The search, filter and sort live in the URL like
 * the Runs filters, so a narrowed list is a link and Back restores it. An
 * unknown value is dropped rather than failing the route.
 */
export const librarySearchSchema = workflowsAreaSearchSchema.extend({
  q: z.string().optional().catch(undefined),
  show: z.enum(WORKFLOWS_SHOW_KEYS).optional().catch(undefined),
  sort: z.enum(LIBRARY_SORT_KEYS).optional().catch(undefined),
});
/** Every key optional: absent is the default, which is what links omit. */
export type LibrarySearch = Partial<z.output<typeof librarySearchSchema>>;

// ── /workflows/runs ─────────────────────────────────────────────────────────

/**
 * The Runs list's state filter, in the words a user picks (§5.2), not the
 * wire enum. One chip can cover several display states ("Live" is queued,
 * running, paused and waiting for a machine); run-queries maps them.
 */
export const RUN_STATE_FILTER_KEYS = ["needs_you", "live", "failed", "completed", "cancelled"] as const;
export type RunStateFilterKey = (typeof RUN_STATE_FILTER_KEYS)[number];

/**
 * Launch kinds the "Started by" filter offers — every kind a run can carry,
 * attended and unattended (runStatus.ts LaunchKind). The server matches any
 * string. With no kind picked it leaves builder.test out: a test run from the
 * workflow builder is scratch work, listed only under "Tests".
 */
export const RUN_KIND_FILTER_KEYS = [
  "chat.start",
  "manual.run",
  "schedule",
  "webhook",
  "integration",
  "workflow_event",
  "agent.start_run",
  "cli.run",
  "builder.test",
] as const;

export const RUN_RANGE_KEYS = ["24h", "7d", "30d", "all"] as const;
export type RunRangeKey = (typeof RUN_RANGE_KEYS)[number];

/**
 * A list param that keeps only the values `keep` accepts. A shared link from a
 * newer build, or a hand-edited URL, must narrow the list rather than take the
 * page down, so unknown entries are dropped instead of failing validation.
 *
 * Built from catch + transform rather than preprocess on purpose: preprocess
 * types the INPUT as `unknown`, which makes tanstack-router demand a `search`
 * object on every link to the Runs tab.
 */
function listParam<T extends string>(keep: (value: string) => value is T) {
  return z
    .array(z.string())
    .optional()
    .catch(undefined)
    .transform((values): T[] | undefined => {
      const kept = values?.filter(keep) ?? [];
      return kept.length > 0 ? kept : undefined;
    });
}

const isStateFilter = (value: string): value is RunStateFilterKey =>
  (RUN_STATE_FILTER_KEYS as readonly string[]).includes(value);
const isNonEmpty = (value: string): value is string => value !== "";

/**
 * /workflows/runs. Every filter lives in the URL so a filtered list can be shared and
 * the back button restores it (§5.2). Absent means the default: the current
 * project, every kind and state, the last 24 hours, repeats grouped.
 */
export const runsSearchSchema = z.object({
  state: listParam(isStateFilter),
  kind: listParam(isNonEmpty),
  workflow: listParam(isNonEmpty),
  trigger: z.string().optional().catch(undefined),
  range: z.enum(RUN_RANGE_KEYS).optional().catch(undefined),
  q: z.string().optional().catch(undefined),
  /** The area's scope (workflowsAreaSearchSchema): every project, not the current one. */
  allProjects: z.boolean().optional().catch(undefined),
  /** False turns off grouping of repeated automation runs (on by default). */
  group: z.boolean().optional().catch(undefined),
  /**
   * Only the runs an agent started from this chat (decision 4: they are not in
   * the sidebar; the parent chat's header links here). Spans every project
   * and every time: a chat's children are few, and a child in another project
   * or older than the default window is still that chat's child.
   */
  parent: z.string().min(1).optional().catch(undefined),
  /** The area's project param (workflowsAreaSearchSchema); not a filter. */
  project: z.string().optional().catch(undefined),
});
/** Every key optional: absent is the default, which is what links omit. */
export type RunsSearch = Partial<z.output<typeof runsSearchSchema>>;

export const onboardingSearchSchema = z.object({
  plan: launchPlanSchema.optional(),
  "reset-onboarding": z.boolean().optional(),
  // OAuth return-path params. The control-plane OAuth handler redirects back
  // to whatever returnTo it was given (see ProjectChoiceStep.tsx), so a
  // GitHub OAuth started from /onboarding lands back here with these set.
  github_connected: z.boolean().optional(),
  // An App install/setup return can land here too, when the install was
  // started from onboarding.
  github_installed: z.boolean().optional(),
  github_error: z.string().optional(),
  github_error_msg: z.string().optional(),
  devForceShow: z.boolean().optional(),
  "onboarding-credits": z.string().optional(),
  // Where the user was going when OnboardingGate sent them here (a same-origin
  // path; leaveOnboarding re-checks it). Finishing lands there instead of `/`.
  returnTo: z.string().optional().catch(undefined),
});