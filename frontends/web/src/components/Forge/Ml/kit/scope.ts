// Copyright (c) 2026 Reliant Labs

/**
 * WHICH APPS THE ML PAGES SHOW. ML is the org's, opened under the shell's
 * project; its runs, experiments, eval suites, models and inference services
 * each belong to one app (their `project`). So the pages show the apps the
 * shell shows:
 *
 *   one project      that app's
 *   several, a group the members' union: the same pages with more rows, a
 *                    name two apps both use shown `app/name` (group console,
 *                    owner 2026-12-16; hooks/ml-queries.ts readOverApps)
 *   every project    the org's
 *
 * `?app=a[,b]` names the apps outright (a link into one app's ML). The fleet,
 * queues, recommendations and setup are the org's GPUs: never narrowed.
 */

import { useMemo } from "react";
import { useSearch } from "@tanstack/react-router";

import { useShellFrame } from "@/components/Layout/shell/shellFrame";
import { rowForRef, sectionsAppOf } from "@/components/Layout/sidebar/shellProject";
import { useSelectorCatalog } from "@/components/Projects/ProjectSelector";
import { useShellScopeStore } from "@/lib/urlState/shellScopeStore";

import { useSeveralApps } from "../../Console/severalProjects";

export interface MlScope {
  /** The apps every project read covers; null for the org's. */
  apps: readonly string[] | null;
  /** Whether the apps are known (the shell's scope and its projects have loaded). */
  ready: boolean;
}

/** The apps a `?app=` names: `a,b` → [a, b]; none → null. */
export function appsOfParam(value: unknown): string[] | null {
  if (typeof value !== "string") return null;
  const apps = [...new Set(value.split(",").map((app) => app.trim()).filter(Boolean))];
  return apps.length ? apps : null;
}

export function useMlScope(): MlScope {
  const search = useSearch({ strict: false }) as { app?: unknown };
  const named = appsOfParam(search.app);
  const namedKey = named?.join(",") ?? "";
  const { inShell } = useShellFrame();
  const scope = useShellScopeStore((state) => state.published?.scope ?? null);
  const { catalog, loading } = useSelectorCatalog(undefined);
  const several = useSeveralApps();
  const oneId = scope?.mode === "one" ? scope.projectId : null;
  const severalKey = several?.mode === "many" ? several.apps.map((candidate) => candidate.app).join(",") : null;
  return useMemo((): MlScope => {
    if (namedKey) return { apps: namedKey.split(","), ready: true };
    // Outside the shell (a test, a page mounted alone) and with every project: the org's.
    if (!scope) return { apps: null, ready: !inShell || !loading };
    if (scope.mode === "all") return { apps: null, ready: true };
    if (!catalog) return { apps: null, ready: !loading };
    if (scope.mode === "one") {
      const app = sectionsAppOf(rowForRef(catalog, { kind: "project", id: oneId ?? "" }));
      return { apps: app ? [app] : null, ready: true };
    }
    return { apps: severalKey ? [...new Set(severalKey.split(","))] : [], ready: true };
  }, [namedKey, scope, inShell, catalog, loading, oneId, severalKey]);
}
