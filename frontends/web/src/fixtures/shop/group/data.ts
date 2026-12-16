// Copyright (c) 2026 Reliant Labs

/**
 * The group world's data story (fixtures/shop/groupWorld.ts): per-app
 * tweaks (multiApp.ts groupTweak, registered when this module loads) and
 * overlays for reads the multi-app scenario does not route (`overlays`).
 * Both worlds load it: one app (shop, all its services) and the split group.
 *
 * Each app's databases and key-value stores (DATA), in every environment:
 *
 *   shop      Postgres `shop` and `sessions`, key-value store `cache`
 *   billing   Postgres `ledger`, key-value store `cache`
 *   search    Postgres `catalog`
 *
 * so shop alone already has several (the Data page's switcher), and the group
 * has every app's, with the one name two apps use, `cache`, shown `app/cache`.
 * Each is a deployment in GetStatus, browsable (ListBrowsableDatabases), and
 * reported by GetManagedDatabase / GetManagedKeyValueStore. Every database
 * reads as the shop sample's tables.
 */

import { clone, create, type DescMethod, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";

import { DeployTier } from "@/gen/controlplane/controlplane/v1/deploy_pb";
import { AppDatabaseService, BrowsableDatabaseSchema, type ListBrowsableDatabasesResponse } from "@/gen/controlplane/services/app_database/v1/app_database_pb";
import {
  DeploymentStatusSchema,
  DeployService,
  ManagedDatabaseBackupKind,
  ManagedDatabaseBackupStatus,
  ManagedDatabaseOrigin,
  ManagedDatabasePhase,
  ManagedKeyValueStoreMode,
  ManagedKeyValueStorePhase,
  type GetDeploymentStatusResponse,
  type ManagedDatabaseSchema,
  type ManagedKeyValueStoreSchema,
} from "@/gen/controlplane/services/deploy/v1/deploy_pb";

import { answering } from "../../overlay";
import { defineFixturePack, type FixturePack } from "../../transport";
import { serve } from "../handlers/serve";
import { GROUP_APPS, groupTweak, multiAppScenario, type GroupApp } from "../multiApp";
import { demoNow, MINUTE } from "../shopStory";

const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;
const MiB = 1024 * 1024;

/** Each app's managed Postgres databases and key-value stores (module comment). */
export const DATA: Readonly<Record<string, { postgres: readonly string[]; stores: readonly string[] }>> = {
  shop: { postgres: ["shop", "sessions"], stores: ["cache"] },
  billing: { postgres: ["ledger"], stores: ["cache"] },
  search: { postgres: ["catalog"], stores: [] },
};

/** The name the shop sample answers every database read by. */
const SAMPLE = "shop";

const ago = (ms: number) => timestampFromMs(demoNow() - ms);
const appOf = (name: string) => GROUP_APPS.find((app) => app.app === name);
/** `billing_env-prod` → `prod`. */
const envNameOf = (app: GroupApp, environmentId: string) => environmentId.slice(environmentId.startsWith(app.prefix) ? app.prefix.length : 0).replace(/^env-/, "");

/** `status` with a data deployment named `name` beside the app's workloads (once: answers can be reused). */
function pushDataRow(app: GroupApp, status: GetDeploymentStatusResponse, name: string, tier: DeployTier, replicas: number): void {
  const row = status.deployments[0];
  if (!row?.deployment || status.deployments.some((d) => d.deployment?.name === name && d.deployment.tier === tier)) return;
  const env = envNameOf(app, row.deployment.environmentId);
  const added = clone(DeploymentStatusSchema, row);
  Object.assign(added.deployment!, { id: `${app.prefix}dep-${env}-${name}`, name, tier, artifact: "" });
  if (added.deployment!.observed) Object.assign(added.deployment!.observed, { replicas, imageDigest: "", url: "", domains: [] });
  added.desiredDigest = "";
  status.deployments.push(added);
}

groupTweak(DeployService, "GetStatus", (app, answer) => {
  const status = answer as GetDeploymentStatusResponse;
  const env = envNameOf(app, status.deployments[0]?.deployment?.environmentId ?? "");
  for (const name of DATA[app.app]?.postgres ?? []) pushDataRow(app, status, name, DeployTier.DATABASE, env === "prod" ? 2 : 1);
  for (const name of DATA[app.app]?.stores ?? []) pushDataRow(app, status, name, DeployTier.KEY_VALUE_STORE, 1);
  return answer;
});

// The browser lists the app's databases where the sample lists its one `shop`.
groupTweak(AppDatabaseService, "ListBrowsableDatabases", (app, answer) => {
  const res = answer as ListBrowsableDatabasesResponse;
  const sample = res.databases[0];
  if (!sample) return answer;
  res.databases = (DATA[app.app]?.postgres ?? []).map((name) => Object.assign(clone(BrowsableDatabaseSchema, sample), { name }));
  return answer;
});

type Db = MessageInitShape<typeof ManagedDatabaseSchema>;
type Store = MessageInitShape<typeof ManagedKeyValueStoreSchema>;

/** A database as GetManagedDatabase reports it: ready, nightly backups outside dev. */
function managedDatabase(app: GroupApp, env: string, name: string): Db {
  const nightly = (day: number) => day * DAY + 9 * HOUR;
  const days = env === "prod" ? 7 : 3;
  const recentBackups = env === "dev" ? [] : Array.from({ length: days }, (_, i) => ({ at: ago(nightly(i)), status: ManagedDatabaseBackupStatus.COMPLETED, kind: i === days - 1 ? ManagedDatabaseBackupKind.FIRST : ManagedDatabaseBackupKind.SCHEDULED, sizeBytes: BigInt(120_000_000 + i * 1_800_000) }));
  return {
    name,
    environmentId: `${app.prefix}env-${env}`,
    deploymentId: `${app.prefix}dep-${env}-${name}`,
    phase: ManagedDatabasePhase.READY,
    readyAt: ago(30 * DAY),
    tier: env === "prod" ? "high-availability" : "single-instance",
    instances: env === "prod" ? 2 : 1,
    storageGibBound: env === "prod" ? 20 : 5,
    postgresVersion: "16",
    origin: ManagedDatabaseOrigin.BUNDLE,
    ...(env === "dev"
      ? {}
      : {
          lastBackup: recentBackups[0],
          recentBackups,
          nextBackupAt: ago(nightly(0) - DAY),
          backupRetentionDays: 7,
          effectiveRetentionDays: 7,
          earliestRestorableTime: ago(nightly(days - 1)),
          walArchivingHealthy: true,
        }),
  };
}

/** A key-value store as GetManagedKeyValueStore reports it: a ready cache. */
function managedStore(app: GroupApp, env: string, name: string): Store {
  const mib = env === "prod" ? 512 : 128;
  return {
    name,
    environmentId: `${app.prefix}env-${env}`,
    deploymentId: `${app.prefix}dep-${env}-${name}`,
    phase: ManagedKeyValueStorePhase.READY,
    readyAt: ago(9 * DAY),
    mode: ManagedKeyValueStoreMode.CACHE,
    memoryMib: mib,
    maxMemoryBytes: BigInt(Math.floor((mib * 80) / 100) * MiB),
    engine: "valkey",
    engineVersion: "9.2.1",
    deletionPolicy: "delete",
    backedUp: false,
    usedMemoryBytes: BigInt(Math.floor(mib * 0.72) * MiB),
  };
}

export function overlays({ split }: { split: boolean }): FixturePack[] {
  // The multi-app scenario's own handler for a method: what the world answers under this overlay.
  let handlers: Record<string, (req: unknown) => unknown> | undefined;
  const below = (method: DescMethod, request: unknown) => {
    handlers ??= multiAppScenario(undefined, undefined, { split }).handlers as unknown as Record<string, (req: unknown) => unknown>;
    return handlers[`${method.parent.typeName}/${method.name}`]!(request);
  };
  return [
    defineFixturePack({
      name: "group-world-data",
      scenario: {
        ...serve(DeployService, {
          getManagedDatabase: (req) => {
            const app = appOf(req.project);
            return { database: app && DATA[app.app]?.postgres.includes(req.database) ? managedDatabase(app, req.environment, req.database) : undefined };
          },
          getManagedKeyValueStore: (req) => {
            const app = appOf(req.project);
            return { keyValueStore: app && DATA[app.app]?.stores.includes(req.keyValueStore) ? managedStore(app, req.environment, req.keyValueStore) : undefined };
          },
        }),
      },
    }),
    // Every database is read as the sample's `shop`, by the multi-app scenario (each app's own environment).
    answering("group-world-data.tables", [AppDatabaseService.method.describeDatabase, AppDatabaseService.method.browseTable], async (method, request) => {
      const { database } = request as { database: string };
      const sample = Object.assign(clone(method.input, request as never), { database: SAMPLE });
      const answer = create(method.output, (await below(method, sample)) as never) as unknown as { database: string };
      answer.database = database;
      return answer;
    }),
  ];
}
