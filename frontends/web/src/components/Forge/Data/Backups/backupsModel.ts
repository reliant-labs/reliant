// Copyright (c) 2026 Reliant Labs

/**
 * A HOSTED DATABASE'S BACKUPS, as its owner reads them (design-db-safety §2,
 * R-1): from DeployService.GetManagedDatabase to what the Data page's card
 * says. Pure, so every sentence the card shows is tested here.
 *
 * Three things are true independently (control-plane deploy.proto,
 * DeployBackupStatus): a database can have a base backup and broken WAL
 * archiving (it restores, but only to that backup), healthy archiving and no
 * base backup (it restores to nothing: WAL replays ON TOP OF a base backup),
 * or both. So the health is not one boolean:
 *
 *   inactive       the platform does not back this database up (its
 *                  environment backs nothing up: an unclaimed preview, a
 *                  dev environment), and says so by reporting nothing.
 *   none           backups are on, and none has completed yet.
 *   not-archiving  WAL is not reaching the backup store: writes since the
 *                  last backup cannot be recovered. The one state that needs
 *                  someone to act, so it is the loudest.
 *   warn           restorable, but the newest backup failed.
 *   ok             restorable, archiving healthy or not reported.
 *
 * OLDER CONTROL PLANES. earliest_restorable_time, wal_archiving_healthy,
 * last_backup_error, effective_retention_days and origin arrived after the
 * rpc did (control-plane#4234). Before them the history, next run and
 * retention still show; the window is unknown, so there is no bar and the
 * summary names the last backup instead of a restorable moment. An unset
 * wal_archiving_healthy is "not known", never "broken".
 *
 * The wording matches `forge env status` (forge internal/deploytarget
 * FormatBackups: "NOT ARCHIVING — writes since the last backup cannot be
 * recovered") so the CLI and the console never disagree.
 */

import { timestampDate, type Timestamp } from "@bufbuild/protobuf/wkt";

import {
  ManagedDatabaseBackupKind,
  ManagedDatabaseBackupStatus,
  ManagedDatabaseOrigin,
  type ManagedDatabase,
  type ManagedDatabaseBackup,
} from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import { formatRelativeTime } from "@/lib/relativeTime";

const HOUR_MS = 60 * 60 * 1000;
const DAY_MS = 24 * HOUR_MS;

export type BackupHealth = "ok" | "warn" | "none" | "not-archiving" | "inactive";
export type BackupKind = "first" | "scheduled" | "manual" | "unknown";
export type BackupStatus = "running" | "completed" | "failed" | "unknown";
export type ArchivingState = "healthy" | "broken" | "unknown";

export interface BackupRow {
  /** RFC3339: when it finished, or, while it runs, when it started. */
  at: string;
  kind: BackupKind;
  status: BackupStatus;
  /** Null when the backup tool reported none (failed, running). */
  sizeBytes: number | null;
  /** Verbatim from the backup tool; "" unless failed. */
  error: string;
}

/** The span a point-in-time restore can reach. */
export interface RestoreWindow {
  /** RFC3339: the oldest moment a restore reaches. */
  earliest: string;
  /** RFC3339: the newest — now while archiving is healthy, else the last completed backup. */
  latest: string;
  /** Whether `latest` is the present (archiving healthy) rather than a backup's time. */
  latestIsNow: boolean;
  /** Whole days the window spans so far. */
  reachedDays: number;
  /** The retention it will grow to; null when not reported. */
  retentionDays: number | null;
}

export interface BackupsView {
  health: BackupHealth;
  archiving: ArchivingState;
  /** Null when the control plane does not report it (older control plane), or there is no backup yet. */
  window: RestoreWindow | null;
  /** Days backups are kept; null when backups are not active. */
  retentionDays: number | null;
  /** The newest backup, whatever its outcome. */
  lastBackup: BackupRow | null;
  /** The newest COMPLETED backup. */
  lastCompleted: BackupRow | null;
  /** RFC3339 of the next scheduled base backup; null when none is scheduled. */
  nextBackup: string | null;
  /** Recent base backups, newest first. */
  rows: BackupRow[];
  /** The last archiving or backup error, verbatim; "" when none. */
  lastError: string;
  /** A copy the platform restored from another database's backups (not in main.k until adopted). */
  restored: boolean;
  /**
   * The bytes this database's backups occupy in the backup store (control-plane
   * backup_bytes): null when not measured within the last day, or never, or
   * from an older control plane. Never 0 for "not known".
   */
  backupBytes: number | null;
  /** RFC3339 when backupBytes was measured; null exactly when it is. */
  backupBytesMeasuredAt: string | null;
}

const KINDS: Record<ManagedDatabaseBackupKind, BackupKind> = {
  [ManagedDatabaseBackupKind.UNSPECIFIED]: "unknown",
  [ManagedDatabaseBackupKind.SCHEDULED]: "scheduled",
  [ManagedDatabaseBackupKind.FIRST]: "first",
  [ManagedDatabaseBackupKind.MANUAL]: "manual",
};

const STATUSES: Record<ManagedDatabaseBackupStatus, BackupStatus> = {
  [ManagedDatabaseBackupStatus.UNSPECIFIED]: "unknown",
  [ManagedDatabaseBackupStatus.RUNNING]: "running",
  [ManagedDatabaseBackupStatus.COMPLETED]: "completed",
  [ManagedDatabaseBackupStatus.FAILED]: "failed",
};

export const BACKUP_KIND_LABEL: Record<BackupKind, string> = {
  first: "First",
  scheduled: "Scheduled",
  manual: "Manual",
  unknown: "Backup",
};

export const BACKUP_STATUS_LABEL: Record<BackupStatus, string> = {
  running: "Running",
  completed: "Completed",
  failed: "Failed",
  unknown: "Unknown",
};

function iso(ts: Timestamp | undefined): string | null {
  return ts ? timestampDate(ts).toISOString() : null;
}

function rowOf(backup: ManagedDatabaseBackup): BackupRow | null {
  const at = iso(backup.at);
  if (!at) return null;
  const size = Number(backup.sizeBytes);
  return {
    at,
    kind: KINDS[backup.kind] ?? "unknown",
    status: STATUSES[backup.status] ?? "unknown",
    sizeBytes: size > 0 ? size : null,
    error: backup.error,
  };
}

/** The retention in effect: the new field, else the one older control planes send (0 = not active). */
function retentionOf(db: ManagedDatabase): number | null {
  if (db.effectiveRetentionDays !== undefined) return db.effectiveRetentionDays > 0 ? db.effectiveRetentionDays : null;
  return db.backupRetentionDays > 0 ? db.backupRetentionDays : null;
}

/** GetManagedDatabase's database → what the card shows. `now` is ms since the epoch. */
export function backupsView(db: ManagedDatabase, now: number = Date.now()): BackupsView {
  const rows = db.recentBackups.map(rowOf).filter((row): row is BackupRow => row !== null);
  rows.sort((a, b) => Date.parse(b.at) - Date.parse(a.at));
  const last = db.lastBackup ? rowOf(db.lastBackup) : null;
  const lastBackup = last && (!rows[0] || Date.parse(last.at) >= Date.parse(rows[0].at)) ? last : (rows[0] ?? last);
  const lastCompleted = [lastBackup, ...rows].find((row) => row?.status === "completed") ?? null;
  const nextBackup = iso(db.nextBackupAt);
  const retentionDays = retentionOf(db);
  const archiving: ArchivingState = db.walArchivingHealthy === undefined ? "unknown" : db.walArchivingHealthy ? "healthy" : "broken";
  const lastError = db.lastBackupError || (lastBackup?.status === "failed" ? lastBackup.error : "");

  const earliest = iso(db.earliestRestorableTime);
  let window: RestoreWindow | null = null;
  if (earliest && lastCompleted) {
    const latestIsNow = archiving !== "broken";
    const latest = latestIsNow ? new Date(now).toISOString() : lastCompleted.at;
    const span = Math.max(0, Date.parse(latest) - Date.parse(earliest));
    window = { earliest, latest, latestIsNow, reachedDays: Math.floor(span / DAY_MS), retentionDays };
  }

  const active = retentionDays !== null || nextBackup !== null || rows.length > 0 || lastBackup !== null || db.walArchivingHealthy !== undefined;
  let health: BackupHealth;
  if (!active) health = "inactive";
  else if (!lastCompleted) health = "none";
  else if (archiving === "broken") health = "not-archiving";
  else if (lastBackup?.status === "failed") health = "warn";
  else health = "ok";

  return {
    health,
    archiving,
    window,
    retentionDays,
    lastBackup,
    lastCompleted,
    nextBackup,
    rows,
    lastError,
    restored: db.origin === ManagedDatabaseOrigin.RESTORE,
    ...backupBytesOf(db),
  };
}

/** backup_bytes with its measurement time; both null unless both are reported. */
function backupBytesOf(db: ManagedDatabase): Pick<BackupsView, "backupBytes" | "backupBytesMeasuredAt"> {
  const measuredAt = iso(db.backupBytesMeasuredAt);
  if (db.backupBytes === undefined || !measuredAt) return { backupBytes: null, backupBytesMeasuredAt: null };
  return { backupBytes: Number(db.backupBytes), backupBytesMeasuredAt: measuredAt };
}

/** "in the last 7 days", "in the last 5 hours", or "since 20 minutes ago" for a window younger than an hour. */
function windowSpan(window: RestoreWindow, now: number): string {
  const span = Date.parse(window.latest) - Date.parse(window.earliest);
  const plural = (n: number, unit: string) => `${n} ${unit}${n === 1 ? "" : "s"}`;
  if (span >= DAY_MS) return `in the last ${plural(window.reachedDays, "day")}`;
  if (span >= HOUR_MS) return `in the last ${plural(Math.floor(span / HOUR_MS), "hour")}`;
  return `since ${formatRelativeTime(window.earliest, now)}`;
}

export type SummaryTone = "success" | "warning" | "danger" | "neutral";

/** The card's one-line answer to "could I restore this?", and its tone. */
export function backupsSummary(view: BackupsView, now: number = Date.now()): { tone: SummaryTone; text: string } {
  const ago = (at: string) => formatRelativeTime(at, now);
  switch (view.health) {
    case "inactive":
      return { tone: "neutral", text: "Not backed up" };
    case "none":
      return { tone: view.lastError ? "warning" : "neutral", text: view.lastBackup?.status === "running" ? "First backup running" : "No backup yet" };
    case "not-archiving":
      return { tone: "danger", text: `Not archiving: writes since the last backup (${ago(view.lastCompleted!.at)}) cannot be recovered` };
    case "warn":
    case "ok": {
      const tone = view.health === "warn" ? "warning" : "success";
      if (view.window) return { tone, text: `You can restore to any moment ${windowSpan(view.window, now)}` };
      return { tone, text: `Last backup ${ago(view.lastCompleted!.at)}` };
    }
  }
}

/** "7 days", or "7 days (3 reached so far)" while the window is still growing into its retention. */
export function retentionText(view: BackupsView): string | null {
  if (view.retentionDays === null) return null;
  const days = `${view.retentionDays} ${view.retentionDays === 1 ? "day" : "days"}`;
  const reached = view.window?.reachedDays;
  if (reached === undefined || reached >= view.retentionDays) return days;
  return `${days} (${reached} reached so far)`;
}

/** A tick on the window bar: a completed base backup inside the window, at a fraction 0–1 along it. */
export interface WindowTick {
  row: BackupRow;
  position: number;
}

export function windowTicks(view: BackupsView): WindowTick[] {
  if (!view.window) return [];
  const start = Date.parse(view.window.earliest);
  const span = Date.parse(view.window.latest) - start;
  if (span <= 0) return [];
  return view.rows
    .filter((row) => row.status === "completed")
    .map((row) => ({ row, position: (Date.parse(row.at) - start) / span }))
    .filter((tick) => tick.position >= 0 && tick.position <= 1)
    .sort((a, b) => a.position - b.position);
}
