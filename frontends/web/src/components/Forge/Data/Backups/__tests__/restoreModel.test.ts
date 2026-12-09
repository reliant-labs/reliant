// Copyright (c) 2026 Reliant Labs

import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { describe, expect, it } from "vitest";

import { DatabaseRestoreSchema, DatabaseRestoreState, type DatabaseRestore } from "@/gen/controlplane/services/deploy/v1/deploy_pb";

import type { BackupRow, RestoreWindow } from "../backupsModel";
import {
  MAX_ACTIVE_RESTORES,
  RESTORE_NEEDS_ADMIN,
  activeRestoreCount,
  adoptCommand,
  defaultRestoreName,
  expiresInText,
  fromLocalInputValue,
  namesHeldByRestores,
  pickedMoment,
  pointIsRecent,
  pointProblem,
  restorableBackups,
  restoreAvailability,
  restoredCopiesOf,
  restoredCopy,
  targetNameProblem,
  toLocalInputValue,
} from "../restoreModel";

const MINUTE = 60 * 1000;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;
const NOW = Date.parse("2026-12-10T12:00:00Z");

const WINDOW: RestoreWindow = {
  earliest: new Date(NOW - 7 * DAY).toISOString(),
  latest: new Date(NOW).toISOString(),
  latestIsNow: true,
  reachedDays: 7,
  retentionDays: 7,
};

function restore(init: Partial<Omit<DatabaseRestore, "$typeName">> & { createdAgo?: number }): DatabaseRestore {
  const { createdAgo = HOUR, ...rest } = init;
  return create(DatabaseRestoreSchema, {
    id: rest.id ?? `r-${rest.targetDatabase ?? "x"}`,
    sourceDatabase: "shop",
    targetDatabase: "shop-restore-1",
    state: DatabaseRestoreState.READY,
    createdAt: timestampFromMs(NOW - createdAgo),
    latestExpiresAt: timestampFromMs(NOW - createdAgo + 60 * DAY),
    ...rest,
  });
}

describe("the new database's name", () => {
  it("defaults to the server's <source>-restore-<yyyymmddhhmm>, in UTC", () => {
    expect(defaultRestoreName("shop", Date.parse("2026-03-04T05:06:59Z"))).toBe("shop-restore-202603040506");
  });

  it("shortens a long source so the default fits 40 characters, never ending on a dash", () => {
    const name = defaultRestoreName("a-very-long-database-name-for-orders", NOW);
    expect(name.length).toBeLessThanOrEqual(40);
    expect(name).toBe("a-very-long-databas-restore-202612101200");
    expect(defaultRestoreName("abcdefghijklmnopqr-xyz", NOW)).toBe("abcdefghijklmnopqr-restore-202612101200");
    expect(targetNameProblem(name, new Set())).toBeNull();
  });

  it("is refused empty, too long, outside forge's rule, or already taken", () => {
    const taken = new Set(["shop", "shop-restore-1"]);
    expect(targetNameProblem("", taken)).toMatch(/Name the new database/);
    expect(targetNameProblem("a".repeat(41), taken)).toMatch(/at most 40/);
    expect(targetNameProblem("Shop_Copy", taken)).toMatch(/lowercase/);
    expect(targetNameProblem("-shop", taken)).toMatch(/lowercase/);
    expect(targetNameProblem("shop-", taken)).toMatch(/lowercase/);
    expect(targetNameProblem("shop-restore-1", taken)).toBe("shop-restore-1 is already a database in this environment.");
    expect(targetNameProblem("shop-before-migration", taken)).toBeNull();
  });
});

describe("the point to restore to", () => {
  it("accepts the latest point always, and a moment inside the window", () => {
    expect(pointProblem({ kind: "latest" }, null, NOW)).toBeNull();
    expect(pointProblem({ kind: "time", at: NOW - 3 * DAY }, WINDOW, NOW)).toBeNull();
    expect(pointProblem({ kind: "time", at: Date.parse(WINDOW.earliest) }, WINDOW, NOW)).toBeNull();
  });

  it("refuses a moment before the window, in the future, or unpicked", () => {
    expect(pointProblem({ kind: "time", at: NOW - 8 * DAY }, WINDOW, NOW)).toMatch(/before the oldest moment/);
    expect(pointProblem({ kind: "time", at: NOW + MINUTE }, WINDOW, NOW)).toBe("That is in the future.");
    expect(pointProblem({ kind: "time", at: NaN }, WINDOW, NOW)).toBe("Pick a date and time.");
  });

  it("refuses a moment after the last backup while archiving is broken", () => {
    const broken = { ...WINDOW, latest: new Date(NOW - DAY).toISOString(), latestIsNow: false };
    expect(pointProblem({ kind: "time", at: NOW - 2 * HOUR }, broken, NOW)).toMatch(/after the last backup/);
    expect(pointProblem({ kind: "time", at: NOW - 2 * DAY }, broken, NOW)).toBeNull();
  });

  it("without a reported window, offers only the latest point and a backup", () => {
    expect(pointProblem({ kind: "backup", at: NOW - DAY }, null, NOW)).toBeNull();
    expect(pointProblem({ kind: "time", at: NOW - DAY }, null, NOW)).toMatch(/not reported/);
  });

  it("says the newest minutes may not be archived for the latest point and the last five minutes", () => {
    expect(pointIsRecent({ kind: "latest" }, NOW)).toBe(true);
    expect(pointIsRecent({ kind: "time", at: NOW - 2 * MINUTE }, NOW)).toBe(true);
    expect(pointIsRecent({ kind: "time", at: NOW - 10 * MINUTE }, NOW)).toBe(false);
  });

  it("reads the picker's minute as the window's first moment when that is where the window starts", () => {
    const earliest = Date.parse(WINDOW.earliest) + 30_000;
    const window = { ...WINDOW, earliest: new Date(earliest).toISOString() };
    expect(pickedMoment(toLocalInputValue(earliest), window)).toBe(earliest);
    expect(pickedMoment(toLocalInputValue(earliest - 5 * MINUTE), window)).toBeLessThan(earliest);
  });

  it("round-trips a datetime-local value in the browser's zone, to the minute", () => {
    const at = Date.parse("2026-12-09T08:41:00Z");
    expect(fromLocalInputValue(toLocalInputValue(at))).toBe(at);
    expect(fromLocalInputValue("")).toBeNaN();
    expect(fromLocalInputValue("yesterday")).toBeNaN();
  });

  it("offers the completed backups inside the window", () => {
    const row = (daysAgo: number, status: BackupRow["status"] = "completed"): BackupRow => ({
      at: new Date(NOW - daysAgo * DAY).toISOString(),
      kind: "scheduled",
      status,
      sizeBytes: 1,
      error: "",
    });
    const rows = [row(0.5), row(1, "failed"), row(2), row(9)];
    expect(restorableBackups(rows, WINDOW).map((r) => r.at)).toEqual([rows[0]!.at, rows[2]!.at]);
    expect(restorableBackups(rows, null)).toHaveLength(3);
  });
});

describe("the restored copies", () => {
  it("lists the source's copies that are not part of the app, newest first", () => {
    const list = [
      restore({ targetDatabase: "old", createdAgo: 3 * DAY }),
      restore({ targetDatabase: "other-source", sourceDatabase: "billing" }),
      restore({ targetDatabase: "adopted", state: DatabaseRestoreState.ADOPTED }),
      restore({ targetDatabase: "gone", state: DatabaseRestoreState.DISCARDED }),
      restore({ targetDatabase: "new", state: DatabaseRestoreState.RESTORING, createdAgo: MINUTE }),
      restore({ targetDatabase: "broken", state: DatabaseRestoreState.FAILED, failureReason: "no backup covers it", createdAgo: DAY }),
    ];
    expect(restoredCopiesOf(list, "shop").map((c) => [c.name, c.state])).toEqual([
      ["new", "restoring"],
      ["broken", "failed"],
      ["old", "ready"],
    ]);
    expect(namesHeldByRestores(list)).toEqual(["old", "other-source", "new", "broken"]);
    expect(activeRestoreCount(list)).toBe(3);
  });

  it("offers Keep 14 more days only on a ready copy that can still be kept longer", () => {
    const ready = restore({ expiresAt: timestampFromMs(NOW + 10 * DAY) });
    expect(restoredCopy(ready).extend).toEqual({ allowed: true });
    const atMax = restore({ expiresAt: timestampFromMs(NOW - HOUR + 60 * DAY) });
    expect(restoredCopy(atMax).extend).toMatchObject({ allowed: false, reason: expect.stringMatching(/60 days/) });
    const restoring = restore({ state: DatabaseRestoreState.RESTORING });
    expect(restoredCopy(restoring).extend).toMatchObject({ allowed: false, reason: "Only a ready copy can be kept longer." });
  });

  it("carries the restored-to moment (null = latest), the expiry and the adopt snippet", () => {
    const copy = restoredCopy(restore({ pointInTime: timestampFromMs(NOW - DAY), expiresAt: timestampFromMs(NOW + 13 * DAY), adoptSnippet: "forge.ManagedDatabase {}" }));
    expect(copy.restoredTo).toBe(new Date(NOW - DAY).toISOString());
    expect(copy.adoptSnippet).toBe("forge.ManagedDatabase {}");
    expect(restoredCopy(restore({})).restoredTo).toBeNull();
  });

  it("says when an unadopted copy goes", () => {
    expect(expiresInText(null, NOW)).toBeNull();
    expect(expiresInText(new Date(NOW + 13 * DAY + HOUR).toISOString(), NOW)).toBe("in 13 days");
    expect(expiresInText(new Date(NOW + DAY).toISOString(), NOW)).toBe("in 1 day");
    expect(expiresInText(new Date(NOW + 5 * HOUR).toISOString(), NOW)).toBe("in 5 hours");
    expect(expiresInText(new Date(NOW + 10 * MINUTE).toISOString(), NOW)).toBe("within the hour");
  });

  it("names the exact forge command that adopts it, with --repoint to switch the app", () => {
    expect(adoptCommand("prod", "shop-restore-1", false)).toBe("forge db restore prod --adopt shop-restore-1");
    expect(adoptCommand("prod", "shop-restore-1", true)).toBe("forge db restore prod --adopt shop-restore-1 --repoint");
  });
});

describe("the Restore button", () => {
  const view = { restored: false, lastCompleted: { at: "", kind: "scheduled", status: "completed", sizeBytes: 1, error: "" } as BackupRow };

  it("is not offered by a control plane without restores, nor on a restored copy", () => {
    expect(restoreAvailability(view, "admin", null)).toEqual({ show: false });
    expect(restoreAvailability({ ...view, restored: true }, "admin", 0)).toEqual({ show: false });
  });

  it("is off, saying why, for a member, before the first backup, and at the environment's limit", () => {
    expect(restoreAvailability(view, "member", 0)).toEqual({ show: true, disabledReason: RESTORE_NEEDS_ADMIN });
    expect(restoreAvailability({ ...view, lastCompleted: null }, "admin", 0)).toMatchObject({ disabledReason: expect.stringMatching(/No backup has completed/) });
    expect(restoreAvailability(view, "admin", MAX_ACTIVE_RESTORES)).toMatchObject({ disabledReason: expect.stringMatching(/already has 3/) });
  });

  it("is on for an admin, and for an unknown role (the server decides)", () => {
    expect(restoreAvailability(view, "admin", 2)).toEqual({ show: true, disabledReason: null });
    expect(restoreAvailability(view, "unknown", 0)).toEqual({ show: true, disabledReason: null });
  });
});
