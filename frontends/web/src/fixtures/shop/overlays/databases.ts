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
 */

import { clone, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";

import { DeployTier } from "@/gen/controlplane/controlplane/v1/deploy_pb";
import {
  DeploymentStatusSchema,
  DeployService,
  ManagedDatabaseBackupKind,
  ManagedDatabaseBackupStatus,
  ManagedDatabaseOrigin,
  ManagedDatabasePhase,
  type GetManagedDatabaseRequest,
  type ManagedDatabaseSchema,
} from "@/gen/controlplane/services/deploy/v1/deploy_pb";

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
type Variant = "healthy" | "no-backup" | "not-archiving";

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
  };
  if (variant === "healthy" || env !== "prod") return healthy;
  const error = "AccessDenied: backup-writer lacks storage.objects.create on the backup bucket";
  const failed = { at: ago(nightly(0)), status: ManagedDatabaseBackupStatus.FAILED, kind: ManagedDatabaseBackupKind.SCHEDULED, error };
  return { ...healthy, lastBackup: failed, recentBackups: [failed, ...recentBackups.slice(1)], walArchivingHealthy: false, lastBackupError: error };
}

/** Every environment's status lists its `shop` database beside the app's workloads. */
const deployed = (name: string) =>
  refining(`${name}.status`, deploy.getStatus, consoleScenarioHandlers(), (status) => {
    const row = status.deployments[0];
    if (!row?.deployment) return;
    const env = DEMO_ENVS.find((candidate) => candidate.id === row.deployment!.environmentId)?.name;
    if (!env) return;
    const db = clone(DeploymentStatusSchema, row);
    Object.assign(db.deployment!, { id: `dep-${env}-${NAME}`, name: NAME, tier: DeployTier.DATABASE, artifact: "" });
    if (db.deployment!.observed) Object.assign(db.deployment!.observed, { replicas: env === "prod" ? 2 : 1, imageDigest: "", url: "", domains: [] });
    db.desiredDigest = "";
    status.deployments.push(db);
  });

function databases(name: string, variant: Variant): FixturePack[] {
  return [
    deployed(name),
    answering(`${name}.managed-database`, deploy.getManagedDatabase, (_method, request) => {
      const { project, environment, database } = request as GetManagedDatabaseRequest;
      if (project !== DEMO_PROJECT || (database !== "" && database !== NAME)) return {};
      return { database: managedDatabase(environment, variant) };
    }),
  ];
}

export const databaseOverlays = {
  databases: databases("console.databases", "healthy"),
  "databases-no-backup": databases("console.databases-no-backup", "no-backup"),
  "databases-not-archiving": databases("console.databases-not-archiving", "not-archiving"),
} satisfies Record<string, FixturePack | readonly FixturePack[]>;
