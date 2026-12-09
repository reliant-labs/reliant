// Copyright (c) 2026 Reliant Labs

/**
 * shop's managed key-value stores on the Data page, beside its `shop`
 * database (/forge-pane-preview?scenario=key-value-stores&path=/forge/p/shop/data):
 * two forge.KeyValueStore declarations on forge.OnHosted, as hosted
 * deployments of tier KEY_VALUE_STORE in every environment's status, and as
 * DeployService.GetManagedKeyValueStore reports them.
 *
 *   queue  durable (the job queue): 256 MiB, a 1 GiB volume. prod and
 *          staging ready; dev stopped by its owner (its volume kept).
 *   cache  cache: 512 MiB in prod, 128 MiB elsewhere, no volume.
 *
 *   key-value-stores            the stores as above, the database healthy.
 *   key-value-stores-degraded   prod's queue stopped serving: its pod is
 *                               crash looping, the operator says why.
 *   key-value-stores-older-cp   a control plane without
 *                               GetManagedKeyValueStore: the card keeps what
 *                               the deploy knows.
 *
 * An overlay, not the pack's story, for the reason ./databases.ts gives: a
 * new deployment in GetStatus moves every surface that lists deployments.
 */

import { type MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Code } from "@connectrpc/connect";

import { DeploySuspendReason, DeployTier } from "@/gen/controlplane/controlplane/v1/deploy_pb";
import {
  DeployService,
  ManagedKeyValueStoreMode,
  ManagedKeyValueStorePhase,
  type GetManagedKeyValueStoreRequest,
  type ManagedKeyValueStoreSchema,
} from "@/gen/controlplane/services/deploy/v1/deploy_pb";

import { answering, failing, refining } from "../../overlay";
import type { FixturePack } from "../../transport";
import { consoleScenarioHandlers } from "../handlers/console";
import { DEMO_PROJECT } from "../handlers/scope";
import { demoNow, MINUTE } from "../shopStory";
import { answeringShopDatabase, pushDataRow, pushShopDatabase } from "./databases";

const deploy = DeployService.method;
const DAY = 24 * 60 * MINUTE;
const MiB = 1024 * 1024;

type Store = MessageInitShape<typeof ManagedKeyValueStoreSchema>;
type Variant = "healthy" | "degraded";

const ago = (ms: number) => timestampFromMs(demoNow() - ms);

/** Valkey's maxmemory for a size: 60% of the pod for a durable store, 80% for a cache (forge Sizing). */
const maxMemory = (mib: number, durable: boolean) => BigInt(Math.floor((mib * (durable ? 60 : 80)) / 100) * MiB);

function queue(env: string, variant: Variant): Store {
  const store: Store = {
    name: "queue",
    environmentId: `env-${env}`,
    deploymentId: `dep-${env}-queue`,
    phase: ManagedKeyValueStorePhase.READY,
    readyAt: ago(21 * DAY),
    mode: ManagedKeyValueStoreMode.DURABLE,
    memoryMib: 256,
    maxMemoryBytes: maxMemory(256, true),
    storageGib: 1,
    engine: "valkey",
    engineVersion: "9.2.1",
    deletionPolicy: "retain",
    persistence: { aofEnabled: true, lastSnapshotAt: ago(4 * MINUTE), lastSnapshotOk: true, lastAofRewriteOk: true, lastError: "" },
    backedUp: false,
    usedMemoryBytes: BigInt((env === "prod" ? 38 : 6) * MiB),
  };
  if (env === "dev") {
    return { ...store, phase: ManagedKeyValueStorePhase.SUSPENDED, suspendReason: DeploySuspendReason.OWNER, message: "Stopped by its owner.", usedMemoryBytes: undefined };
  }
  if (env === "prod" && variant === "degraded") {
    return {
      ...store,
      phase: ManagedKeyValueStorePhase.DEGRADED,
      message: "waiting for the key-value store's pod to be ready: container valkey is in CrashLoopBackOff (OOMKilled)",
      usedMemoryBytes: undefined,
    };
  }
  return store;
}

function cache(env: string): Store {
  const mib = env === "prod" ? 512 : 128;
  return {
    name: "cache",
    environmentId: `env-${env}`,
    deploymentId: `dep-${env}-cache`,
    phase: ManagedKeyValueStorePhase.READY,
    readyAt: ago(9 * DAY),
    mode: ManagedKeyValueStoreMode.CACHE,
    memoryMib: mib,
    maxMemoryBytes: maxMemory(mib, false),
    engine: "valkey",
    engineVersion: "9.2.1",
    deletionPolicy: "delete",
    backedUp: false,
    usedMemoryBytes: BigInt(Math.floor(mib * 0.72) * MiB),
  };
}

/** Every environment's status lists the `shop` database and the two stores beside the app's workloads. */
const deployed = (name: string) =>
  refining(`${name}.status`, deploy.getStatus, consoleScenarioHandlers(), (status) => {
    pushShopDatabase(status);
    pushDataRow(status, "queue", DeployTier.KEY_VALUE_STORE, (env) => (env === "dev" ? 0 : 1));
    pushDataRow(status, "cache", DeployTier.KEY_VALUE_STORE, () => 1);
  });

function stores(name: string, variant: Variant): FixturePack[] {
  return [
    deployed(name),
    answeringShopDatabase(name, "healthy"),
    answering(`${name}.managed-key-value-store`, deploy.getManagedKeyValueStore, (_method, request) => {
      const { project, environment, keyValueStore } = request as GetManagedKeyValueStoreRequest;
      if (project !== DEMO_PROJECT) return {};
      if (keyValueStore === "queue") return { keyValueStore: queue(environment, variant) };
      if (keyValueStore === "cache") return { keyValueStore: cache(environment) };
      return {};
    }),
  ];
}

export const keyValueStoreOverlays = {
  "key-value-stores": stores("console.key-value-stores", "healthy"),
  "key-value-stores-degraded": stores("console.key-value-stores-degraded", "degraded"),
  "key-value-stores-older-cp": [
    deployed("console.key-value-stores-older-cp"),
    answeringShopDatabase("console.key-value-stores-older-cp", "healthy"),
    failing("console.key-value-stores-older-cp.managed-key-value-store", deploy.getManagedKeyValueStore, Code.Unimplemented),
  ],
} satisfies Record<string, FixturePack | readonly FixturePack[]>;
