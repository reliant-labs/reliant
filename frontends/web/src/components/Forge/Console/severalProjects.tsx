// Copyright (c) 2026 Reliant Labs

/**
 * A console page across SEVERAL PROJECTS (U6c): when the shell shows several
 * projects (or all of them), Services and Storage list every project's rows
 * in one table with a Project column, narrowed by an in-page project filter
 * kept in the URL (`?only=<app>`), so Back, refresh and a shared link keep it.
 *
 * No page asks the reader to pick one project instead (owner, 2026-11-25),
 * and every page shows every app in scope AT ONCE, blended: items from every
 * app in one list, each tagged with its app, under one environment and one
 * window (owner, 2026-12-14; dev-docs/design/group-console.md). A page shows
 * several in one of four ways (severalModeOf):
 *
 *   blended   a blended page registered for the kind (aggregate/registry.ts,
 *             built on blend/): ConsoleLayout renders it in place of the
 *             route's page.
 *   self      the page blends itself: Services and Storage (an app column),
 *             Dashboards (the org-wide list narrowed to the shell's apps),
 *             and Observability's Overview and views, which hand over to the
 *             org console's page (ToOrgObservability), where the shell's nav
 *             sends them too: one read over every project in scope, narrowed
 *             by the panel's own app filter.
 *   sections  the fallback for a page with no blended version yet: the page
 *             itself once per project (severalProjectSections.tsx), under
 *             one title and this filter.
 *   one       a page about one object of one project (a release, a workload,
 *             a dashboard…): that object, as in one-project mode.
 *
 * A scope that shows ONE app is that app's console (U3; the design doc's
 * "`?only=` narrows to one app", applied to every scope of one): a group or
 * a lens with one deployed app, a scope of one project, or `?only=<app>`
 * (oneAppOf). Every page then answers "one" and ConsoleLayout opens that
 * app's own page in its console context: no app tags, no per-app tables, no
 * filter. Tests never collapse based on deployment status alone: CI results
 * need no deploy. The breadcrumb keeps the group, and ShowAllApps clears `?only=`.
 */

import { useEffect, useMemo } from "react";
import { useLocation, useNavigate, useSearch } from "@tanstack/react-router";

import Tooltip, { type TooltipTriggerProps } from "@/components/forge-ui/tooltip";
import { cn } from "@/lib/utils";

import { ProjectMark } from "../../Layout/ProjectMark";
import { deployedAppOf, sectionsAppOf, useShellSeveral } from "../../Layout/sidebar/shellProject";
import { hasAggregatePage } from "./aggregate/registry";
import { carriedObsSearch, consolePageOf, isTestsPage, orgPath, withSearch, type ConsolePage, type ObsNavView } from "./paths";

export type SeveralMode = "blended" | "self" | "sections" | "one";

/**
 * How `page` shows several projects (the module comment). Given the scope
 * (useSeveralScope), a scope that shows one app answers "one" on every page.
 */
export function severalModeOf(page: ConsolePage, scope?: Pick<SeveralScope, "one"> | null): SeveralMode {
  if (scope?.one) return "one";
  // A registered blended page wins over the page's own way.
  if (hasAggregatePage(page)) return "blended";
  switch (page.kind) {
    case "services":
    case "storage":
      return "self";
    case "obs-overview":
    case "obs-view":
      return "self";
    case "workload":
    case "service":
    case "release":
    case "environment":
    case "dashboard":
    case "experiment":
    case "vulnerability":
    case "tests-run":
    case "tests-flaky-test":
    case "runbook":
    case "admin-action":
      return "one";
    default:
      return "sections";
  }
}

export interface SeveralApp {
  key: string;
  /** The project's name. */
  name: string;
  /** Its forge app: the console segment every read takes. */
  app: string;
  /** Whether that app is deployed (a live app of the project's own); unknown when absent. */
  deployed?: boolean;
  /** Where the project is checked out, when it is: what tells two projects of one name apart. */
  path?: string;
}

/** The scope of several projects (useSeveralScope). */
export interface SeveralScope {
  mode: "many" | "all";
  /** Every project in scope, each with its app. */
  apps: SeveralApp[];
  /** The one app the scope shows, when it shows one (oneAppOf); null when it shows several. */
  one: SeveralApp | null;
  /** The app `?only=` names, when it names one in scope. */
  only: string | undefined;
}

/**
 * The one app a scope of several shows, or null when it shows several: the
 * app `only` names; else the only project in scope; else the only DEPLOYED
 * one, as long as the others are known to have nothing deployed (a group
 * whose only live app is control-plane is control-plane's console).
 */
export function oneAppOf(apps: readonly SeveralApp[], only?: string, page?: ConsolePage): SeveralApp | null {
  const named = only ? apps.find((candidate) => candidate.app === only) : undefined;
  if (named) return named;
  if (apps.length === 1) return apps[0];
  // CI records tests before a deploy: deployment status cannot narrow these pages.
  if (page && isTestsPage(page)) return null;
  const deployed = apps.filter((candidate) => candidate.deployed !== false);
  return deployed.length === 1 ? deployed[0] : null;
}

/**
 * The projects the shell shows, when it shows several, each with its app;
 * null in one-project mode. The scope as it is: outside the console (the
 * org's Observability, the Projects page's Home) a group of one deployed app
 * is still the group. A console page reads useSeveralApps.
 */
export function useShellSeveralApps(): { mode: "many" | "all"; apps: SeveralApp[] } | null {
  const { mode, rows } = useShellSeveral();
  const apps = useMemo(
    () =>
      rows.flatMap((row) => {
        const app = sectionsAppOf(row);
        return app ? [{ key: row.key, name: row.name, app, deployed: deployedAppOf(row) !== null, ...(row.project.path ? { path: row.project.path } : {}) }] : [];
      }),
    [rows]
  );
  return useMemo(() => (mode ? { mode, apps } : null), [mode, apps]);
}

/**
 * The projects the shell shows, when it shows several, and the one app they
 * resolve to (oneAppOf) when they show one; null in one-project mode. The
 * console's frame reads it; a page reads useSeveralApps.
 */
export function useSeveralScope(): SeveralScope | null {
  const shell = useShellSeveralApps();
  const { pathname } = useLocation();
  const search = useSearch({ strict: false }) as { only?: unknown };
  const named = typeof search.only === "string" ? search.only : undefined;
  return useMemo(() => {
    if (!shell) return null;
    const only = shell.apps.some((candidate) => candidate.app === named) ? named : undefined;
    return { ...shell, one: oneAppOf(shell.apps, only, consolePageOf(pathname)?.page), only };
  }, [shell, named, pathname]);
}

/**
 * The projects a console page shows across, each with its app: null in
 * one-project mode, and when the scope shows one app (oneAppOf), whose own
 * page the console then opens (the module comment).
 */
export function useSeveralApps(): { mode: "many" | "all"; apps: SeveralApp[] } | null {
  const scope = useSeveralScope();
  return useMemo(() => (scope && !scope.one ? { mode: scope.mode, apps: scope.apps } : null), [scope]);
}

/** The `only` filter: the apps it keeps (all of them when it names none it knows). */
export function useOnlyFilter(apps: readonly SeveralApp[]): { only: string | undefined; shown: SeveralApp[]; setOnly: (app: string | undefined) => void } {
  const search = useSearch({ strict: false }) as { only?: string };
  const navigate = useNavigate();
  const only = apps.some((candidate) => candidate.app === search.only) ? search.only : undefined;
  const shown = useMemo(() => (only ? apps.filter((candidate) => candidate.app === only) : [...apps]), [apps, only]);
  const setOnly = (app: string | undefined) =>
    void navigate({ to: ".", search: (prev: Record<string, unknown>) => ({ ...prev, only: app }), replace: true } as never);
  return { only, shown, setOnly };
}

/**
 * The in-page app filter: All apps, then one pill per app. The selected pill
 * is an ink wash, not a blue tint: blue stays on the action (web-styling). An
 * app with nothing deployed is a muted pill that says so in its tooltip.
 */
export function ProjectFilter({ apps, only, onChange }: { apps: readonly SeveralApp[]; only: string | undefined; onChange: (app: string | undefined) => void }) {
  const chip = (active: boolean, muted = false) =>
    cn(
      "inline-flex h-8 items-center gap-1.5 rounded-full border px-3 text-ui transition-colors",
      active
        ? "border-ink/25 bg-ink/5 font-medium text-ink"
        : cn("border-border hover:bg-ink/5 hover:text-ink", muted ? "text-ink-subtle" : "text-ink-muted")
    );
  return (
    <div role="group" aria-label="Filter by app" className="flex flex-wrap items-center gap-2" data-testid="project-filter">
      <button type="button" className={chip(!only)} aria-pressed={!only} onClick={() => onChange(undefined)} data-testid="project-filter-all">
        All apps
      </button>
      {apps.map((candidate) => {
        const active = only === candidate.app;
        const undeployed = candidate.deployed === false;
        const pill = (props?: TooltipTriggerProps) => (
          <button
            {...props}
            key={candidate.key}
            type="button"
            className={chip(active, undeployed)}
            aria-pressed={active}
            onClick={() => onChange(active ? undefined : candidate.app)}
            data-testid={`project-filter-${candidate.app}`}
            data-deployed={undeployed ? "false" : undefined}
          >
            <ProjectMark name={candidate.name} id={candidate.key} className={cn(undeployed && "opacity-60")} />
            {candidate.name}
          </button>
        );
        return undeployed ? (
          <Tooltip key={candidate.key} content="Not deployed">
            {pill}
          </Tooltip>
        ) : (
          pill()
        );
      })}
    </div>
  );
}

/**
 * The way back from `?only=` (U3): a scope narrowed to one app is that app's
 * own page (the module comment), so the filter is gone; this clears it.
 * Nothing when `?only=` did not narrow the scope.
 */
export function ShowAllApps({ scope }: { scope: SeveralScope | null }) {
  const { setOnly } = useOnlyFilter(scope?.apps ?? NO_APPS);
  if (!scope?.only || scope.apps.length < 2) return null;
  return (
    <button
      type="button"
      onClick={() => setOnly(undefined)}
      className="inline-flex h-8 items-center rounded-md px-2 text-ui text-ink-muted transition-colors hover:bg-ink/5 hover:text-ink"
      data-testid="show-all-apps"
    >
      Show all<span className="max-sm:sr-only">&nbsp;{scope.apps.length} apps</span>
    </button>
  );
}

const NO_APPS: readonly SeveralApp[] = [];

/**
 * Observability across several projects is the org console's page (the
 * shell's nav links there: Layout/sidebar/navConfig/items.tsx), which reads
 * every project in scope at once and narrows them with its app filter. An app
 * console URL of a view (a bookmark, a link, a switch to several on the page)
 * lands there too, with the view's window and filters.
 */
export function ToOrgObservability({ view }: { view?: ObsNavView }) {
  const search = useSearch({ strict: false }) as Record<string, unknown>;
  const navigate = useNavigate();
  // The page's environment rides along: the org page narrows to it across the group's apps.
  const target = withSearch(view ? orgPath({ kind: "obs-view", view }) : orgPath({ kind: "observability" }), {
    ...carriedObsSearch(search),
    env: typeof search.env === "string" ? search.env : undefined,
    // The in-page app filter (`?only=`) is the org page's app filter.
    apps: typeof search.only === "string" && search.only ? [search.only] : undefined,
  });
  useEffect(() => {
    void navigate({ href: target, replace: true });
  }, [navigate, target]);
  return null;
}
