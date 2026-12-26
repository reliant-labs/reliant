// Copyright (c) 2026 Reliant Labs

/** What a machine's drive says of its own wear and health, in words (reliant.v1.DriveHealth). */

import { DriveReadStatus, type DriveHealth } from "@/gen/reliant/v1/tools_daemon_pb";

/** Why a drive has no reading. The page adds the way out where there is one. */
export function driveUnreadable(status: DriveReadStatus): string {
  switch (status) {
    case DriveReadStatus.NEEDS_ROOT:
      return "Not readable without root";
    case DriveReadStatus.SUDO_REFUSED:
      return "Not readable: sudo asked for a password or is not installed";
    case DriveReadStatus.NO_SMARTCTL:
      return "Not readable: smartctl is not installed (package smartmontools)";
    default:
      return "Not readable: the drive reports no health";
  }
}

/** The drive in one word, by the rules its alerts go by (internal/machinemonitor/drives.go). */
export function driveVerdict(d: DriveHealth): { label: string; variant: "success" | "warning" | "error" } {
  if (d.failing || (d.criticalWarning ?? 0) !== 0 || (d.mediaErrors ?? 0n) > 0n) return { label: "Failing", variant: "error" };
  const spare = d.availableSpare;
  if (spare !== undefined && (spare < 50 || spare <= (d.availableSpareThreshold ?? 0) + 10)) return { label: "Low on spare", variant: "warning" };
  const used = d.percentageUsed ?? 0;
  if (used >= 100) return { label: "Worn out", variant: "warning" };
  if (used >= 90) return { label: "Nearly worn out", variant: "warning" };
  return { label: "Healthy", variant: "success" };
}
