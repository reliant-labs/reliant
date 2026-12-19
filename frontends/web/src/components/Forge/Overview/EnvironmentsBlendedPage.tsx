// Copyright (c) 2026 Reliant Labs

/**
 * ENVIRONMENTS ACROSS SEVERAL APPS, BLENDED (dev-docs/design/group-console.md):
 * the console's ONE "what's live where" matrix (Releases links here). Apps ×
 * environments (environmentsGridModel.ts, drawn by Releases/liveMatrix.tsx):
 * a row per shown app, worst first, a column per long-lived environment name
 * any of them has, in the console's environment order (Console/envOrder.ts),
 * the top bar's environment tinted. Each cell is one line: that
 * environment's health dot, the release live there and when it landed
 * (opening that environment in its app), and how many newer releases of the
 * app wait for it, with Promote opening the promote plan in that app.
 *
 * The matrix's apps and cells come from the org-wide read the blend scope
 * makes (useApps), at no cost per app. The newer counts are each app's
 * release list (a per-app probe, the same cached read as its Releases page),
 * and Promote is each app's promote flow (a probe in its console context,
 * whose dialog it draws).
 *
 * Like the one-app Environments page, it does not narrow to the top bar's
 * environment: it is where the environments are, so every app with any
 * environment is shown (an app with none is a muted pill in the filter).
 *
 * The matrix's footer lists each app's environments its code declares that
 * Reliant has no record of yet: from each app's roster (the same probe), so
 * only while its checkout's daemon answers.
 */

import { useMemo, type ReactNode } from "react";
import { CircleDashed } from "lucide-react";

import Link from "@/components/forge-ui/link";
import Status from "@/components/forge-ui/status";
import { useApps } from "@/hooks/apps-queries";
import { useProjectReleases } from "@/hooks/release-queries";
import type { AppEnv } from "@/services/forge/apps";
import { verdictLabel } from "@/services/forge/topology";

import { verdictBusy, verdictTone } from "../../Apps/appParts";
import { AppTag, BlendHeader, blendApps, blendTagged, mergeTagged, useBlendScope, useFanOut, type BlendScope, type BlendedPageProps, type Tagged } from "../Console/blend";
import { useForgeConsole } from "../Console/consoleContext";
import { useConsoleNavExtras } from "../Console/consoleNavExtras";
import { ENV_ALL } from "../Console/envScope";
import { consolePath, withSearch } from "../Console/paths";
import type { SeveralApp } from "../Console/severalProjects";
import { usePromoteFlow } from "../Promote/usePromoteFlow";
import type { PromoteControl } from "../Releases/ReleasesList";
import { LiveCell, LiveMatrix, newerThan, type LiveMatrixColumn, type LiveMatrixRow } from "../Releases/liveMatrix";
import { shortVersion } from "../Releases/releaseModel";
import { environmentsGrid, type EnvironmentsGridRow } from "./environmentsGridModel";

/** What each app's console context gives the matrix: what its checkout declares unrecorded, and its promote flow. */
interface AppConsole {
  /** The environments its checkout declares that Reliant does not record (its roster's checkout rows). */
  unrecorded: readonly string[];
  promote: PromoteControl;
  /** The promote plan's dialog, while one is open. */
  dialog: ReactNode;
}

function useAppConsole(): AppConsole {
  const { roster } = useForgeConsole();
  const unrecorded = useMemo(() => roster.envs.filter((env) => env.source === "checkout" && env.lifecycle !== "local").map((env) => env.name), [roster.envs]);
  const { control, dialog } = usePromoteFlow();
  // The dialog is a new element on every render while it is open; it is the
  // same dialog until it closes (it is modal), so it is held by open/closed.
  const open = dialog ? "open" : "";
  const heldDialog = useMemo(() => dialog, [open]); // eslint-disable-line react-hooks/exhaustive-deps
  return useMemo(() => ({ unrecorded, promote: control, dialog: heldDialog }), [unrecorded, control, heldDialog]);
}

const renderDialog = (value: AppConsole) => value.dialog;

/** An app's releases, newest first, by version: what a cell counts newer releases against. Null while unread. */
function useAppVersions(app: SeveralApp): readonly string[] | null {
  const releases = useProjectReleases(app.app);
  return useMemo(() => releases.data?.map((release) => release.version) ?? null, [releases.data]);
}

const PREVIEWS = "__previews";

interface MatrixRow extends LiveMatrixRow {
  grid: EnvironmentsGridRow;
}

export function EnvironmentsBlendedPage({ page, apps, mode }: BlendedPageProps) {
  const chosen = useBlendScope({ apps, mode });
  const { apps: summaries } = useApps();
  const { envOrder } = useConsoleNavExtras();
  // Every environment, whatever the top bar's: the one-app page does not narrow either.
  const scope: BlendScope = { ...chosen, env: ENV_ALL, ...blendApps(chosen.all, chosen.loading ? undefined : summaries, ENV_ALL, chosen.only) };
  const grid = environmentsGrid(scope.shown, { lead: envOrder });
  const consoles = useFanOut(scope.shown, useAppConsole, { page, console: true, render: renderDialog });
  const versions = useFanOut(scope.shown, useAppVersions, { page });
  const unrecorded = mergeTagged(scope.shown, consoles.results, (result) => result.unrecorded);
  const tagged = blendTagged(scope);
  const attention = grid.rows.reduce((count, row) => count + [...row.cells.values()].filter((env) => env.verdict === "degraded" || env.verdict === "diverged").length, 0);

  const columns: LiveMatrixColumn[] = [
    // The top bar's environment is the selected column; the page itself is not narrowed to it.
    ...grid.columns.map((name) => ({ key: name, label: name, selected: name === chosen.env })),
    ...(grid.previews ? [{ key: PREVIEWS, label: "Previews" }] : []),
  ];
  const rows: MatrixRow[] = grid.rows.map((row) => ({
    key: row.app.key,
    header: tagged ? <AppTag app={row.app} href={consolePath(row.app.app, { kind: "environments" })} /> : undefined,
    testId: `environments-grid-row-${row.app.app}`,
    grid: row,
  }));

  const footer = unrecorded.length > 0 ? <Unrecorded items={unrecorded} tagged={tagged} /> : null;
  return (
    <div className="min-w-0 space-y-4" data-testid="environments-blended">
      {consoles.probes}
      {versions.probes}
      <BlendHeader
        title="Environments"
        scope={scope}
        meta={attention > 0 ? <Status tone="warning" label={`${attention} need${attention === 1 ? "s" : ""} attention`} /> : undefined}
      />
      {scope.loading ? (
        <div className="h-40 animate-pulse rounded-xl border border-border bg-surface motion-reduce:animate-none" aria-label="Loading environments" />
      ) : grid.rows.length === 0 ? (
        <div className="space-y-2">
          <p className="rounded-xl border border-dashed border-border px-4 py-6 text-ui text-ink-muted" data-testid="environments-blended-empty">
            None of these apps has an environment Reliant records yet.
          </p>
          {footer && <div className="px-1 text-meta text-ink-muted">{footer}</div>}
        </div>
      ) : (
        <LiveMatrix<MatrixRow>
          label="What is live where, by app"
          testId="environments-grid"
          columns={columns}
          rows={rows}
          footer={footer}
          cell={(row, column) => {
            const { app, cells, previews } = row.grid;
            if (column.key === PREVIEWS) {
              return previews === 0 ? (
                <span className="text-ink-muted">—</span>
              ) : (
                <Link href={withSearch(consolePath(app.app, { kind: "environments" }), { show: "previews" })} className="no-color text-ink hover:underline">
                  {previews === 1 ? "1 preview" : `${previews} previews`}
                </Link>
              );
            }
            return (
              <EnvCell
                app={app}
                env={cells.get(column.key)}
                versions={versions.results.get(app.app) ?? null}
                promote={consoles.results.get(app.app)?.promote ?? null}
              />
            );
          }}
        />
      )}
    </div>
  );
}

/**
 * One app's environment on one line: its verdict's dot, the release live
 * there and its age (opening the environment in its app), then the newer
 * releases waiting and Promote.
 */
function EnvCell({ app, env, versions, promote }: { app: SeveralApp; env: AppEnv | undefined; versions: readonly string[] | null; promote: PromoteControl | null }) {
  // This app has no environment of this name: nothing to open.
  if (!env) return <span className="text-ink-muted">—</span>;
  const label = env.loading ? "Checking" : env.unread ? "Unknown" : verdictLabel(env.verdict);
  const newer = newerThan(versions, env.release);
  const newest = versions?.[0];
  return (
    <LiveCell
      version={env.release || null}
      href={consolePath(app.app, { kind: "environment", env: env.name })}
      at={env.deployedAt}
      tone={env.loading || env.unread ? "neutral" : verdictTone(env.verdict)}
      busy={env.loading || verdictBusy(env.verdict)}
      statusLabel={label}
      title={`${app.name} ${env.name}: ${label}`}
      linkLabel={`${app.name} ${env.name}: ${label}${env.release ? `, ${env.release}` : ""}`}
      linkTestId={`environments-grid-cell-${app.app}-${env.name}`}
      empty={env.unread ? "Unknown" : "Nothing released"}
      newer={newer}
      promote={
        newer && newest
          ? {
              title: `Promote ${shortVersion(newest)} to ${env.name} in ${app.name}`,
              // Promoting plans against the app's checkout, in its console context; without one, its release page promotes.
              onClick: promote ? () => promote.onPromote({ version: newest, env: env.name, intent: "promote" }) : undefined,
              href: promote ? undefined : consolePath(app.app, { kind: "release", version: newest }),
              blockedReason: promote?.blockedReason,
              testId: `environments-grid-promote-${app.app}-${env.name}`,
            }
          : null
      }
    />
  );
}

/** The matrix's footer: each app's environments its code declares that Reliant has no record of yet. */
function Unrecorded({ items, tagged }: { items: readonly Tagged<string>[]; tagged: boolean }) {
  return (
    // w-0 min-w-full: the line wraps inside the matrix's width instead of widening its columns.
    <div className="flex w-0 min-w-full flex-wrap items-center gap-x-4 gap-y-1.5" data-testid="environments-blended-unrecorded">
      <span title="Declared in each app's checkout, with no record in Reliant yet. Read from your daemon.">Declared, not deployed:</span>
      {items.map(({ app, item: name }) => (
        <span key={`${app.key}/${name}`} className="inline-flex items-center gap-1.5" data-testid={`environments-unrecorded-${app.app}-${name}`}>
          {tagged && <AppTag app={app} href={consolePath(app.app, { kind: "environments" })} />}
          <CircleDashed className="size-3.5 shrink-0" aria-hidden="true" />
          <Link href={consolePath(app.app, { kind: "environment", env: name })} className="no-color font-mono text-ink hover:underline">
            {name}
          </Link>
        </span>
      ))}
    </div>
  );
}
