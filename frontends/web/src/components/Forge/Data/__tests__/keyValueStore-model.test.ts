// Copyright (c) 2026 Reliant Labs

import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { describe, expect, it } from "vitest";

import { DeploySuspendReason } from "@/gen/controlplane/controlplane/v1/deploy_pb";
import { ManagedKeyValueStoreMode, ManagedKeyValueStorePhase, ManagedKeyValueStoreSchema } from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import type { ForgeHostedWorkload } from "@/services/forge/topology";

import { ENV_ALL } from "../../Console/envScope";
import { keyValueStoreEntries } from "../KeyValueStoreHome";
import {
  keyValueStoreBackupLine,
  keyValueStoreEngine,
  keyValueStoreEnvSnippet,
  keyValueStoreMemory,
  keyValueStoreMode,
  keyValueStoreStatus,
  keyValueStoreStorage,
} from "../keyValueStore-model";

const MiB = 1024n * 1024n;
const durable = (init: Parameters<typeof create<typeof ManagedKeyValueStoreSchema>>[1] = {}) =>
  create(ManagedKeyValueStoreSchema, { name: "queue", mode: ManagedKeyValueStoreMode.DURABLE, memoryMib: 256, maxMemoryBytes: 153n * MiB, storageGib: 1, engine: "valkey", ...init });
const cache = (init: Parameters<typeof create<typeof ManagedKeyValueStoreSchema>>[1] = {}) =>
  create(ManagedKeyValueStoreSchema, { name: "cache", mode: ManagedKeyValueStoreMode.CACHE, memoryMib: 128, maxMemoryBytes: 102n * MiB, engine: "valkey", ...init });

describe("keyValueStoreStatus (a key-value store card's Status)", () => {
  it("says Ready, with since when on hover", () => {
    const status = keyValueStoreStatus(durable({ phase: ManagedKeyValueStorePhase.READY, readyAt: timestampFromMs(Date.parse("2026-11-01T10:00:00Z")) }));
    expect(status).toMatchObject({ tone: "success", label: "Ready", busy: false });
    expect(status.detail).toMatch(/^Ready since .+\.$/);
  });

  it("names a store that is not serving, with the operator's reason", () => {
    expect(keyValueStoreStatus(durable({ phase: ManagedKeyValueStorePhase.DEGRADED, message: "pod not ready" }))).toEqual({
      tone: "warning",
      label: "Degraded",
      busy: false,
      detail: "pod not ready",
    });
    expect(keyValueStoreStatus(durable({ phase: ManagedKeyValueStorePhase.FAILED })).tone).toBe("danger");
    expect(keyValueStoreStatus(durable({ phase: ManagedKeyValueStorePhase.PROVISIONING }))).toMatchObject({ label: "Provisioning", busy: true });
    expect(keyValueStoreStatus(create(ManagedKeyValueStoreSchema, {}))).toMatchObject({ tone: "neutral", label: "Unknown", detail: "" });
  });

  it("says why a suspended store is held, and what it resumes with", () => {
    const stopped = keyValueStoreStatus(durable({ phase: ManagedKeyValueStorePhase.SUSPENDED, suspendReason: DeploySuspendReason.OWNER }));
    expect(stopped).toMatchObject({ tone: "neutral", label: "Stopped" });
    expect(stopped.detail).toBe("Its volume is kept: it resumes with its data.");
    expect(keyValueStoreStatus(cache({ phase: ManagedKeyValueStorePhase.SUSPENDED, suspendReason: DeploySuspendReason.BILLING_LAPSED }))).toMatchObject({
      tone: "warning",
      label: "Suspended — billing",
      detail: "A cache resumes empty.",
    });
    expect(keyValueStoreStatus(durable({ phase: ManagedKeyValueStorePhase.SUSPENDED, suspendReason: DeploySuspendReason.ORG_SUSPENDED }))).toMatchObject({
      tone: "warning",
      label: "Suspended — organization",
    });
    // A server that reports no reason: the phase's own word.
    expect(keyValueStoreStatus(durable({ phase: ManagedKeyValueStorePhase.SUSPENDED })).label).toBe("Suspended");
  });
});

describe("the card's facts", () => {
  it("names the mode and what it promises", () => {
    expect(keyValueStoreMode(ManagedKeyValueStoreMode.DURABLE)).toMatchObject({ label: "Durable" });
    expect(keyValueStoreMode(ManagedKeyValueStoreMode.DURABLE).detail).toMatch(/never evicts/);
    expect(keyValueStoreMode(ManagedKeyValueStoreMode.CACHE).detail).toMatch(/A restart empties it/);
    expect(keyValueStoreMode(ManagedKeyValueStoreMode.UNSPECIFIED).label).toBe("Unknown");
  });

  it("shows the billed memory, the dataset's share, and its use only when reported", () => {
    expect(keyValueStoreMemory(durable())).toEqual({ size: "256 MiB", detail: "Data up to 153 MB" });
    expect(keyValueStoreMemory(durable({ usedMemoryBytes: 38n * MiB }))).toEqual({ size: "256 MiB", detail: "38 MB of 153 MB used" });
    // Zero used is a measurement, not "unknown".
    expect(keyValueStoreMemory(durable({ usedMemoryBytes: 0n })).detail).toBe("0 B of 153 MB used");
    expect(keyValueStoreMemory(durable({ maxMemoryBytes: 0n }))).toEqual({ size: "256 MiB", detail: "" });
  });

  it("gives a durable store's volume, and none for a cache", () => {
    expect(keyValueStoreStorage(durable())).toBe("1 GiB");
    expect(keyValueStoreStorage(durable({ storageGib: undefined }))).toBe("—");
    expect(keyValueStoreStorage(cache())).toBe("None (cache)");
  });

  it("names the engine, with its version once observed", () => {
    expect(keyValueStoreEngine(durable({ engineVersion: "9.2.1" }))).toBe("Valkey 9.2.1");
    expect(keyValueStoreEngine(durable())).toBe("Valkey");
  });

  it("says plainly that a store is not backed up, for its mode", () => {
    expect(keyValueStoreBackupLine(durable())).toMatch(/^Not backed up\. .*a lost volume loses it/);
    expect(keyValueStoreBackupLine(cache())).toBe("Not backed up. A cache keeps nothing across a restart.");
    expect(keyValueStoreBackupLine(durable({ backedUp: true }))).toBeNull();
  });

  it("gives the deploy-config line that reads the store", () => {
    expect(keyValueStoreEnvSnippet("queue")).toBe('env = forge.key_value_store_env("REDIS", "queue")');
  });
});

describe("keyValueStoreEntries (Data's key-value stores)", () => {
  const hosted = new Map<string, Map<string, ForgeHostedWorkload>>([
    ["staging", new Map([["queue", { name: "queue", tier: "key_value_store", verdict: "converging" } as ForgeHostedWorkload]])],
    [
      "prod",
      new Map([
        ["queue", { name: "queue", tier: "key_value_store", verdict: "converged" } as ForgeHostedWorkload],
        ["db", { name: "db", tier: "database", verdict: "converged" } as ForgeHostedWorkload],
        ["api", { name: "api", tier: "backend", verdict: "converged" } as ForgeHostedWorkload],
      ]),
    ],
  ]);

  it("lists every environment's stores, prod first, and only stores", () => {
    const entries = keyValueStoreEntries(hosted, ENV_ALL);
    expect(entries.map((e) => `${e.envName}/${e.name}`)).toEqual(["prod/queue", "staging/queue"]);
    expect(entries[0]!.verdict.label).toBe("Provisioned");
  });

  it("keeps the scoped environment's only", () => {
    expect(keyValueStoreEntries(hosted, "staging").map((e) => e.envName)).toEqual(["staging"]);
    expect(keyValueStoreEntries(hosted, "dev")).toEqual([]);
  });
});
