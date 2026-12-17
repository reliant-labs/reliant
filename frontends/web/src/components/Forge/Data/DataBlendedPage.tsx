// Copyright (c) 2026 Reliant Labs

/**
 * DATA ACROSS SEVERAL APPS, BLENDED (dev-docs/design/group-console.md): the
 * console's blended page for `data`. Every shown app's managed databases in
 * the chosen environment (strict: an app without it is named in the notes),
 * in one list, each the one-app Data home's card (DatabaseHome.tsx: deploy,
 * live status, backups, CPU and memory) tagged with its app, the ones
 * needing someone first. A card's "Browse tables" opens that app's Data page
 * on that database (`?env=` and `db`): the tables browser is one app's.
 *
 * Each app's databases come from its live state (useAppLiveState, the read
 * the one-app card list makes), one probe per shown app; each card then
 * reads its own database (GetManagedDatabase), as on the one-app page.
 */

import { useMemo } from "react";

import type { StatusTone } from "@/components/forge-ui/status";

import { AppTag, BlendHeader, blendTagged, mergeTagged, useBlendScope, useFanOut, type BlendedPageProps } from "../Console/blend";
import { ENV_ALL } from "../Console/envScope";
import { consolePath, withSearch } from "../Console/paths";
import type { SeveralApp } from "../Console/severalProjects";
import { useAppLiveState } from "../LiveState/useAppLiveState";
import { DATABASE_RANGE, DatabaseCard, databaseEntries, type DatabaseEntry } from "./DatabaseHome";

interface AppDatabases {
  entries: DatabaseEntry[];
  loading: boolean;
  orgId: string | null;
}

function useAppDatabases(app: string, env: string): AppDatabases {
  const live = useAppLiveState(app, env, DATABASE_RANGE);
  const entries = useMemo(() => databaseEntries(live.hosted, live.listed.data?.workloads ?? [], live.envs, env), [live.hosted, live.listed.data, live.envs, env]);
  const loading = live.envsLoading || live.hostedLoading;
  return useMemo(() => ({ entries, loading, orgId: live.orgId }), [entries, loading, live.orgId]);
}

const TONE_RANK: Partial<Record<StatusTone, number>> = { danger: 0, warning: 1 };

/** A database needing someone first: a failed or drifted deploy, then one asleep or held; the rest keep their order. */
function attentionFirst(a: DatabaseEntry, b: DatabaseEntry): number {
  const rank = (entry: DatabaseEntry) => TONE_RANK[entry.verdict.tone] ?? (entry.hold && entry.hold.kind !== "asleep" ? 2 : 3);
  return rank(a) - rank(b);
}

export function DataBlendedPage({ page, apps, mode }: BlendedPageProps) {
  const scope = useBlendScope({ apps, mode });
  const { env } = scope;
  const useOne = (app: SeveralApp) => useAppDatabases(app.app, env);
  const fan = useFanOut(scope.shown, useOne, { page });
  const databases = mergeTagged(scope.shown, fan.results, (result) => result.entries, attentionFirst);
  const loading = scope.loading || (databases.length === 0 && [...fan.results.values()].some((result) => result.loading)) || (databases.length === 0 && fan.pending > 0);
  const none = scope.shown.filter((candidate) => {
    const result = fan.results.get(candidate.app);
    return result !== undefined && !result.loading && result.entries.length === 0;
  });
  const tagged = blendTagged(scope);
  return (
    <div className="min-w-0 space-y-4" data-testid="data-blended">
      {fan.probes}
      <BlendHeader
        title="Data"
        scope={scope}
        meta={loading ? undefined : <span className="text-ui text-ink-muted">{`${databases.length} managed ${databases.length === 1 ? "database" : "databases"}`}</span>}
      />
      {loading ? (
        <div className="h-28 animate-pulse rounded-xl border border-border bg-surface motion-reduce:animate-none" aria-label="Loading the databases" />
      ) : databases.length === 0 ? (
        <p className="rounded-xl border border-dashed border-border px-4 py-4 text-ui text-ink-muted" data-testid="data-blended-none">
          No managed Postgres {env === ENV_ALL ? "in these apps" : `in ${env}`}. A <code className="font-mono text-ink">forge.Postgres</code> in an app&apos;s deploy config gets one per
          environment.
        </p>
      ) : (
        <section className="space-y-3" data-testid="data-database-home">
          {databases.map(({ app, item: entry }) => {
            const orgId = fan.results.get(app.app)?.orgId ?? null;
            const siblings = (fan.results.get(app.app)?.entries ?? []).filter((other) => other.envName === entry.envName).map((other) => other.name);
            return (
              <DatabaseCard
                key={`${app.key}/${entry.envName}/${entry.name}`}
                entry={entry}
                siblings={siblings}
                orgId={orgId}
                app={app.app}
                lead={tagged ? <AppTag app={app} href={consolePath(app.app, { kind: "data" })} /> : undefined}
                testId={`data-database-${app.app}-${entry.envName}-${entry.name}`}
                tablesHref={withSearch(consolePath(app.app, { kind: "data" }), { env: entry.envName, db: entry.name })}
              />
            );
          })}
        </section>
      )}
      {none.length > 0 && databases.length > 0 && (
        <p className="text-meta text-ink-muted" data-testid="data-blended-without">
          No managed Postgres {env === ENV_ALL ? "" : `in ${env} `}in {none.map((candidate) => candidate.name).join(", ")}.
        </p>
      )}
      <p className="text-meta text-ink-muted">Each app&apos;s tables, key-value stores and saved views are on its own Data page: open a database&apos;s tables from its card.</p>
    </div>
  );
}
