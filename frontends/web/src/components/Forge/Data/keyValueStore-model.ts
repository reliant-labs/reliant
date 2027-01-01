// Copyright (c) 2026 Reliant Labs

/**
 * A managed key-value store (forge.KeyValueStore on forge.OnHosted: a
 * dedicated Valkey) as DeployService.GetManagedKeyValueStore reports it, in
 * the words its card on the Data page shows. Pure, so the words are tested
 * here.
 *
 *   status    the operator's word on whether it is serving (its phase), as
 *             opposed to the deploy's verdict beside it.
 *   mode      durable (persists every write, refuses writes when full: what a
 *             job queue needs) or cache (persists nothing, evicts).
 *   memory    the billed size, the part the dataset may use (maxmemory), and
 *             what it uses now when the platform has read it.
 *   backups   NONE, ever, in v1. The card states it plainly for both modes.
 */

import { timestampDate } from "@bufbuild/protobuf/wkt";

import { DeploySuspendReason } from "@/gen/controlplane/controlplane/v1/deploy_pb";
import { ManagedKeyValueStoreMode, ManagedKeyValueStorePhase, type ManagedKeyValueStore } from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import { formatAbsoluteTime } from "@/lib/relativeTime";

import { formatBytes } from "../Observability/format";

export interface KeyValueStoreStatus {
  tone: "success" | "warning" | "danger" | "neutral";
  label: string;
  /** Mid-change (provisioning, deleting): the dot is a spinner. */
  busy: boolean;
  /** The hover detail: why it is in its phase, or since when it is ready. */
  detail: string;
}

const PHASES: Record<ManagedKeyValueStorePhase, Omit<KeyValueStoreStatus, "detail">> = {
  [ManagedKeyValueStorePhase.UNSPECIFIED]: { tone: "neutral", label: "Unknown", busy: false },
  [ManagedKeyValueStorePhase.PROVISIONING]: { tone: "neutral", label: "Provisioning", busy: true },
  [ManagedKeyValueStorePhase.READY]: { tone: "success", label: "Ready", busy: false },
  [ManagedKeyValueStorePhase.DEGRADED]: { tone: "warning", label: "Degraded", busy: false },
  [ManagedKeyValueStorePhase.FAILED]: { tone: "danger", label: "Failed", busy: false },
  [ManagedKeyValueStorePhase.DELETING]: { tone: "neutral", label: "Deleting", busy: true },
  [ManagedKeyValueStorePhase.SUSPENDED]: { tone: "neutral", label: "Suspended", busy: false },
};

/** Why a SUSPENDED store is held at zero, as a short label. */
const SUSPENDED: Partial<Record<DeploySuspendReason, Omit<KeyValueStoreStatus, "detail" | "busy">>> = {
  [DeploySuspendReason.OWNER]: { tone: "neutral", label: "Stopped" },
  [DeploySuspendReason.NO_COMPUTE_PLAN]: { tone: "warning", label: "Suspended — billing" },
  [DeploySuspendReason.BILLING_LAPSED]: { tone: "warning", label: "Suspended — billing" },
  [DeploySuspendReason.CLAIMABLE_EXPIRED]: { tone: "neutral", label: "Expired (unclaimed)" },
  [DeploySuspendReason.SLEEPING]: { tone: "neutral", label: "Asleep" },
  [DeploySuspendReason.ORG_SUSPENDED]: { tone: "warning", label: "Suspended — organization" },
};

export function keyValueStoreStatus(store: ManagedKeyValueStore): KeyValueStoreStatus {
  let phase = PHASES[store.phase] ?? PHASES[ManagedKeyValueStorePhase.UNSPECIFIED];
  if (store.phase === ManagedKeyValueStorePhase.SUSPENDED) {
    const reason = SUSPENDED[store.suspendReason];
    if (reason) phase = { ...reason, busy: false };
  }
  const facts: string[] = [];
  if (store.message) facts.push(store.message);
  if (store.phase === ManagedKeyValueStorePhase.READY && store.readyAt) facts.push(`Ready since ${formatAbsoluteTime(timestampDate(store.readyAt).toISOString())}.`);
  if (store.phase === ManagedKeyValueStorePhase.SUSPENDED) {
    facts.push(store.mode === ManagedKeyValueStoreMode.CACHE ? "A cache resumes empty." : "Its volume is kept: it resumes with its data.");
  }
  return { ...phase, detail: facts.join(" ") };
}

export interface KeyValueStoreMode {
  label: string;
  /** One sentence: what the mode promises about the data. */
  detail: string;
}

export function keyValueStoreMode(mode: ManagedKeyValueStoreMode): KeyValueStoreMode {
  if (mode === ManagedKeyValueStoreMode.CACHE) {
    return { label: "Cache", detail: "Persists nothing and evicts the least recently used keys when full. A restart empties it." };
  }
  if (mode === ManagedKeyValueStoreMode.DURABLE) {
    return { label: "Durable", detail: "Writes every change to its volume (fsynced each second) and never evicts: a write past its memory fails instead of dropping a job." };
  }
  return { label: "Unknown", detail: "" };
}

/** "256 MiB", and the dataset's share of it (maxmemory) and its use when reported. */
export function keyValueStoreMemory(store: ManagedKeyValueStore): { size: string; detail: string } {
  const size = `${store.memoryMib} MiB`;
  const max = Number(store.maxMemoryBytes);
  if (!(max > 0)) return { size, detail: "" };
  const used = store.usedMemoryBytes === undefined ? null : Number(store.usedMemoryBytes);
  const detail = used === null ? `Data up to ${formatBytes(max)}` : `${formatBytes(used)} of ${formatBytes(max)} used`;
  return { size, detail };
}

/** The durable store's volume; a cache has none. */
export function keyValueStoreStorage(store: ManagedKeyValueStore): string {
  if (store.mode === ManagedKeyValueStoreMode.CACHE) return "None (cache)";
  return store.storageGib !== undefined && store.storageGib > 0 ? `${store.storageGib} GiB` : "—";
}

/** "Valkey 9.2.1"; just the engine until the version is observed. */
export function keyValueStoreEngine(store: ManagedKeyValueStore): string {
  const engine = store.engine === "" || store.engine === "valkey" ? "Valkey" : store.engine;
  return store.engineVersion ? `${engine} ${store.engineVersion}` : engine;
}

/**
 * The plain backup line. Key-value stores are never backed up; the line says
 * what that means for this store's mode. A server that one day reports
 * backed_up gets no false warning.
 */
export function keyValueStoreBackupLine(store: ManagedKeyValueStore): string | null {
  if (store.backedUp) return null;
  if (store.mode === ManagedKeyValueStoreMode.CACHE) return "Not backed up. A cache keeps nothing across a restart.";
  return "Not backed up. Its data survives restarts on its volume, but a lost volume loses it and nothing can restore an earlier point.";
}

/** The deploy-config line a workload adds to read the store: REDIS_URL, _HOST, _PORT, _USERNAME and _PASSWORD. */
export function keyValueStoreEnvSnippet(name: string): string {
  return `env = forge.key_value_store_env("REDIS", "${name}")`;
}
