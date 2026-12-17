// Copyright (c) 2026 Reliant Labs

/**
 * ENVIRONMENTS ACROSS SEVERAL APPS, BLENDED (dev-docs/design/group-console.md):
 * the console's blended page for `environments`. An apps × environments grid
 * (environmentsGridModel.ts): a row per shown app, worst first, a column per
 * long-lived environment name any of them has, each cell that environment's
 * health (its verdict's dot), the release live there and when it landed,
 * opening that environment in its app. From the org-wide read the blend
 * scope makes (useApps), so the grid costs no request per app.
 *
 * Like the one-app Environments page, it does not narrow to the top bar's
 * environment: it is where the environments are, so every app with any
 * environment is shown (an app with none is in the notes).
 *
 * Below the grid, each app's environments its code declares that Reliant has
 * no record of yet, tagged: from each app's roster (a probe in its console
 * context), so only while its checkout's daemon answers.
 */

import { useMemo } from "react";
import { CircleDashed } from "lucide-react";

import Link from "@/components/forge-ui/link";
import Status from "@/components/forge-ui/status";
import { useApps } from "@/hooks/apps-queries";
import type { AppEnv } from "@/services/forge/apps";
import { verdictLabel } from "@/services/forge/topology";

import { verdictBusy, verdictTone } from "../../Apps/appParts";
import { AppTag, BlendHeader, blendApps, blendTagged, mergeTagged, useBlendScope, useFanOut, type BlendScope, type BlendedPageProps } from "../Console/blend";
import { useForgeConsole } from "../Console/consoleContext";
import { ENV_ALL } from "../Console/envScope";
import { consolePath, withSearch } from "../Console/paths";
import { shortVersion } from "../Releases/releaseModel";
import { Ago } from "../Releases/releaseParts";
import { environmentsGrid, type EnvironmentsGrid } from "./environmentsGridModel";

/** The environments an app's checkout declares that Reliant does not record (its roster's checkout rows). */
function useDeclaredNotRecorded(): readonly string[] {
  const { roster } = useForgeConsole();
  return useMemo(() => roster.envs.filter((env) => env.source === "checkout" && env.lifecycle !== "local").map((env) => env.name), [roster.envs]);
}

export function EnvironmentsBlendedPage({ page, apps, mode }: BlendedPageProps) {
  const chosen = useBlendScope({ apps, mode });
  const { apps: summaries } = useApps();
  // Every environment, whatever the top bar's: the one-app page does not narrow either.
  const scope: BlendScope = { ...chosen, env: ENV_ALL, ...blendApps(chosen.all, chosen.loading ? undefined : summaries, ENV_ALL, chosen.only) };
  const grid = environmentsGrid(scope.shown);
  const declared = useFanOut(scope.shown, useDeclaredNotRecorded, { page, console: true });
  const unrecorded = mergeTagged(scope.shown, declared.results, (names) => names);
  const tagged = blendTagged(scope);
  const attention = grid.rows.reduce((count, row) => count + [...row.cells.values()].filter((env) => env.verdict === "degraded" || env.verdict === "diverged").length, 0);
  return (
    <div className="min-w-0 space-y-6" data-testid="environments-blended">
      {declared.probes}
      <BlendHeader
        title="Environments"
        scope={scope}
        meta={attention > 0 ? <Status tone="warning" label={`${attention} need${attention === 1 ? "s" : ""} attention`} /> : undefined}
      />
      {scope.loading ? (
        <div className="h-40 animate-pulse rounded-xl border border-border bg-surface motion-reduce:animate-none" aria-label="Loading environments" />
      ) : grid.rows.length === 0 ? (
        <p className="rounded-xl border border-dashed border-border px-4 py-6 text-ui text-ink-muted" data-testid="environments-blended-empty">
          None of these apps has an environment Reliant records yet.
        </p>
      ) : (
        <EnvironmentsGridTable grid={grid} tagged={tagged} />
      )}
      {unrecorded.length > 0 && (
        <section className="space-y-2" data-testid="environments-blended-unrecorded">
          <h2 className="text-section text-ink">Not registered in Reliant</h2>
          <p className="text-meta text-ink-muted">Declared in each app&apos;s checkout, with no record here yet. Read from your daemon.</p>
          <ul className="divide-y divide-border-subtle rounded-xl border border-border bg-surface">
            {unrecorded.map(({ app, item: name }) => (
              <li key={`${app.key}/${name}`} className="flex items-center gap-3 px-4 py-2.5" data-testid={`environments-unrecorded-${app.app}-${name}`}>
                {tagged && <AppTag app={app} href={consolePath(app.app, { kind: "environments" })} />}
                <CircleDashed className="size-4 shrink-0 text-ink-muted" aria-hidden="true" />
                <Link href={consolePath(app.app, { kind: "environment", env: name })} className="no-color font-mono text-ui text-ink hover:underline">
                  {name}
                </Link>
              </li>
            ))}
          </ul>
        </section>
      )}
    </div>
  );
}

const HEAD = "h-9 px-3 text-left text-meta font-medium text-ink-muted whitespace-nowrap";
const CELL = "px-3 py-2.5 align-middle";

/** `tagged`: an App column first, only when there are several apps (blendTagged); one app is one row of cells. */
function EnvironmentsGridTable({ grid, tagged }: { grid: EnvironmentsGrid; tagged: boolean }) {
  return (
    <div className="overflow-x-auto rounded-xl border border-border bg-surface" data-testid="environments-grid">
      <table className="w-full border-collapse text-ui text-ink" aria-label="Environments by app">
        <thead>
          <tr className="border-b border-border">
            {tagged && (
              <th scope="col" className={HEAD}>
                App
              </th>
            )}
            {grid.columns.map((name) => (
              <th key={name} scope="col" className={HEAD}>
                {name}
              </th>
            ))}
            {grid.previews && (
              <th scope="col" className={HEAD}>
                Previews
              </th>
            )}
          </tr>
        </thead>
        <tbody>
          {grid.rows.map(({ app, cells, previews }) => (
            <tr key={app.key} className="border-b border-border-subtle last:border-b-0" data-testid={`environments-grid-row-${app.app}`}>
              {tagged && (
                <th scope="row" className={`${CELL} text-left font-normal`}>
                  <AppTag app={app} href={consolePath(app.app, { kind: "environments" })} />
                </th>
              )}
              {grid.columns.map((name) => (
                <td key={name} className={CELL}>
                  <EnvCell app={app.app} appName={app.name} env={cells.get(name)} />
                </td>
              ))}
              {grid.previews && (
                <td className={CELL}>
                  {previews === 0 ? (
                    <span className="text-ink-muted">—</span>
                  ) : (
                    <Link href={withSearch(consolePath(app.app, { kind: "environments" }), { show: "previews" })} className="no-color text-ink hover:underline">
                      {previews === 1 ? "1 preview" : `${previews} previews`}
                    </Link>
                  )}
                </td>
              )}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

/** One app's environment: its verdict's dot and word, the release live there and its age; opens the environment in its app. */
function EnvCell({ app, appName, env }: { app: string; appName: string; env: AppEnv | undefined }) {
  // This app has no environment of this name: nothing to open.
  if (!env) return <span className="text-ink-muted">—</span>;
  const label = env.loading ? "Checking" : env.unread ? "Unknown" : verdictLabel(env.verdict);
  return (
    <Link
      href={consolePath(app, { kind: "environment", env: env.name })}
      className="no-color flex min-w-0 flex-col gap-0.5 rounded-md hover:underline"
      aria-label={`${appName} ${env.name}: ${label}${env.release ? `, ${env.release}` : ""}`}
      data-testid={`environments-grid-cell-${app}-${env.name}`}
    >
      <Status tone={env.loading || env.unread ? "neutral" : verdictTone(env.verdict)} busy={env.loading || verdictBusy(env.verdict)} label={label} size="sm" />
      <span className="flex items-center gap-1.5 text-meta text-ink-muted">
        {env.release ? <span title={env.release}>{shortVersion(env.release)}</span> : <span>Nothing released</span>}
        {env.deployedAt && (
          <>
            <span aria-hidden="true">·</span>
            <Ago at={env.deployedAt} />
          </>
        )}
      </span>
    </Link>
  );
}
