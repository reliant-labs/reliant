// Copyright (c) 2026 Reliant Labs

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { describe, expect, it } from "vitest";

import {
  ManagedDatabaseBackupKind,
  ManagedDatabaseBackupStatus,
  ManagedDatabaseOrigin,
  ManagedDatabaseSchema,
} from "@/gen/controlplane/services/deploy/v1/deploy_pb";

import { backupsSummary, backupsView, retentionText, windowTicks } from "../backupsModel";

const NOW = Date.parse("2026-11-30T12:00:00Z");
const HOUR = 60 * 60 * 1000;
const DAY = 24 * HOUR;
const at = (msAgo: number) => timestampFromMs(NOW - msAgo);

const completed = (msAgo: number, kind = ManagedDatabaseBackupKind.SCHEDULED, sizeBytes = 1_048_576n) => ({
  at: at(msAgo),
  status: ManagedDatabaseBackupStatus.COMPLETED,
  kind,
  sizeBytes,
});
const failed = (msAgo: number, error = "no bucket permission") => ({ at: at(msAgo), status: ManagedDatabaseBackupStatus.FAILED, kind: ManagedDatabaseBackupKind.SCHEDULED, error });

/** A healthy database three days into a seven-day retention, as control-plane#4234 reports it. */
function db(init: MessageInitShape<typeof ManagedDatabaseSchema> = {}) {
  const healthy: MessageInitShape<typeof ManagedDatabaseSchema> = {
    name: "db",
    lastBackup: completed(2 * HOUR),
    nextBackupAt: at(-22 * HOUR),
    backupRetentionDays: 7,
    effectiveRetentionDays: 7,
    recentBackups: [completed(2 * HOUR), completed(26 * HOUR), completed(50 * HOUR), completed(3 * DAY, ManagedDatabaseBackupKind.FIRST)],
    earliestRestorableTime: at(3 * DAY),
    walArchivingHealthy: true,
    origin: ManagedDatabaseOrigin.BUNDLE,
  };
  return create(ManagedDatabaseSchema, { ...healthy, ...init } as MessageInitShape<typeof ManagedDatabaseSchema>);
}

describe("backupsView", () => {
  it("reads a healthy database: restorable since its earliest point, up to now", () => {
    const view = backupsView(db(), NOW);
    expect(view.health).toBe("ok");
    expect(view.archiving).toBe("healthy");
    expect(view.window).toEqual({
      earliest: new Date(NOW - 3 * DAY).toISOString(),
      latest: new Date(NOW).toISOString(),
      latestIsNow: true,
      reachedDays: 3,
      retentionDays: 7,
    });
    expect(view.rows.map((r) => r.kind)).toEqual(["scheduled", "scheduled", "scheduled", "first"]);
    expect(view.rows[0]!.sizeBytes).toBe(1_048_576);
    expect(view.nextBackup).toBe(new Date(NOW + 22 * HOUR).toISOString());
    expect(view.restored).toBe(false);
    expect(backupsSummary(view, NOW)).toEqual({ tone: "success", text: "You can restore to any moment in the last 3 days" });
  });

  it("says when archiving is broken, and ends the window at the last completed backup", () => {
    const view = backupsView(db({ walArchivingHealthy: false, lastBackupError: "AccessDenied: storage.objects.create" }), NOW);
    expect(view.health).toBe("not-archiving");
    expect(view.window).toMatchObject({ latestIsNow: false, latest: new Date(NOW - 2 * HOUR).toISOString() });
    expect(view.lastError).toBe("AccessDenied: storage.objects.create");
    expect(backupsSummary(view, NOW)).toEqual({ tone: "danger", text: "Not archiving: writes since the last backup (2 hours ago) cannot be recovered" });
  });

  it("warns when the newest backup failed but an older one restores", () => {
    const view = backupsView(db({ lastBackup: failed(HOUR), recentBackups: [failed(HOUR), completed(25 * HOUR)] }), NOW);
    expect(view.health).toBe("warn");
    expect(view.lastBackup!.status).toBe("failed");
    expect(view.lastCompleted!.at).toBe(new Date(NOW - 25 * HOUR).toISOString());
    expect(view.lastError).toBe("no bucket permission");
    expect(backupsSummary(view, NOW).tone).toBe("warning");
  });

  it("has nothing to restore before the first base backup completes", () => {
    const running = { at: at(5 * 60_000), status: ManagedDatabaseBackupStatus.RUNNING, kind: ManagedDatabaseBackupKind.FIRST };
    const view = backupsView(db({ lastBackup: running, recentBackups: [running], earliestRestorableTime: undefined, walArchivingHealthy: false }), NOW);
    expect(view.health).toBe("none");
    expect(view.window).toBeNull();
    expect(backupsSummary(view, NOW)).toEqual({ tone: "neutral", text: "First backup running" });
    expect(backupsSummary(backupsView(db({ lastBackup: undefined, recentBackups: [], earliestRestorableTime: undefined }), NOW), NOW).text).toBe("No backup yet");
  });

  it("is inactive when the platform reports no backups at all (an environment that backs nothing up)", () => {
    const view = backupsView(create(ManagedDatabaseSchema, { name: "db" }), NOW);
    expect(view.health).toBe("inactive");
    expect(view.retentionDays).toBeNull();
    expect(backupsSummary(view, NOW)).toEqual({ tone: "neutral", text: "Not backed up" });
  });

  it("degrades on an older control plane: no window, archiving unknown, retention from the old field", () => {
    const view = backupsView(db({ earliestRestorableTime: undefined, walArchivingHealthy: undefined, effectiveRetentionDays: undefined, origin: ManagedDatabaseOrigin.UNSPECIFIED }), NOW);
    expect(view.health).toBe("ok");
    expect(view.archiving).toBe("unknown");
    expect(view.window).toBeNull();
    expect(view.retentionDays).toBe(7);
    expect(windowTicks(view)).toEqual([]);
    expect(backupsSummary(view, NOW)).toEqual({ tone: "success", text: "Last backup 2 hours ago" });
  });

  it("words a young window in hours, and a minutes-old one by its start", () => {
    const young = (earliestAgo: number) => backupsSummary(backupsView(db({ earliestRestorableTime: at(earliestAgo), recentBackups: [completed(earliestAgo)], lastBackup: completed(earliestAgo) }), NOW), NOW).text;
    expect(young(5 * HOUR + 10 * 60_000)).toBe("You can restore to any moment in the last 5 hours");
    expect(young(DAY)).toBe("You can restore to any moment in the last 1 day");
    expect(young(20 * 60_000)).toBe("You can restore to any moment since 20 minutes ago");
  });

  it("marks a restored copy", () => {
    expect(backupsView(db({ origin: ManagedDatabaseOrigin.RESTORE }), NOW).restored).toBe(true);
  });

  it("carries the backups' measured size, and never reads an unmeasured one as zero", () => {
    const measured = backupsView(db({ backupBytes: 1_288_490_189n, backupBytesMeasuredAt: at(3 * HOUR) }), NOW);
    expect(measured.backupBytes).toBe(1_288_490_189);
    expect(measured.backupBytesMeasuredAt).toBe(new Date(NOW - 3 * HOUR).toISOString());
    expect(backupsView(db(), NOW)).toMatchObject({ backupBytes: null, backupBytesMeasuredAt: null });
    // A size without its measurement time is not a measurement.
    expect(backupsView(db({ backupBytes: 5n }), NOW).backupBytes).toBeNull();
  });
});

describe("retentionText", () => {
  it("says how much of the retention the window has reached while it grows", () => {
    expect(retentionText(backupsView(db(), NOW))).toBe("7 days (3 reached so far)");
    expect(retentionText(backupsView(db({ earliestRestorableTime: at(7 * DAY + HOUR) }), NOW))).toBe("7 days");
    expect(retentionText(backupsView(db({ effectiveRetentionDays: 1, earliestRestorableTime: at(DAY) }), NOW))).toBe("1 day");
    expect(retentionText(backupsView(create(ManagedDatabaseSchema, {}), NOW))).toBeNull();
  });
});

describe("windowTicks", () => {
  it("places each completed backup inside the window, oldest first, and skips failed ones", () => {
    const ticks = windowTicks(backupsView(db({ recentBackups: [completed(2 * HOUR), failed(DAY), completed(3 * DAY, ManagedDatabaseBackupKind.FIRST)] }), NOW));
    expect(ticks.map((t) => [t.row.kind, Number(t.position.toFixed(3))])).toEqual([
      ["first", 0],
      ["scheduled", Number((1 - (2 * HOUR) / (3 * DAY)).toFixed(3))],
    ]);
  });

  it("drops backups older than the window's floor", () => {
    expect(windowTicks(backupsView(db({ recentBackups: [completed(HOUR), completed(10 * DAY)] }), NOW))).toHaveLength(1);
  });
});
