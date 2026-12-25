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
 *
 * With no managed database in any shown app, the page is the empty state
 * with the agent action ("Add a database with an agent"), then one line per
 * app saying what it has (its key-value stores, from the same read) and
 * linking to its own Data page, where its tables and saved views are.
 */

import { useMemo } from "react";
import { Database } from "lucide-react";

import type { StatusTone } from "@/components/forge-ui/status";
import { learnUrl } from "@/lib/learnLinks";

import { AppTag, BlendHeader, blendTagged, mergeTagged, useBlendScope, useFanOut, type BlendedPageProps } from "../Console/blend";
import { AddWithAgent } from "../Console/blend/AddWithAgent";
import { BlendAppLines } from "../Console/blend/AppLines";
import { ENV_ALL } from "../Console/envScope";
import { consolePath, withSearch } from "../Console/paths";
import type { SeveralApp } from "../Console/severalProjects";
import { GettingStarted } from "../GettingStarted";
import { useAppLiveState } from "../LiveState/useAppLiveState";
import { DATABASE_RANGE, DatabaseCard, databaseEntries, type DatabaseEntry } from "./DatabaseHome";
import { keyValueStoreEntries } from "./KeyValueStoreHome";

interface AppDatabases {
  entries: DatabaseEntry[];
  /** The app's managed key-value stores in scope: what its line says it has when it has no database. */
  keyValueStores: number;
  loading: boolean;
  orgId: string | null;
}

function useAppDatabases(app: string, env: string): AppDatabases {
  const live = useAppLiveState(app, env, DATABASE_RANGE);
  const entries = useMemo(() => databaseEntries(live.hosted, live.listed.data?.workloads ?? [], live.envs, env), [live.hosted, live.listed.data, live.envs, env]);
  const keyValueStores = useMemo(() => keyValueStoreEntries(live.hosted, env).length, [live.hosted, env]);
  const loading = live.envsLoading || live.hostedLoading;
  return useMemo(() => ({ entries, keyValueStores, loading, orgId: live.orgId }), [entries, keyValueStores, loading, live.orgId]);
}

const plural = (count: number, one: string, many: string) => `${count} ${count === 1 ? one : many}`;

/** What an app with no managed database has on its Data page, in a few words. */
export function dataFacts(keyValueStores: number, env: string): string {
  const where = env === ENV_ALL ? "" : ` in ${env}`;
  return keyValueStores > 0 ? `${plural(keyValueStores, "key-value store", "key-value stores")}${where}, no managed database` : `No managed database or key-value store${where}`;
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
        <>
          <GettingStarted
            icon={<Database />}
            title={`No managed database ${env === ENV_ALL ? "in these apps" : `in ${env}`}`}
            about={
              <>
                Each app&apos;s managed Postgres shows here, with its deploy, live status, backups, CPU and memory. A{" "}
                <code className="font-mono text-ink">forge.ManagedDatabase</code> in an app&apos;s deploy config gets one per environment.
              </>
            }
            agent={scope.shown.length > 0 ? <AddWithAgent resource="database" env={env === ENV_ALL ? null : env} apps={scope.shown} /> : undefined}
            projectCta={false}
            docs={{ href: learnUrl("data"), label: "How managed databases work" }}
            testId="data-blended-none"
          />
          <BlendAppLines
            title="In each app"
            lines={none.map((app) => ({ app, facts: dataFacts(fan.results.get(app.app)?.keyValueStores ?? 0, env) }))}
            href={(app) => consolePath(app.app, { kind: "data" })}
            linkLabel="Data page"
            testId="data-blended-apps"
          />
        </>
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
      {databases.length > 0 && (
        <p className="text-meta text-ink-muted">Each app&apos;s tables, key-value stores and saved views are on its own Data page: open a database&apos;s tables from its card.</p>
      )}
    </div>
  );
}
