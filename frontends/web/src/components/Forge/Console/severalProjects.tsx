// Copyright (c) 2026 Reliant Labs

/**
 * The apps the shell shows while it shows SEVERAL PROJECTS (a group `?group=`,
 * a tag, a chosen several `?projects=a,b`, every project `?projects=all`),
 * each with its forge app. The console shows them as ONE app over their union
 * (consoleAppSet.tsx, hooks/appSet.tsx; owner, 2026-12-16,
 * dev-docs/design/group-console.md): every page is the one-app page.
 */

import { useMemo } from "react";

import { deployedAppOf, sectionsAppOf, useShellSeveral } from "../../Layout/sidebar/shellProject";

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
