// Copyright (c) 2026 Reliant Labs

/**
 * DATA IS THE DATABASE'S HOME (U6e, owner 2026-11-20: "data and storage got
 * mixed up"; Data = databases, Storage = buckets). Above the tables browser,
 * the managed Postgres the page's switcher chose (DataPage.tsx DataInstances),
 * in each environment in scope: what the platform reports of it, and
 * honestly what it does not report yet (control-plane project-data-map §2).
 *
 *   deploy     GetStatus's verdict for the database deployment (through the
 *              live state): whether the deploy created it and keeps it in step.
 *              This is the deploy's word, not a live health check.
 *   status     GetManagedDatabase's phase (databaseStatus-model.ts): the
 *              operator's word on whether it is serving. Coming soon from a
 *              control plane that does not answer it.
 *   asleep /   GetManagedDatabase's suspend_reason (else GetStatus's): the
 *   held       platform's sleep, which wakes when its app or a query needs it
 *              (Wake now wakes it sooner), or an owner's stop or billing hold,
 *              which only a person lifts. Above the facts, in words.
 *   backups    GetManagedDatabase's backup report (Backups/): the restorable
 *              window, the next and recent base backups, archiving. Coming
 *              soon from a control plane that does not answer it. Restoring
 *              it to a new database, and the copies restored from it
 *              (ListDatabaseRestores), where the control plane offers it.
 *   CPU, memory  the CNPG instances' figures WHEN ListWorkloads reports a
 *              workload named for the database (CNPG names its cluster, and
 *              labels its pods, with the database's name). Otherwise coming
 *              soon: nothing else reports them.
 *
 * /services/<database> redirects to this page, and Services' database rows
 * link here, so the database has one page.
 */

import { useMemo, type ReactNode } from "react";
import { Database, Moon, PauseCircle, Sunrise } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Link from "@/components/forge-ui/link";
import Status, { type StatusTone } from "@/components/forge-ui/status";
import Tag from "@/components/forge-ui/tag";
import { useWakeEnvironment } from "@/hooks/forge-queries";
import { cn } from "@/lib/utils";
import type { ObsScope, Workload } from "@/services/controlPlane/observability/types";
import { RANGE_LABELS, type RangePreset } from "@/services/controlPlane/observability/window";

import { useAppSet, type AppSetValue } from "@/hooks/appSet";

import { MemberConsole } from "../Console/consoleAppSet";
import { useForgeConsole } from "../Console/consoleContext";
import { ENV_ALL } from "../Console/envScope";
import { formatBytes, formatCores } from "../Observability/format";
import { UPlotChart } from "../Observability/charts/UPlotChart";
import { useAppLiveState, useWorkloadUsage } from "../LiveState/useAppLiveState";
import { containerFigures, databasesOf, verdictStatus } from "../Services/servicesModel";
import { useObsReadOnly } from "../Observability/obsReadOnly";
import { refusalText } from "../orgAuthority";
import { DATABASE_WAKING, databaseHoldOf, databasesBeingWoken, wakeOutcomeText, type DatabaseHold } from "../runStateVocabulary";
import { BackupsPanel } from "./Backups/BackupsPanel";
import { BackupsSummary } from "./Backups/BackupsSummary";
import { databaseHold, databaseLiveStatus } from "./databaseStatus-model";
import { memberWorkloads, setLabels, useMemberHosted, type MemberHosted } from "./memberHosted";
import { useManagedDatabase, type ManagedDatabaseState } from "./useManagedDatabase";

const RANGE: RangePreset = "24h";
/** The window of a database card's CPU and memory figures. */
export const DATABASE_RANGE = RANGE;

export interface DatabaseEntry {
  name: string;
  envName: string;
  envId: string | undefined;
  verdict: { tone: StatusTone; label: string };
  reason: string;
  /** Asleep or held, as the deploy ledger observed it (GetStatus); null while it runs. */
  hold: DatabaseHold | null;
  /** An app of its environment waits for it to wake (WaitingForDatabase names it). */
  waking: boolean;
  /** The CNPG instances, when ListWorkloads reports them under the database's name. */
  instances: Workload | null;
  /** Over a set (hooks/appSet.tsx): the member app it is read in. Undefined for one app's. */
  app?: string;
  /** Over a set: the name shown, `app/name` where two members use it. Else `name`. */
  label?: string;
}

/** The managed databases in scope, prod first, with the workload that is their instances when one is reported. */
export function databaseEntries(
  hosted: Parameters<typeof databasesOf>[0],
  workloads: readonly Workload[],
  envs: readonly { id: string; name: string }[],
  env: string
): DatabaseEntry[] {
  return databasesOf(hosted)
    .filter(({ envName }) => env === ENV_ALL || envName === env)
    .map(({ envName, deployment }) => {
      const verdict = verdictStatus(deployment);
      return {
        name: deployment.name ?? "",
        envName,
        envId: envs.find((candidate) => candidate.name === envName)?.id,
        verdict: { tone: verdict.tone, label: verdict.label === "Live" ? "Provisioned" : verdict.label },
        reason: deployment.verdict_reason ?? "",
        hold: databaseHoldOf(deployment),
        waking: databasesBeingWoken([...(hosted.get(envName)?.values() ?? [])]).has(deployment.name ?? ""),
        instances: workloads.find((w) => w.workload === deployment.name && w.envName === envName) ?? null,
      };
    })
    .sort((a, b) => Number(b.envName === "prod") - Number(a.envName === "prod") || a.envName.localeCompare(b.envName) || a.name.localeCompare(b.name));
}

/** A set's databases (Data/memberHosted.ts): each member's, read as its own, named as the set shows them. */
function setDatabaseEntries(set: AppSetValue, members: readonly MemberHosted[], workloads: readonly Workload[], env: string): DatabaseEntry[] {
  const entries = members.flatMap((member) =>
    databaseEntries(member.hosted, memberWorkloads(set, member.app, workloads), member.envs, env).map((entry) => ({ ...entry, app: member.app }))
  );
  return setLabels(entries).sort(
    (a, b) => Number(b.envName === "prod") - Number(a.envName === "prod") || a.envName.localeCompare(b.envName) || a.label.localeCompare(b.label)
  );
}

/** The managed databases in the console's scope (over a set, every member's), and whether they are still loading. */
export function useDatabaseEntries(): { entries: DatabaseEntry[]; loading: boolean; orgId: string | null } {
  const { forgeProject, env } = useForgeConsole();
  const live = useAppLiveState(forgeProject, env, RANGE);
  const set = useAppSet();
  const members = useMemberHosted(live);
  const entries = useMemo(
    () => (set && members ? setDatabaseEntries(set, members, live.listed.data?.workloads ?? [], env) : databaseEntries(live.hosted, live.listed.data?.workloads ?? [], live.envs, env)),
    [set, members, live.hosted, live.listed.data, live.envs, env]
  );
  return { entries, loading: live.envsLoading || live.hostedLoading, orgId: live.orgId };
}

/** Where the scope has no managed Postgres at all. */
export function NoManagedDatabase() {
  const { env } = useForgeConsole();
  return (
    <p className="rounded-xl border border-dashed border-border px-4 py-4 text-ui text-ink-muted" data-testid="data-database-none">
      No managed Postgres {env === ENV_ALL ? "in this project" : `in ${env}`}. A <code className="font-mono text-ink">forge.Postgres</code> in the app&apos;s deploy config gets one per environment.
      {env !== ENV_ALL && " Any other database the environment declares is browsable below."}
    </p>
  );
}

/**
 * The cards of `shown` (the database the page's switcher chose, in each
 * environment in scope); `entries` are every database in scope, for each
 * card's siblings (a restore's target must not take one's name).
 */
export function DatabaseCards({ entries, shown, orgId }: { entries: readonly DatabaseEntry[]; shown: readonly DatabaseEntry[]; orgId: string | null }) {
  const { forgeProject, env, href } = useForgeConsole();
  if (shown.length === 0) return null;
  return (
    <section className="space-y-3" data-testid="data-database-home">
      {shown.map((entry) => (
        // Over a set, the card is its app's own: its reads, wake and restore act in that member's console.
        <MemberConsole key={`${entry.envName}/${entry.label ?? entry.name}`} app={entry.app ?? forgeProject}>
          <DatabaseCard
            entry={entry}
            siblings={entries.filter((other) => other.envName === entry.envName && other.app === entry.app).map((other) => other.name)}
            orgId={orgId}
            app={entry.app ?? forgeProject}
            // Every environment in scope: the card opens its environment's tables.
            tablesHref={env === ENV_ALL ? href({ kind: "data" }, { env: entry.envName, db: entry.label ?? entry.name }) : null}
          />
        </MemberConsole>
      ))}
    </section>
  );
}

/** One managed database's card (the module comment); `lead`: before its name (the app's tag, on a page across several apps). */
export function DatabaseCard({
  entry,
  siblings,
  orgId,
  app,
  tablesHref,
  lead,
  testId,
}: {
  entry: DatabaseEntry;
  /** The names of every database of the entry's environment. */
  siblings: readonly string[];
  orgId: string | null;
  app: string;
  tablesHref: string | null;
  lead?: ReactNode;
  testId?: string;
}) {
  const database = useManagedDatabase({ orgId, project: app, environment: entry.envName, database: entry.name });
  const unreported = [...(database.state === "ready" ? [] : ["live status", "backups"]), "size", "connections"];
  // GetManagedDatabase's word, else the deploy ledger's (the same observation, from GetStatus).
  const reported = (database.state === "ready" ? databaseHold(database.database) : null) ?? entry.hold;
  // Still reported asleep while an app that reads it waits for its wake.
  const hold = reported?.kind === "asleep" && entry.waking ? DATABASE_WAKING : reported;
  const envId = (database.state === "ready" ? database.database.environmentId : "") || entry.envId || "";
  return (
    <div className="rounded-xl border border-border bg-surface p-4" data-testid={testId ?? `data-database-${entry.envName}-${entry.label ?? entry.name}`}>
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        {lead}
        <Database className="size-4 text-ink-muted" aria-hidden="true" />
        <h2 className="text-section text-ink">{entry.label ?? entry.name}</h2>
        <span className="text-meta text-ink-muted">Managed Postgres</span>
        <Tag>{entry.envName}</Tag>
        {database.state === "ready" && database.backups.restored && <Tag>Restored copy</Tag>}
        <span className="flex-1" />
        {tablesHref && (
          <Link href={tablesHref} className="no-color text-ui text-ink-muted hover:text-ink hover:underline">
            Browse tables →
          </Link>
        )}
      </div>
      {hold && <DatabaseHoldNote hold={hold} envId={envId} envName={entry.envName} />}
      <dl className="mt-4 grid grid-cols-2 gap-x-6 gap-y-4 lg:grid-cols-5">
        <Fact label="Deploy" title={entry.reason || "The deploy created it and keeps it in step with the release."}>
          <Status tone={entry.verdict.tone} label={entry.verdict.label} />
        </Fact>
        <Fact label="Live status">
          <LiveStatus database={database} waking={hold?.kind === "waking"} />
        </Fact>
        <Fact label="Backups">
          <BackupsSummary database={database} />
        </Fact>
        {entry.instances ? (
          <InstanceFigures workload={entry.instances} envId={entry.envId} orgId={orgId} app={app} />
        ) : (
          <>
            <Fact label="CPU">
              <ComingSoon />
            </Fact>
            <Fact label="Memory">
              <ComingSoon />
            </Fact>
          </>
        )}
      </dl>
      <p className="mt-4 text-meta text-ink-muted">
        {entry.instances
          ? `CPU and memory are the database instances' busiest container, over the ${RANGE_LABELS[RANGE].toLowerCase()}.`
          : `The platform does not report this database's ${unreported.join(", ")} or CPU and memory yet. They will show here once it does.`}
      </p>
      {database.state === "ready" && database.backups.health !== "inactive" && (
        <BackupsPanel
          view={database.backups}
          restore={{
            orgId,
            project: app,
            environment: entry.envName,
            // The step-up is the environment's: the platform's own id for it.
            environmentId: database.database.environmentId || entry.envId || "",
            database: entry.name,
            storageGib: database.database.storageGibBound > 0 ? database.database.storageGibBound : null,
            siblings,
          }}
        />
      )}
    </div>
  );
}

/**
 * Why no instance runs, and what ends it. Asleep offers Wake now (the
 * environment's wake, which covers its databases); waking needs nothing; held
 * offers nothing, since a wake never lifts an owner's stop or a billing hold,
 * and says what does.
 */
function DatabaseHoldNote({ hold, envId, envName }: { hold: DatabaseHold; envId: string; envName: string }) {
  const wake = useWakeEnvironment(envId);
  const lock = useObsReadOnly();
  const asleep = hold.kind === "asleep";
  return (
    <div className="mt-3 rounded-md border border-border/60 bg-surface-sunken px-3 py-2" data-testid="database-hold" data-kind={hold.kind}>
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
        {hold.kind === "asleep" ? (
          <Moon className="size-4 shrink-0 text-ink-muted" aria-hidden="true" />
        ) : hold.kind === "waking" ? (
          <Sunrise className="size-4 shrink-0 text-ink-muted" aria-hidden="true" />
        ) : (
          <PauseCircle className="size-4 shrink-0 text-ink-muted" aria-hidden="true" />
        )}
        <p className="min-w-0 flex-1 text-ui text-ink">{hold.line}</p>
        {asleep && envId !== "" && (
          <Button
            variant="outline"
            size="sm"
            leftIcon={<Sunrise className="h-3.5 w-3.5" />}
            loading={wake.isPending}
            disabled={lock.readOnly || wake.isPending}
            title={lock.readOnly ? lock.reason : `Wake ${envName} now, this database included (about a minute)`}
            onClick={() => wake.mutate()}
            data-testid="database-wake"
          >
            Wake now
          </Button>
        )}
      </div>
      <p className="mt-1 text-meta text-ink-muted">{hold.detail}</p>
      {wake.isError && (
        <p role="alert" className="mt-1 text-meta text-ink" data-testid="database-wake-refused">
          Couldn&apos;t wake {envName}: {refusalText(wake.error, `Waking ${envName} needs access to it.`)}
        </p>
      )}
      {wake.isSuccess && (
        <p role="status" className="mt-1 text-meta text-ink-muted" data-testid="database-wake-requested">
          {wakeOutcomeText(envName, wake.data)}
        </p>
      )}
    </div>
  );
}

/** CPU and memory of the database's instances: the latest figure and its trend over the window (GetWorkload). */
function InstanceFigures({ workload, envId, orgId, app }: { workload: Workload; envId: string | undefined; orgId: string | null; app: string }) {
  const scope = useMemo<ObsScope | null>(() => (orgId && envId ? { orgId, projectId: app, envIds: [envId], filters: [] } : null), [orgId, app, envId]);
  const usage = useWorkloadUsage(scope, RANGE, workload.workload, envId);
  const figures = containerFigures(workload.containers);
  const sum = (values: (number | null)[]) => (values.some((v) => v !== null) ? values.reduce<number>((acc, v) => acc + (v ?? 0), 0) : null);
  const cpu = sum(figures.map((f) => f.cpu));
  const memory = sum(figures.map((f) => f.memory));
  const windowWords = RANGE_LABELS[RANGE].toLowerCase();
  return (
    <>
      <Fact label="CPU">
        <span className="inline-flex items-center gap-2 tabular-nums">
          {cpu !== null ? formatCores(cpu) : "—"}
          {usage.cpu && (
            <UPlotChart compact className="w-16 shrink-0" height={18} timestamps={usage.cpu.timestamps} series={[{ label: "CPU", values: usage.cpu.values }]} unit="cores" label={`CPU over the ${windowWords}`} />
          )}
        </span>
      </Fact>
      <Fact label="Memory">
        <span className="inline-flex items-center gap-2 tabular-nums">
          {memory !== null ? formatBytes(memory) : "—"}
          {usage.memory && (
            <UPlotChart compact className="w-16 shrink-0" height={18} timestamps={usage.memory.timestamps} series={[{ label: "Memory", values: usage.memory.values }]} unit="bytes" label={`Memory over the ${windowWords}`} />
          )}
        </span>
      </Fact>
    </>
  );
}

/** The operator's word on the database (GetManagedDatabase's phase); Coming soon where the control plane does not say. */
function LiveStatus({ database, waking }: { database: ManagedDatabaseState; waking: boolean }) {
  if (waking) {
    return (
      <span title={DATABASE_WAKING.line} data-testid="database-live-status">
        <Status tone="neutral" label={DATABASE_WAKING.status} busy />
      </span>
    );
  }
  if (database.state === "loading") return <span className="inline-block h-4 w-16 animate-pulse rounded-md bg-surface-sunken motion-reduce:animate-none" aria-label="Loading the live status" />;
  if (database.state === "error") return <span className="text-ink-muted" title={database.error.message}>Couldn&apos;t read it</span>;
  if (database.state !== "ready") return <ComingSoon />;
  const status = databaseLiveStatus(database.database);
  return (
    <span title={status.detail || undefined} data-testid="database-live-status">
      <Status tone={status.tone} label={status.label} busy={status.busy} />
    </span>
  );
}

function Fact({ label, title, children }: { label: string; title?: string; children: ReactNode }) {
  return (
    <div className="min-w-0 space-y-1" title={title}>
      <dt className="text-meta text-ink-muted">{label}</dt>
      <dd className="text-ui text-ink">{children}</dd>
    </div>
  );
}

function ComingSoon({ className }: { className?: string }) {
  return <span className={cn("text-ink-muted", className)}>Coming soon</span>;
}
