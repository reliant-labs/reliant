// Copyright (c) 2026 Reliant Labs

/**
 * A managed database's LIVE STATUS, from GetManagedDatabase's phase: the
 * operator's word on whether the database is serving, as opposed to the
 * deploy's verdict beside it (whether the deploy created it and keeps it in
 * step). Pure, so the card's words are tested here.
 */

import { timestampDate } from "@bufbuild/protobuf/wkt";

import { ManagedDatabasePhase, type ManagedDatabase } from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import { formatAbsoluteTime } from "@/lib/relativeTime";

export interface DatabaseLiveStatus {
  tone: "success" | "warning" | "danger" | "neutral";
  label: string;
  /** Mid-change (provisioning, deleting): the dot is a spinner. */
  busy: boolean;
  /** The hover detail: why it is in its phase, since when it is ready, its engine and size. */
  detail: string;
}

const PHASES: Record<ManagedDatabasePhase, Omit<DatabaseLiveStatus, "detail">> = {
  [ManagedDatabasePhase.UNSPECIFIED]: { tone: "neutral", label: "Unknown", busy: false },
  [ManagedDatabasePhase.PROVISIONING]: { tone: "neutral", label: "Provisioning", busy: true },
  [ManagedDatabasePhase.READY]: { tone: "success", label: "Ready", busy: false },
  [ManagedDatabasePhase.DEGRADED]: { tone: "warning", label: "Degraded", busy: false },
  [ManagedDatabasePhase.FAILED]: { tone: "danger", label: "Failed", busy: false },
  [ManagedDatabasePhase.DELETING]: { tone: "neutral", label: "Deleting", busy: true },
};

export function databaseLiveStatus(db: ManagedDatabase): DatabaseLiveStatus {
  const phase = PHASES[db.phase] ?? PHASES[ManagedDatabasePhase.UNSPECIFIED];
  const facts: string[] = [];
  if (db.message) facts.push(db.message);
  if (db.phase === ManagedDatabasePhase.READY && db.readyAt) facts.push(`Ready since ${formatAbsoluteTime(timestampDate(db.readyAt).toISOString())}.`);
  const engine = [db.postgresVersion && `Postgres ${db.postgresVersion}`, db.instances > 1 ? `${db.instances} instances` : db.instances === 1 ? "1 instance" : "", db.storageGibBound > 0 && `${db.storageGibBound} GiB each`].filter(Boolean);
  if (engine.length > 0) facts.push(`${engine.join(", ")}.`);
  return { ...phase, detail: facts.join(" ") };
}
