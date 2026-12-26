// Copyright (c) 2026 Reliant Labs

/**
 * What a machine alert says, in the Inbox and on the machine's page: a disk
 * nearly full, a disk that holds everything up, a drive that is failing or
 * worn, or a machine that stopped reporting (internal/machinemonitor).
 */

import { MachineAlertKind } from "@/gen/reliant/v1/inbox_pb";

interface AlertReading {
  kind: MachineAlertKind;
  value: number;
  peak: number;
  volume: string;
}

const percent = (ratio: number) => `${Math.round(ratio * 100)}%`;

/** The alert in a few words: "Disk nearly full". */
export function machineAlertTitle(kind: MachineAlertKind): string {
  switch (kind) {
    case MachineAlertKind.DISK_FULL:
      return "Disk nearly full";
    case MachineAlertKind.DISK_SATURATED:
      return "Disk overloaded";
    case MachineAlertKind.DISCONNECTED:
      return "Machine disconnected";
    case MachineAlertKind.DRIVE_ERRORS:
      return "Drive errors";
    case MachineAlertKind.DRIVE_FAULT:
      return "Drive failing";
    case MachineAlertKind.DRIVE_SPARE_LOW:
      return "Drive low on spare";
    case MachineAlertKind.DRIVE_WORN:
      return "Drive nearly worn out";
    case MachineAlertKind.DRIVE_WORN_OUT:
      return "Drive worn out";
    default:
      return "Machine problem";
  }
}

/** How long something lasted: "7 min", "3 h 20 min". */
export function lasted(fromMs: number, toMs: number): string {
  const mins = Math.max(1, Math.round((toMs - fromMs) / 60_000));
  if (mins < 60) return `${mins} min`;
  const hours = Math.floor(mins / 60);
  if (hours >= 48) return `${Math.round(hours / 24)} days`;
  return mins % 60 ? `${hours} h ${mins % 60} min` : `${hours} h`;
}

function driveDetail(alert: AlertReading): string {
  switch (alert.kind) {
    case MachineAlertKind.DRIVE_ERRORS:
      return `${alert.volume}: ${alert.value.toLocaleString()} read or write ${alert.value === 1 ? "error" : "errors"}`;
    case MachineAlertKind.DRIVE_FAULT:
      return `${alert.volume} reports that it is failing`;
    case MachineAlertKind.DRIVE_SPARE_LOW:
      return `${alert.volume}: ${percent(1 - alert.value)} of its spare left`;
    case MachineAlertKind.DRIVE_WORN:
    case MachineAlertKind.DRIVE_WORN_OUT:
      return `${alert.volume}: ${percent(alert.value)} of its rated life used`;
    default:
      return "";
  }
}

/** What it measured, and how long it lasted once it is over. */
export function machineAlertDetail(alert: AlertReading, startedMs: number, endedMs: number | null): string {
  const parts: string[] = [];
  const over = endedMs !== null;
  if (alert.kind === MachineAlertKind.DISK_FULL) {
    parts.push(`${percent(over ? alert.peak : alert.value)} used${alert.volume ? ` (${alert.volume})` : ""}`);
  }
  if (alert.kind === MachineAlertKind.DISK_SATURATED) {
    parts.push(`everything waited for the disk ${percent(alert.peak)} of the time at worst`);
  }
  const drive = driveDetail(alert);
  if (drive) parts.push(drive);
  if (over) parts.push(`over after ${lasted(startedMs, endedMs)}`);
  return parts.join(" · ");
}
