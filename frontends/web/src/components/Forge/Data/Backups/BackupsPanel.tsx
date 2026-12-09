// Copyright (c) 2026 Reliant Labs

/**
 * A database card's backup details, collapsed by default under the card's
 * facts: the retention (and how much of it the window has reached), the next
 * and last backups, continuous (WAL) archiving, the restorable window as a bar, and the
 * recent base backups. Read-only: restoring is a later change (R-2).
 */

import { useId, useState, type ReactNode } from "react";
import { ChevronDown, ChevronRight } from "lucide-react";

import DataTable, { type DataTableColumn } from "@/components/forge-ui/data_table";
import Status, { type StatusTone } from "@/components/forge-ui/status";
import Tooltip from "@/components/forge-ui/tooltip";
import { formatAbsoluteTime, formatRelativeTime } from "@/lib/relativeTime";
import { cn } from "@/lib/utils";

import { formatBytes } from "../../Observability/format";
import {
  BACKUP_KIND_LABEL,
  BACKUP_STATUS_LABEL,
  retentionText,
  type ArchivingState,
  type BackupRow,
  type BackupStatus,
  type BackupsView,
} from "./backupsModel";
import { RestoreWindowBar } from "./RestoreWindowBar";

const STATUS_TONE: Record<BackupStatus, StatusTone> = {
  completed: "success",
  running: "neutral",
  failed: "danger",
  unknown: "neutral",
};

const ARCHIVING: Record<ArchivingState, { tone: StatusTone; label: string }> = {
  healthy: { tone: "success", label: "Healthy" },
  broken: { tone: "danger", label: "Not archiving" },
  unknown: { tone: "neutral", label: "Not reported" },
};

type TableRow = { key: string; backup: BackupRow };

/** A time as "3 hours ago", with the full local time on hover. */
function When({ at }: { at: string }) {
  return <span title={formatAbsoluteTime(at)}>{formatRelativeTime(at)}</span>;
}

const COLUMNS: DataTableColumn<TableRow>[] = [
  { key: "at", header: "When", render: (_, { backup }) => <When at={backup.at} /> },
  { key: "kind", header: "Kind", render: (_, { backup }) => BACKUP_KIND_LABEL[backup.kind] },
  {
    key: "status",
    header: "Status",
    render: (_, { backup }) => {
      const status = <Status tone={STATUS_TONE[backup.status]} label={BACKUP_STATUS_LABEL[backup.status]} busy={backup.status === "running"} size="sm" />;
      return backup.error ? <Tooltip content={backup.error}>{status}</Tooltip> : status;
    },
  },
  { key: "size", header: "Size", numeric: true, render: (_, { backup }) => (backup.sizeBytes !== null ? formatBytes(backup.sizeBytes) : "—") },
];

export function BackupsPanel({ view }: { view: BackupsView }) {
  const [open, setOpen] = useState(false);
  const id = useId();
  return (
    <div className="mt-4 border-t border-border-subtle pt-3" data-testid="backups-panel">
      <button
        type="button"
        aria-expanded={open}
        aria-controls={open ? id : undefined}
        onClick={() => setOpen((was) => !was)}
        className="inline-flex items-center gap-1.5 rounded-md text-ui text-ink-muted hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
      >
        {open ? <ChevronDown className="size-3.5" aria-hidden="true" /> : <ChevronRight className="size-3.5" aria-hidden="true" />}
        Backup details
      </button>
      {open && (
        <div id={id} className="mt-3 space-y-4" data-testid="backups-panel-body">
          <BackupsDetails view={view} />
        </div>
      )}
    </div>
  );
}

function BackupsDetails({ view }: { view: BackupsView }) {
  if (view.health === "inactive") {
    return <p className="text-ui text-ink-muted">This environment does not back its databases up, so there is nothing to restore from.</p>;
  }
  const retention = retentionText(view);
  const archiving = ARCHIVING[view.archiving];
  const fields: { label: string; value: ReactNode; wide?: boolean }[] = [
    { label: "Kept for", value: retention ?? "—" },
    { label: "Next backup", value: view.nextBackup ? <When at={view.nextBackup} /> : "Not scheduled" },
    { label: "Last backup", value: view.lastBackup ? <LastBackup row={view.lastBackup} /> : "None yet" },
    { label: "Continuous archiving", value: <Status tone={archiving.tone} label={archiving.label} /> },
    ...(view.lastError ? [{ label: "Last error", value: <span className="break-words font-mono text-code">{view.lastError}</span>, wide: true }] : []),
  ];
  return (
    <>
      {view.window ? (
        <RestoreWindowBar view={view} />
      ) : (
        view.lastCompleted && (
          <p className="text-meta text-ink-muted" data-testid="restore-window-unreported">
            The platform does not report this database&apos;s restorable window yet.
          </p>
        )
      )}
      <dl className="grid grid-cols-2 gap-x-6 gap-y-3 lg:grid-cols-4">
        {fields.map((field) => (
          <div key={field.label} className={cn("min-w-0 space-y-1", field.wide && "col-span-2 lg:col-span-4")}>
            <dt className="text-meta text-ink-muted">{field.label}</dt>
            <dd className="text-ui text-ink">{field.value}</dd>
          </div>
        ))}
      </dl>
      {view.rows.length > 0 ? (
        // An inset well, not a card in a card (web-styling, Elevation).
        <div className="overflow-hidden rounded-xl border border-border/60 bg-surface-sunken">
          <DataTable<TableRow>
            flush
            compact
            ariaLabel="Recent backups"
            columns={COLUMNS}
            data={view.rows.map((backup) => ({ key: backup.at, backup }))}
            getRowKey={(row) => row.key}
          />
        </div>
      ) : (
        <p className="text-ui text-ink-muted">No backup has run yet. The first one starts shortly after the database is created.</p>
      )}
    </>
  );
}

function LastBackup({ row }: { row: BackupRow }) {
  return (
    <span className="inline-flex items-center gap-2">
      <When at={row.at} />
      {row.status !== "completed" && <Status tone={STATUS_TONE[row.status]} label={BACKUP_STATUS_LABEL[row.status].toLowerCase()} size="sm" />}
    </span>
  );
}
