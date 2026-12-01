// Copyright (c) 2026 Reliant Labs

/**
 * The Backups fact on a database card: one line answering "could I restore
 * this?" (backupsModel.backupsSummary). An older control plane, or one that
 * does not track the database, keeps today's "Coming soon".
 */

import Status from "@/components/forge-ui/status";
import { formatAbsoluteTime } from "@/lib/relativeTime";

import { backupsSummary, type BackupsView, type SummaryTone } from "./backupsModel";
import type { ManagedDatabaseState } from "../useManagedDatabase";

/** As Status tints its word: only warning and danger take a colour. */
const WORD_TINT: Record<SummaryTone, string> = {
  success: "",
  warning: "text-warning-ink",
  danger: "text-danger-ink",
  neutral: "",
};

/** The hover detail behind the one line: the absolute times and the error, verbatim. */
function summaryDetail(view: BackupsView): string {
  const parts: string[] = [];
  if (view.health === "inactive") parts.push("This environment does not back its databases up, so there is nothing to restore from.");
  if (view.window) parts.push(`Restorable from ${formatAbsoluteTime(view.window.earliest)} to ${view.window.latestIsNow ? "now" : formatAbsoluteTime(view.window.latest)}.`);
  if (view.lastError) parts.push(`Last error: ${view.lastError}`);
  return parts.join(" ");
}

export function BackupsSummary({ database }: { database: ManagedDatabaseState }) {
  switch (database.state) {
    case "loading":
      return <span className="inline-block h-4 w-28 animate-pulse rounded-md bg-surface-sunken motion-reduce:animate-none" aria-label="Loading backups" />;
    case "unavailable":
      return <span className="text-ink-muted">Coming soon</span>;
    case "error":
      return (
        <span className="text-ink-muted" title={database.error.message} data-testid="backups-summary-error">
          Couldn&apos;t read backups
        </span>
      );
    case "ready": {
      const view = database.backups;
      const summary = backupsSummary(view);
      // Status's own label never wraps, and this sentence must in a narrow
      // grid cell: the dot is Status's (decorative), the words are ours.
      return (
        <span className="inline-flex items-start gap-2" title={summaryDetail(view) || undefined} data-testid="backups-summary" data-health={view.health}>
          <Status tone={summary.tone} className="mt-1.5" />
          <span className={WORD_TINT[summary.tone]}>{summary.text}</span>
        </span>
      );
    }
  }
}
