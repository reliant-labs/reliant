// Copyright (c) 2026 Reliant Labs

/**
 * The Data page's key-value stores, beside the databases (DatabaseHome): each
 * managed key-value store in scope (forge.KeyValueStore on forge.OnHosted, a
 * dedicated Valkey the platform runs), read-only.
 *
 *   deploy     GetStatus's verdict for the store's deployment row (tier
 *              key_value_store): whether the deploy created it and keeps it in
 *              step.
 *   status     GetManagedKeyValueStore's phase (keyValueStore-model.ts): the
 *              operator's word on whether it is serving.
 *   mode, memory, storage, engine   from the same answer.
 *   backups    none, ever, in v1: the card says so in one plain line.
 *   connect    the deploy-config line a workload adds to read it.
 *
 * An environment with no store shows nothing here: stores are opt-in, and the
 * databases' empty state already speaks for the page.
 */

import { useMemo, type ReactNode } from "react";
import { KeyRound } from "lucide-react";

import Status, { type StatusTone } from "@/components/forge-ui/status";
import { ManagedKeyValueStorePhase } from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import Tag from "@/components/forge-ui/tag";
import { useAppSet } from "@/hooks/appSet";
import type { ForgeHostedWorkload } from "@/services/forge/topology";

import { CopyCommand } from "../Ml/Recommendations/CopyCommand";
import { useForgeConsole } from "../Console/consoleContext";
import { ENV_ALL } from "../Console/envScope";
import { useAppLiveState } from "../LiveState/useAppLiveState";
import { verdictStatus } from "../Services/servicesModel";
import {
  keyValueStoreBackupLine,
  keyValueStoreEngine,
  keyValueStoreEnvSnippet,
  keyValueStoreMemory,
  keyValueStoreMode,
  keyValueStoreStatus,
  keyValueStoreStorage,
} from "./keyValueStore-model";
import { setLabels, useMemberHosted } from "./memberHosted";
import { useManagedKeyValueStore, type ManagedKeyValueStoreState } from "./useManagedKeyValueStore";

/** The deployment tier GetStatus reports a hosted key-value store under. */
export const KEY_VALUE_STORE_TIER = "key_value_store";

export interface KeyValueStoreEntry {
  name: string;
  envName: string;
  verdict: { tone: StatusTone; label: string };
  reason: string;
  /** Over a set (hooks/appSet.tsx): the member app it is read in. Undefined for one app's. */
  app?: string;
  /** Over a set: the name shown, `app/name` where two members use it. Else `name`. */
  label?: string;
}

/** The key-value stores in scope, prod first, from the hosted deployments by environment. */
export function keyValueStoreEntries(hosted: ReadonlyMap<string, ReadonlyMap<string, ForgeHostedWorkload>>, env: string): KeyValueStoreEntry[] {
  const out: KeyValueStoreEntry[] = [];
  for (const [envName, byName] of hosted) {
    if (env !== ENV_ALL && envName !== env) continue;
    for (const deployment of byName.values()) {
      if (deployment.tier !== KEY_VALUE_STORE_TIER || !deployment.name) continue;
      const verdict = verdictStatus(deployment);
      out.push({
        name: deployment.name,
        envName,
        verdict: { tone: verdict.tone, label: verdict.label === "Live" ? "Provisioned" : verdict.label },
        reason: deployment.verdict_reason ?? "",
      });
    }
  }
  return out.sort((a, b) => Number(b.envName === "prod") - Number(a.envName === "prod") || a.envName.localeCompare(b.envName) || a.name.localeCompare(b.name));
}

/** The key-value stores in the console's scope (over a set, every member's), and whether they are still loading. */
export function useKeyValueStoreEntries(): { entries: KeyValueStoreEntry[]; loading: boolean; orgId: string | null } {
  const { forgeProject, env } = useForgeConsole();
  const live = useAppLiveState(forgeProject, env, "24h");
  // Over a set, each member's stores, read in its own app (Data/memberHosted.ts).
  const set = useAppSet();
  const members = useMemberHosted(live);
  const entries = useMemo(() => {
    if (!set || !members) return keyValueStoreEntries(live.hosted, env);
    const all = members.flatMap((member) => keyValueStoreEntries(member.hosted, env).map((entry) => ({ ...entry, app: member.app })));
    return setLabels(all).sort(
      (a, b) => Number(b.envName === "prod") - Number(a.envName === "prod") || a.envName.localeCompare(b.envName) || a.label.localeCompare(b.label)
    );
  }, [set, members, live.hosted, env]);
  return { entries, loading: live.envsLoading || live.hostedLoading, orgId: live.orgId };
}

/** The cards of `shown`: the store the page's switcher chose, in each environment in scope. */
export function KeyValueStoreCards({ shown, orgId }: { shown: readonly KeyValueStoreEntry[]; orgId: string | null }) {
  const { forgeProject } = useForgeConsole();
  if (shown.length === 0) return null;
  return (
    <section className="space-y-3" aria-label="Key-value stores" data-testid="data-key-value-stores">
      {shown.map((entry) => (
        <KeyValueStoreCard key={`${entry.envName}/${entry.label ?? entry.name}`} entry={entry} orgId={orgId} app={entry.app ?? forgeProject} />
      ))}
    </section>
  );
}

function KeyValueStoreCard({ entry, orgId, app }: { entry: KeyValueStoreEntry; orgId: string | null; app: string }) {
  const read = useManagedKeyValueStore({ orgId, project: app, environment: entry.envName, keyValueStore: entry.name });
  const store = read.state === "ready" ? read.store : null;
  const mode = store ? keyValueStoreMode(store.mode) : null;
  const memory = store ? keyValueStoreMemory(store) : null;
  const backupLine = store ? keyValueStoreBackupLine(store) : null;
  return (
    <div className="rounded-xl border border-border bg-surface p-4" data-testid={`data-kvs-${entry.envName}-${entry.label ?? entry.name}`}>
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <KeyRound className="size-4 text-ink-muted" aria-hidden="true" />
        <h2 className="text-section text-ink">{entry.label ?? entry.name}</h2>
        <span className="text-meta text-ink-muted">Key-value store</span>
        <Tag>{entry.envName}</Tag>
      </div>
      <dl className="mt-4 grid grid-cols-2 gap-x-6 gap-y-4 lg:grid-cols-6">
        <Fact label="Deploy" title={entry.reason || "The deploy created it and keeps it in step with the release."}>
          <Status tone={entry.verdict.tone} label={entry.verdict.label} />
        </Fact>
        <Fact label="Live status">
          <LiveStatus read={read} />
        </Fact>
        <Fact label="Mode" title={mode?.detail || undefined}>
          <span data-testid="kvs-mode">{mode?.label ?? <Unknown read={read} />}</span>
        </Fact>
        <Fact label="Memory">
          {memory ? (
            <span className="flex flex-col" data-testid="kvs-memory">
              <span className="tabular-nums">{memory.size}</span>
              {memory.detail && <span className="text-meta tabular-nums text-ink-muted">{memory.detail}</span>}
            </span>
          ) : (
            <Unknown read={read} />
          )}
        </Fact>
        <Fact label="Storage">{store ? <span className="tabular-nums" data-testid="kvs-storage">{keyValueStoreStorage(store)}</span> : <Unknown read={read} />}</Fact>
        <Fact label="Engine">{store ? <span data-testid="kvs-engine">{keyValueStoreEngine(store)}</span> : <Unknown read={read} />}</Fact>
      </dl>
      {store && store.message && (store.phase === ManagedKeyValueStorePhase.DEGRADED || store.phase === ManagedKeyValueStorePhase.FAILED) && (
        <p className="mt-4 text-meta text-ink-muted" data-testid="kvs-message">
          Platform says: {store.message}
        </p>
      )}
      {backupLine && (
        <p className="mt-4 text-ui text-ink" data-testid="kvs-backups">
          {backupLine}
        </p>
      )}
      {read.state !== "ready" && read.state !== "loading" && (
        <p className="mt-4 text-meta text-ink-muted" data-testid="kvs-unreported">
          The platform does not report this store&apos;s status, size or mode here yet. They will show once it does.
        </p>
      )}
      <div className="mt-4 max-w-[var(--form-max)] space-y-1">
        <CopyCommand command={keyValueStoreEnvSnippet(entry.name)} label="Connect from a workload" testId="kvs-connect" />
        <p className="text-meta text-ink-muted">Add it to the workload in the deploy config: the workload gets REDIS_URL, REDIS_HOST, REDIS_PORT, REDIS_USERNAME and REDIS_PASSWORD.</p>
      </div>
    </div>
  );
}

/** The operator's word on the store (its phase); the deploy's word stays beside it. */
function LiveStatus({ read }: { read: ManagedKeyValueStoreState }) {
  if (read.state === "loading") return <span className="inline-block h-4 w-16 animate-pulse rounded-md bg-surface-sunken motion-reduce:animate-none" aria-label="Loading the live status" />;
  if (read.state === "error") return <span className="text-ink-muted" title={read.error.message}>Couldn&apos;t read it</span>;
  if (read.state !== "ready") return <span className="text-ink-muted">Not reported</span>;
  const status = keyValueStoreStatus(read.store);
  return (
    <span title={status.detail || undefined} data-testid="kvs-live-status">
      <Status tone={status.tone} label={status.label} busy={status.busy} />
    </span>
  );
}

function Unknown({ read }: { read: ManagedKeyValueStoreState }) {
  if (read.state === "loading") return <span className="inline-block h-4 w-12 animate-pulse rounded-md bg-surface-sunken motion-reduce:animate-none" aria-hidden="true" />;
  return <span className="text-ink-muted">—</span>;
}

function Fact({ label, title, children }: { label: string; title?: string; children: ReactNode }) {
  return (
    <div className="min-w-0 space-y-1" title={title}>
      <dt className="text-meta text-ink-muted">{label}</dt>
      <dd className="text-ui text-ink">{children}</dd>
    </div>
  );
}
