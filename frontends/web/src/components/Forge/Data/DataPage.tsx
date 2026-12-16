// Copyright (c) 2025 Reliant Labs

/**
 * /forge/p/:project/data — the data browser, as a console page.
 *
 * WHY A PAGE AND NOT AN ENVIRONMENT TAB. The environment page is the
 * environment as a configured object (EnvPage/envTabs.ts); everything an
 * environment HAS — releases, secrets, telemetry — is a project page scoped
 * by the top bar's environment control, the console's one environment
 * selector (ConsoleFrame). An environment's rows are the same kind of thing
 * as its logs, so Data is a page beside Observability, read through the same
 * scope, and switching prod → staging in the top bar keeps the table open.
 *
 * The browser itself (DataBrowser) is free of the console; this page only
 * resolves the scope to one recorded environment and binds the URL.
 *
 * U6e: Data is the DATABASE's home — the managed Postgres the switcher
 * chooses leads the page (DatabaseHome: deploy status, and live status,
 * backups and metrics as far as the platform reports them), then its tables.
 * Storage is buckets only; /services/<database> redirects here. The
 * environment's managed key-value stores are in the same switcher
 * (KeyValueStoreHome): ONE switcher, one chosen card (DataInstances below),
 * however many databases and stores one app, or a set of apps, has.
 */

import { useCallback, useMemo, type ReactNode } from "react";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { Database, Layers } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Card from "@/components/forge-ui/card";
import Link from "@/components/forge-ui/link";
import { ConsolePageHeader } from "../Console/severalSectionContext";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";

import { appOfEnvId, useAppSet } from "@/hooks/appSet";

import { MemberConsole } from "../Console/consoleAppSet";
import { useForgeConsole } from "../Console/consoleContext";
import { useConsoleNavExtras } from "../Console/consoleNavExtras";
import { ENV_ALL } from "../Console/envScope";
import { CloudNotice } from "../SourceNotices";
import type { BrowsableDb } from "@/services/controlPlane/observability/appDatabaseApi";

import { DatabaseCards, NoManagedDatabase, useDatabaseEntries, type DatabaseEntry } from "./DatabaseHome";
import { DatabaseSelector, type DataInstance } from "./DatabaseSelector";
import { KeyValueStoreCards, useKeyValueStoreEntries, type KeyValueStoreEntry } from "./KeyValueStoreHome";
import { DataBrowser, defaultDatabase } from "./DataBrowser";
import { SaveBrowseView } from "./SaveBrowseView";
import { DataNote } from "./DataStates";
import { DATA_SEARCH_KEYS, type DataSearch } from "./dataUrl-model";
import { useEnvDatabases } from "./useDataBrowser";

function pickData(search: Record<string, unknown>): DataSearch {
  const out: Record<string, unknown> = {};
  for (const key of DATA_SEARCH_KEYS) if (search[key] !== undefined) out[key] = search[key];
  return out as DataSearch;
}

function Frame({ children }: { children: ReactNode }) {
  const { subtitle } = useConsoleNavExtras();
  return (
    <div className="space-y-4" data-testid="console-data">
      <ConsolePageHeader density="compact" title="Data" subtitle={subtitle?.("data") ?? undefined} className="mb-0" />
      {children}
    </div>
  );
}

export function DataPage() {
  const { env, roster, setEnv, href } = useForgeConsole();
  const raw = useSearch({ strict: false }) as Record<string, unknown>;
  const search = useMemo(() => pickData(raw), [raw]);
  const navigate = useNavigate();

  const onNavigate = useCallback(
    (next: DataSearch, options: { replace?: boolean } = {}) =>
      void navigate({
        to: ".",
        // Only the scope survives from the old search: every data key is the new view's.
        search: (prev: Record<string, unknown>) => ({ env: prev.env as string | undefined, ...next }),
        replace: options.replace ?? false,
      }),
    [navigate]
  );
  const dataHref = useCallback((next: DataSearch) => href({ kind: "data" }, { ...next }), [href]);

  if (roster.isLoading || roster.resolvingName) {
    return (
      <Frame>
        <Card padding="none" aria-label="Loading" aria-busy="true">
          <SkeletonLoader variant="table-row" count={4} />
        </Card>
      </Frame>
    );
  }

  const recorded = roster.envs.filter((candidate) => !!candidate.live);
  const availability = roster.live.data?.availability;

  if (env === ENV_ALL) {
    return (
      <Frame>
        <CloudNotice availability={availability} detail={roster.live.data?.detail} />
        <DataInstances environmentId="" search={search} onNavigate={onNavigate} />
        <DataNote
          testId="data-choose-env"
          icon={<Layers className="h-4 w-4" />}
          title="Choose an environment"
          actions={recorded.map((candidate) => (
            <Button key={candidate.name} variant="outline" size="sm" onClick={() => setEnv(candidate.name)} data-testid={`data-env-${candidate.name}`}>
              {candidate.name}
            </Button>
          ))}
        >
          <p>Each environment has databases of its own. Pick one here or in the top bar to browse its tables; every link you share keeps it.</p>
        </DataNote>
      </Frame>
    );
  }

  const scoped = roster.envs.find((candidate) => candidate.name === env) ?? null;
  if (!scoped?.live) {
    const envLink = (
      <Link href={href({ kind: "environment", env })} className="font-medium text-ink underline-offset-2 hover:underline">
        {env}
      </Link>
    );
    return (
      <Frame>
        <CloudNotice availability={availability} detail={roster.live.data?.detail} />
        <DataNote testId="data-env-unrecorded" icon={<Database className="h-4 w-4" />} title={`Reliant has no record of ${env}`}>
          <p>
            {!scoped ? (
              <>There is no environment named {env} in this project.</>
            ) : scoped.lifecycle === "local" ? (
              <>
                {envLink} runs on your machine (forge env up), and its database is there too: open it with{" "}
                <code className="font-mono text-ink">forge db query {env}</code>.
              </>
            ) : (
              <>The browser reads an environment&apos;s databases through its record here. Deploy {envLink} through Reliant to register it.</>
            )}
          </p>
        </DataNote>
      </Frame>
    );
  }

  return (
    <Frame>
      <DataInstances environmentId={scoped.live.id} search={search} onNavigate={onNavigate}>
        <h2 className="-mb-2 text-section text-ink">Tables</h2>
        <SaveView key={`save/${scoped.live.id}`} search={search} environmentId={scoped.live.id} />
        <DataBrowser key={scoped.live.id} env={{ id: scoped.live.id, name: scoped.name }} search={search} onNavigate={onNavigate} href={dataHref} selector={false} />
      </DataInstances>
    </Frame>
  );
}

/**
 * THE SWITCHER and the chosen one (owner: one panel, switched, never one per
 * database): every database and key-value store in scope as one segment
 * (DatabaseSelector), then the chosen one's card and, for a database, its
 * tables (`children`). The URL's `db` names it, as the tables browser reads
 * it, so a shared link opens the same one.
 *
 * The entries are the browser's databases (ListBrowsableDatabases: managed
 * and external) with each managed Postgres and key-value store the deploy
 * reports (GetStatus). Over a set of apps (hooks/appSet.tsx) both lists are
 * every member's, named as the set shows them, so the group's switcher is
 * this one with more entries. `environmentId` "" (every environment in
 * scope): no browser list; the chosen name's card in each environment.
 */
function DataInstances({ environmentId, search, onNavigate, children }: { environmentId: string; search: DataSearch; onNavigate: (next: DataSearch, options?: { replace?: boolean }) => void; children?: ReactNode }) {
  const databases = useDatabaseEntries();
  const stores = useKeyValueStoreEntries();
  const browsable = useEnvDatabases(environmentId);
  const instances = useMemo(() => dataInstances(browsable.data ?? [], databases.entries, stores.entries), [browsable.data, databases.entries, stores.entries]);
  const fallback = defaultDatabase(browsable.data ?? [])?.name ?? instances[0]?.name ?? null;
  const selected = instances.find((instance) => instance.name === search.db) ?? instances.find((instance) => instance.name === fallback) ?? null;
  const label = (entry: { name: string; label?: string }) => entry.label ?? entry.name;
  const store = selected?.kind === "key-value";

  if (databases.loading || stores.loading) {
    return <div className="h-28 animate-pulse rounded-xl border border-border bg-surface motion-reduce:animate-none" aria-label="Loading the databases" />;
  }
  return (
    <>
      {databases.entries.length === 0 && stores.entries.length === 0 && <NoManagedDatabase />}
      {instances.length > 0 && <DatabaseSelector databases={instances} selected={selected?.name ?? null} onSelect={(name) => onNavigate({ db: name })} />}
      {selected && !store && (
        <DatabaseCards entries={databases.entries} shown={databases.entries.filter((entry) => label(entry) === selected.name)} orgId={databases.orgId} />
      )}
      {selected && store && <KeyValueStoreCards shown={stores.entries.filter((entry) => label(entry) === selected.name)} orgId={stores.orgId} />}
      {!store && children}
    </>
  );
}

/** The switcher's entries: the browser's databases, then each managed one it does not list, then the key-value stores; each name once. */
export function dataInstances(browsable: readonly BrowsableDb[], databases: readonly DatabaseEntry[], stores: readonly KeyValueStoreEntry[]): DataInstance[] {
  const out = new Map<string, DataInstance>();
  for (const db of browsable) out.set(db.name, { name: db.name, kind: db.kind, reachable: db.reachable, unreachableReason: db.unreachableReason });
  for (const entry of databases) {
    const name = entry.label ?? entry.name;
    if (!out.has(name)) out.set(name, { name, kind: "managed", reachable: true, unreachableReason: "" });
  }
  for (const entry of stores) {
    const name = entry.label ?? entry.name;
    if (!out.has(name)) out.set(name, { name, kind: "key-value", reachable: true, unreachableReason: "" });
  }
  return [...out.values()];
}

/** Save as view: the environment's, or over a set (hooks/appSet.tsx) the chosen database's app's. */
function SaveView({ search, environmentId }: { search: DataSearch; environmentId: string }) {
  const set = useAppSet();
  if (!set) return <SaveBrowseView search={search} environmentId={environmentId} />;
  return <MemberSaveView search={search} environmentId={environmentId} />;
}

/** The view saved in the app whose database it browses, by the names that app knows. */
function MemberSaveView({ search, environmentId }: { search: DataSearch; environmentId: string }) {
  const set = useAppSet();
  const databases = useEnvDatabases(environmentId);
  const target = search.db ? databases.targetOf(search.db) : null;
  const app = target ? appOfEnvId(set, target.environmentId) : undefined;
  if (!target || !app) return null;
  return (
    <MemberConsole app={app}>
      <SaveBrowseView search={{ ...search, db: target.database }} environmentId={target.environmentId} />
    </MemberConsole>
  );
}
