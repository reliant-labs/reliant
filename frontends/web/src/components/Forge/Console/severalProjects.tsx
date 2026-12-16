// Copyright (c) 2026 Reliant Labs

/**
 * The apps the shell shows while it shows SEVERAL PROJECTS (a group `?group=`,
 * a tag, a chosen several `?projects=a,b`, every project `?projects=all`),
 * each with its forge app. The console shows them as ONE app over their union
 * (consoleAppSet.tsx, hooks/appSet.tsx; owner, 2026-12-16,
 * dev-docs/design/group-console.md): every page is the one-app page.
 *
 * A project brings its app only when that app is really its own in THIS org
 * (shellProject.ts setAppOf: deployed from its code or owned by it; never a
 * same-named app of another repository, never a name alone). The catalog's
 * links are its org's, so a catalog of another org than the console's (one
 * read before an org switch settled) brings none: a shared project's app is
 * admitted only when it is source-linked (or owned) in THIS org. The rest are
 * `skipped`, which the console names (AppSetNotices).
 */

import { useMemo } from "react";

import { useOrgScope } from "@/lib/orgScope";
import type { ProjectCatalogRow } from "@/services/projects/catalog";

import { setAppOf, useShellSeveral } from "../../Layout/sidebar/shellProject";
import { useSelectorCatalog } from "../../Projects/ProjectSelector";

export interface SeveralApp {
  key: string;
  /** The project's name. */
  name: string;
  /** Its forge app: the console segment every read takes. */
  app: string;
  /** Whether that app is deployed (a live app of the project's own); unknown when absent. */
  deployed?: boolean;
  /** When the app was last deployed (the catalog's, ListProjectsWithApps): what orders the set's cap. */
  lastDeployedAt?: string;
  /** Where the project is checked out, when it is: what tells two projects of one name apart. */
  path?: string;
}

export interface SeveralApps {
  mode: "many" | "all";
  /** The projects' apps, admitted (module comment), in the shell's order. */
  apps: SeveralApp[];
  /** The projects in scope that bring no app of this org, by name. */
  skipped: string[];
  /** Every project in scope. */
  projects: number;
}

/**
 * The apps `rows` bring into a set, and the projects that bring none
 * (module comment). `catalogOrgId` is the org the catalog's links were made
 * in, `consoleOrgId` the org the console reads in: a catalog of another org
 * brings nothing. Unknown on either side (no org; "" is a plain project
 * list's, which has no app chips anyway): the chips decide.
 */
export function admitSeveral(rows: readonly ProjectCatalogRow[], catalogOrgId: string | null | undefined, consoleOrgId: string | null | undefined): { apps: SeveralApp[]; skipped: string[]; projects: number } {
  const inOrg = !consoleOrgId || !catalogOrgId || catalogOrgId === consoleOrgId;
  const apps: SeveralApp[] = [];
  const skipped: string[] = [];
  for (const row of rows) {
    const chip = inOrg ? setAppOf(row) : null;
    if (!chip) {
      skipped.push(row.name);
      continue;
    }
    apps.push({
      key: row.key,
      name: row.name,
      app: chip.name,
      deployed: chip.state === "live",
      ...(chip.hosted?.lastDeployedAt ? { lastDeployedAt: chip.hosted.lastDeployedAt } : {}),
      ...(row.project.path ? { path: row.project.path } : {}),
    });
  }
  return { apps, skipped, projects: rows.length };
}

/** The projects the shell shows, when it shows several, each with its app; null in one-project mode. */
export function useSeveralApps(): SeveralApps | null {
  const { mode, rows } = useShellSeveral();
  const { orgId } = useOrgScope();
  const { catalog } = useSelectorCatalog(undefined);
  const catalogOrgId = catalog?.orgId;
  const admitted = useMemo(() => admitSeveral(rows, catalogOrgId, orgId), [rows, catalogOrgId, orgId]);
  return useMemo(() => (mode ? { mode, ...admitted } : null), [mode, admitted]);
}
