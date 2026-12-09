// Copyright (c) 2026 Reliant Labs

/**
 * shop's managed Postgres on the Data page's database cards
 * (/forge-pane-preview?scenario=databases&path=/forge/p/shop/data): the
 * `shop` database the data browser already lists (handlers/inventory.ts), as
 * a hosted deployment in every environment's status, and its live status and
 * backups as DeployService.GetManagedDatabase reports them.
 *
 * An overlay, not the pack's story: adding a deployment to GetStatus moves
 * every surface that lists deployments (Overview, Services, the visual
 * baselines), so the cards are a named state until the story takes the
 * database on for good.
 *
 *   databases                prod: a week of nightly backups, restorable
 *                            across its whole 7-day retention; staging: 3 of
 *                            7 days reached; dev: not backed up.
 *   databases-no-backup      just created: its first base backup is due.
 *   databases-not-archiving  prod's WAL archiving stopped (a bucket
 *                            permission), the newest backup failed.
 *   databases-restore        prod's backups with three restored copies of
 *                            `shop` (ready, restoring, failed), and the
 *                            Restore dialog's answers: the first restore or
 *                            discard asks for a step-up (any code works),
 *                            then it is accepted.
 */

import { clone, type MessageInitShape, type MessageShape } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";

import { DeployTier } from "@/gen/controlplane/controlplane/v1/deploy_pb";
import {
  DatabaseRestoreState,
  DeploymentStatusSchema,
  DeployService,
  type DatabaseRestoreSchema,
  type DiscardRestoredDatabaseRequest,
  type ExtendRestoredDatabaseRequest,
  type GetDeploymentStatusResponseSchema,
  ManagedDatabaseBackupKind,
  ManagedDatabaseBackupStatus,
  ManagedDatabaseOrigin,
  ManagedDatabasePhase,
  type GetManagedDatabaseRequest,
  type ManagedDatabaseSchema,
  type RestoreManagedDatabaseRequest,
} from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import { SecretStoreService } from "@/gen/controlplane/services/secret_store/v1/secret_store_pb";

import { answering, refining } from "../../overlay";
import type { FixturePack } from "../../transport";
import { consoleScenarioHandlers } from "../handlers/console";
import { DEMO_ENVS, DEMO_PROJECT } from "../handlers/scope";
import { demoNow, MINUTE } from "../shopStory";

const deploy = DeployService.method;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;
/** The database's declared name: the one the data browser lists. */
const NAME = "shop";

type Db = MessageInitShape<typeof ManagedDatabaseSchema>;
export type Variant = "healthy" | "no-backup" | "not-archiving";

const ago = (ms: number) => timestampFromMs(demoNow() - ms);
/** The nightly run's time on day `daysAgo`: 03:00-ish, so the history reads as a schedule. */
const nightly = (daysAgo: number) => daysAgo * DAY + 9 * HOUR + 12 * MINUTE;

function completed(msAgo: number, kind = ManagedDatabaseBackupKind.SCHEDULED, sizeBytes = 412_000_000n) {
  return { at: ago(msAgo), status: ManagedDatabaseBackupStatus.COMPLETED, kind, sizeBytes };
}

/** A week of nightly base backups, newest first, the oldest the database's first. */
function history(days: number, sizeOf = (day: number) => BigInt(398_000_000 + (days - day) * 2_400_000)) {
  return Array.from({ length: days }, (_, i) => completed(nightly(i), i === days - 1 ? ManagedDatabaseBackupKind.FIRST : ManagedDatabaseBackupKind.SCHEDULED, sizeOf(i)));
}

function base(env: string) {
  return {
    name: NAME,
    environmentId: `env-${env}`,
    deploymentId: `dep-${env}-${NAME}`,
    phase: ManagedDatabasePhase.READY,
    readyAt: ago(40 * DAY),
    tier: env === "prod" ? "high-availability" : "single-instance",
    instances: env === "prod" ? 2 : 1,
    storageGibBound: env === "prod" ? 20 : 5,
    postgresVersion: "16",
    origin: ManagedDatabaseOrigin.BUNDLE,
  };
}

function managedDatabase(env: string, variant: Variant): Db {
  const db = base(env);
  // dev backs nothing up: the platform reports no backup facts at all.
  if (env === "dev") return db;
  const nextBackupAt = ago(nightly(0) - DAY);
  if (variant === "no-backup") {
    // Ready three minutes ago; its first base backup is due in two.
    return { ...db, readyAt: ago(3 * MINUTE), nextBackupAt: ago(-2 * MINUTE), backupRetentionDays: 7, effectiveRetentionDays: 7, walArchivingHealthy: true };
  }
  const days = env === "prod" ? 8 : 3;
  const recentBackups = history(days);
  const healthy = {
    ...db,
    lastBackup: recentBackups[0],
    recentBackups,
    nextBackupAt,
    backupRetentionDays: 7,
    effectiveRetentionDays: 7,
    earliestRestorableTime: ago(env === "prod" ? 7 * DAY : nightly(days - 1)),
    walArchivingHealthy: true,
    // Measured every 6 hours: a week of base backups plus WAL.
    backupBytes: env === "prod" ? 3_412_000_000n : 1_208_000_000n,
    backupBytesMeasuredAt: ago(2 * HOUR + 14 * MINUTE),
  };
  if (variant === "healthy" || env !== "prod") return healthy;
  const error = "AccessDenied: backup-writer lacks storage.objects.create on the backup bucket";
  const failed = { at: ago(nightly(0)), status: ManagedDatabaseBackupStatus.FAILED, kind: ManagedDatabaseBackupKind.SCHEDULED, error };
  return { ...healthy, lastBackup: failed, recentBackups: [failed, ...recentBackups.slice(1)], walArchivingHealthy: false, lastBackupError: error };
}

/**
 * A copy of the environment's first deployment row in `status`, renamed and
 * re-tiered as a data deployment with no image (a database, a key-value
 * store), pushed beside the app's workloads. Shared with ./keyValueStores.ts.
 */
export function pushDataRow(status: MessageShape<typeof GetDeploymentStatusResponseSchema>, name: string, tier: DeployTier, replicas: (env: string) => number): void {
  const row = status.deployments[0];
  if (!row?.deployment) return;
  const env = DEMO_ENVS.find((candidate) => candidate.id === row.deployment!.environmentId)?.name;
  if (!env) return;
  const added = clone(DeploymentStatusSchema, row);
  Object.assign(added.deployment!, { id: `dep-${env}-${name}`, name, tier, artifact: "" });
  if (added.deployment!.observed) Object.assign(added.deployment!.observed, { replicas: replicas(env), imageDigest: "", url: "", domains: [] });
  added.desiredDigest = "";
  status.deployments.push(added);
}

/** Every environment's status lists its `shop` database beside the app's workloads. */
export function pushShopDatabase(status: MessageShape<typeof GetDeploymentStatusResponseSchema>): void {
  pushDataRow(status, NAME, DeployTier.DATABASE, (env) => (env === "prod" ? 2 : 1));
}

const deployed = (name: string) => refining(`${name}.status`, deploy.getStatus, consoleScenarioHandlers(), pushShopDatabase);

/** GetManagedDatabase's answer for the `shop` database in every environment. */
export function answeringShopDatabase(name: string, variant: Variant, adjust?: (env: string, db: Db) => Db): FixturePack {
  return answering(`${name}.managed-database`, deploy.getManagedDatabase, (_method, request) => {
    const { project, environment, database } = request as GetManagedDatabaseRequest;
    if (project !== DEMO_PROJECT || (database !== "" && database !== NAME)) return {};
    const db = managedDatabase(environment, variant);
    return { database: adjust ? adjust(environment, db) : db };
  });
}

function databases(name: string, variant: Variant): FixturePack[] {
  return [deployed(name), answeringShopDatabase(name, variant)];
}

// ── Restoring (R-2) ─────────────────────────────────────────────────────────

type Restore = MessageInitShape<typeof DatabaseRestoreSchema>;

function adoptSnippet(target: string, pointInTimeMsAgo: number | null): string {
  const pit = pointInTimeMsAgo === null ? "" : `            pointInTime = "${new Date(demoNow() - pointInTimeMsAgo).toISOString().replace(/\.\d{3}Z$/, "Z")}"\n`;
  return `forge.ManagedDatabase {\n    name = "${target}"\n    spec = {\n        storageGiB = 20\n        restore = {\n            sourceDatabase = "${NAME}"\n${pit}        }\n    }\n}\n`;
}

/** prod's restored copies of `shop`: one ready to adopt, one being made, one that failed. */
function prodRestores(): Restore[] {
  const created = (msAgo: number) => ({ createdAt: ago(msAgo), latestExpiresAt: ago(msAgo - 60 * DAY) });
  return [
    {
      id: "restore-3",
      environmentId: "env-prod",
      sourceDatabase: NAME,
      targetDatabase: "shop-restore-202612091340",
      state: DatabaseRestoreState.RESTORING,
      ...created(4 * MINUTE),
    },
    {
      id: "restore-2",
      environmentId: "env-prod",
      sourceDatabase: NAME,
      targetDatabase: "shop-before-migration",
      pointInTime: ago(DAY + 3 * HOUR),
      state: DatabaseRestoreState.READY,
      ...created(20 * HOUR),
      readyAt: ago(20 * HOUR - 6 * MINUTE),
      expiresAt: ago(20 * HOUR - 6 * MINUTE - 14 * DAY),
      adoptSnippet: adoptSnippet("shop-before-migration", DAY + 3 * HOUR),
      deploymentId: "dep-prod-shop-before-migration",
    },
    {
      id: "restore-1",
      environmentId: "env-prod",
      sourceDatabase: NAME,
      targetDatabase: "shop-restore-202612061015",
      pointInTime: ago(9 * DAY),
      state: DatabaseRestoreState.FAILED,
      failureReason: `no backup of shop covers ${new Date(demoNow() - 9 * DAY).toISOString().slice(0, 19)}Z; the earliest is ${new Date(demoNow() - 7 * DAY).toISOString().slice(0, 19)}Z`,
      ...created(3 * DAY),
    },
  ];
}

function stepUpRequired(): ConnectError {
  return new ConnectError(
    "restoring or discarding a database needs a step-up: confirm with a code (SecretStoreService.BeginStepUp with purpose DATABASE_RESTORE, then CompleteStepUp) first",
    Code.FailedPrecondition,
    new Headers({ "x-forge-error-reason": "step_up_required" }),
  );
}

/**
 * ListDatabaseRestores, and the four writes the Restore dialog and the
 * restored copies send. A restore or discard is refused for want of a
 * step-up until a code is confirmed (any code), as the control plane does;
 * the grant then lasts the page's life.
 */
function restoring(name: string): FixturePack[] {
  let granted = false;
  const restores = (env: string) => (env === "prod" ? prodRestores() : []);
  return [
    answering(`${name}.restores`, deploy.listDatabaseRestores, (_method, request) => ({ restores: restores((request as { environment: string }).environment) })),
    answering(`${name}.restore`, deploy.restoreManagedDatabase, (_method, request) => {
      if (!granted) throw stepUpRequired();
      const req = request as RestoreManagedDatabaseRequest;
      return {
        restore: {
          id: "restore-4",
          environmentId: `env-${req.environment}`,
          sourceDatabase: req.sourceDatabase || NAME,
          targetDatabase: req.targetDatabase,
          pointInTime: req.pointInTime,
          state: DatabaseRestoreState.REQUESTED,
          createdAt: ago(0),
        },
      };
    }),
    answering(`${name}.discard`, deploy.discardRestoredDatabase, (_method, request) => {
      if (!granted) throw stepUpRequired();
      const req = request as DiscardRestoredDatabaseRequest;
      return { restore: { id: req.id, targetDatabase: req.confirmName, state: DatabaseRestoreState.DISCARDED, discardedAt: ago(0) } };
    }),
    answering(`${name}.extend`, deploy.extendRestoredDatabase, (_method, request) => {
      const found = prodRestores().find((r) => r.id === (request as ExtendRestoredDatabaseRequest).id);
      return { restore: { ...found, expiresAt: ago(-27 * DAY) } };
    }),
    answering(`${name}.step-up`, [SecretStoreService.method.beginStepUp, SecretStoreService.method.completeStepUp], (method) => {
      if (method.name === "BeginStepUp") return { sentTo: "m***@acme.dev", expiresAt: ago(-10 * MINUTE) };
      granted = true;
      return { validUntil: ago(-15 * MINUTE) };
    }),
  ];
}

export const databaseOverlays = {
  databases: databases("console.databases", "healthy"),
  "databases-no-backup": databases("console.databases-no-backup", "no-backup"),
  "databases-not-archiving": databases("console.databases-not-archiving", "not-archiving"),
  "databases-restore": [...databases("console.databases-restore", "healthy"), ...restoring("console.databases-restore")],
} satisfies Record<string, FixturePack | readonly FixturePack[]>;
