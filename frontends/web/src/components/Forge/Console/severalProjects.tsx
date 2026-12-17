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
 */

import { useEffect, useMemo } from "react";
import { useNavigate, useSearch } from "@tanstack/react-router";

import { cn } from "@/lib/utils";

import { ProjectMark } from "../../Layout/ProjectMark";
import { deployedAppOf, sectionsAppOf, useShellSeveral } from "../../Layout/sidebar/shellProject";
import { hasAggregatePage } from "./aggregate/registry";
import { carriedObsSearch, orgPath, withSearch, type ConsolePage, type ObsNavView } from "./paths";

export type SeveralMode = "blended" | "self" | "sections" | "one";

/** How `page` shows several projects (the module comment). */
export function severalModeOf(page: ConsolePage): SeveralMode {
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

/** The projects the shell shows, when it shows several, each with its app; null in one-project mode. */
export function useSeveralApps(): { mode: "many" | "all"; apps: SeveralApp[] } | null {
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

/** The in-page project filter: All, then one chip per project. */
export function ProjectFilter({ apps, only, onChange }: { apps: readonly SeveralApp[]; only: string | undefined; onChange: (app: string | undefined) => void }) {
  const chip = (active: boolean) =>
    cn(
      "inline-flex h-8 items-center gap-1.5 rounded-full border px-3 text-ui transition-colors",
      active ? "border-primary bg-primary/10 text-ink" : "border-border text-ink-muted hover:bg-ink/5 hover:text-ink"
    );
  return (
    <div role="group" aria-label="Filter by project" className="flex flex-wrap items-center gap-2" data-testid="project-filter">
      <button type="button" className={chip(!only)} aria-pressed={!only} onClick={() => onChange(undefined)}>
        All projects
      </button>
      {apps.map((candidate) => (
        <button
          key={candidate.key}
          type="button"
          className={chip(only === candidate.app)}
          aria-pressed={only === candidate.app}
          onClick={() => onChange(only === candidate.app ? undefined : candidate.app)}
          data-testid={`project-filter-${candidate.app}`}
        >
          <ProjectMark name={candidate.name} id={candidate.key} />
          {candidate.name}
        </button>
      ))}
    </div>
  );
}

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
