// Copyright (c) 2026 Reliant Labs

/**
 * A database card's backup details, collapsed by default under the card's
 * facts: the retention (and how much of it the window has reached), the next
 * and last backups, continuous (WAL) archiving, the backup storage, the
 * restorable window as a bar, and the recent base backups.
 *
 * Given where the database lives (`restore`), the panel also restores it
 * (R-2): a Restore button beside the toggle (RestoreDialog), and the copies
 * restored from it (RestoredCopies), always shown because they expire. A
 * control plane without restores (ListDatabaseRestores Unimplemented) shows
 * neither, as before.
 */

import { useId, useMemo, useState, type ReactNode } from "react";
import { ChevronDown, ChevronRight, History } from "lucide-react";

import Button from "@/components/forge-ui/button";
import DataTable, { type DataTableColumn } from "@/components/forge-ui/data_table";
import Status, { type StatusTone } from "@/components/forge-ui/status";
import Tooltip from "@/components/forge-ui/tooltip";
import { StorageProduct } from "@/gen/controlplane/services/billing/v1/billing_pb";
import { formatAbsoluteTime, formatRelativeTime } from "@/lib/relativeTime";
import { cn } from "@/lib/utils";

import { formatBytes } from "../../Observability/format";
import { useOrgAuthority } from "../../orgAuthority";
import { storageProductLabel } from "../../../Usage/storageUsageModel";
import {
  BACKUP_KIND_LABEL,
  BACKUP_STATUS_LABEL,
  retentionText,
  type ArchivingState,
  type BackupRow,
  type BackupStatus,
  type BackupsView,
} from "./backupsModel";
import { RestoreDialog, type RestoreSource } from "./RestoreDialog";
import { RestoredCopies } from "./RestoredCopies";
import { activeRestoreCount, namesHeldByRestores, restoreAvailability, restoredCopiesOf } from "./restoreModel";
import { RestoreWindowBar } from "./RestoreWindowBar";
import { useDatabaseRestores } from "./useDatabaseRestores";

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

/** Where the database lives, for restoring it: everything RestoreDialog needs but the names, plus the environment's other databases. */
export interface BackupsRestoreContext extends Omit<RestoreSource, "taken"> {
  /** The environment's databases (this one included): a restored copy cannot take their names. */
  siblings: readonly string[];
}

export function BackupsPanel({ view, restore }: { view: BackupsView; restore?: BackupsRestoreContext }) {
  return restore ? <RestorablePanel view={view} restore={restore} /> : <PanelFrame view={view} />;
}

/** The panel with its Restore action and restored copies, read from the environment's restores. */
function RestorablePanel({ view, restore }: { view: BackupsView; restore: BackupsRestoreContext }) {
  const restores = useDatabaseRestores({ orgId: restore.orgId, project: restore.project, environment: restore.environment });
  const authority = useOrgAuthority();
  const [dialog, setDialog] = useState(false);
  const list = useMemo(() => (restores.state === "ready" ? restores.restores : []), [restores]);
  // An unreadable list still offers Restore: the server decides, and says why if not.
  const active = restores.state === "ready" ? activeRestoreCount(list) : restores.state === "error" ? 0 : null;
  const availability = restoreAvailability(view, authority, active);
  const copies = useMemo(() => restoredCopiesOf(list, restore.database), [list, restore.database]);
  const taken = useMemo(() => new Set([...restore.siblings, ...namesHeldByRestores(list)]), [restore.siblings, list]);
  const source: RestoreSource = {
    orgId: restore.orgId,
    project: restore.project,
    environment: restore.environment,
    environmentId: restore.environmentId,
    database: restore.database,
    storageGib: restore.storageGib,
    taken,
  };
  return (
    <PanelFrame
      view={view}
      action={
        availability.show && (
          <span className="inline-flex flex-wrap items-center justify-end gap-2">
            {availability.disabledReason && (
              <span className="text-meta text-ink-muted" data-testid="restore-unavailable">
                {availability.disabledReason}
              </span>
            )}
            <Button
              variant="outline"
              size="sm"
              leftIcon={<History aria-hidden="true" />}
              disabled={!!availability.disabledReason}
              onClick={() => setDialog(true)}
              data-testid="restore-open"
            >
              Restore…
            </Button>
          </span>
        )
      }
      copies={<RestoredCopies copies={copies} orgId={restore.orgId} environment={restore.environment} environmentId={restore.environmentId} authority={authority} />}
    >
      <RestoreDialog open={dialog} onClose={() => setDialog(false)} source={source} view={view} />
    </PanelFrame>
  );
}

function PanelFrame({ view, action, copies, children }: { view: BackupsView; action?: ReactNode; copies?: ReactNode; children?: ReactNode }) {
  const [open, setOpen] = useState(false);
  const id = useId();
  return (
    <div className="mt-4 space-y-3 border-t border-border-subtle pt-3" data-testid="backups-panel">
      <div className="flex flex-wrap items-center gap-3">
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
        <span className="flex-1" />
        {action}
      </div>
      {view.restored && (
        <p className="text-meta text-ink-muted" data-testid="backups-restored-copy">
          A restored copy, not declared in main.k: adopt or discard it under Restored copies on the database it was restored from.
        </p>
      )}
      {open && (
        <div id={id} className="space-y-4" data-testid="backups-panel-body">
          <BackupsDetails view={view} />
        </div>
      )}
      {copies}
      {children}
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
    { label: "Backup storage", value: <BackupStorage view={view} /> },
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

/** What the backups occupy, as Usage counts it (the org's storage pool, under "Database backups"). */
function BackupStorage({ view }: { view: BackupsView }) {
  if (view.backupBytes === null || !view.backupBytesMeasuredAt) return <span className="text-ink-muted">Not measured yet</span>;
  const product = storageProductLabel(StorageProduct.DATABASE_BACKUPS);
  return (
    <span
      className="inline-flex flex-col"
      title={`Measured ${formatRelativeTime(view.backupBytesMeasuredAt)} (${formatAbsoluteTime(view.backupBytesMeasuredAt)}). Counts toward the org's storage, listed in Usage as ${product}.`}
      data-testid="backup-storage"
    >
      <span className="tabular-nums">{formatBytes(view.backupBytes)}</span>
      <span className="text-meta text-ink-muted">{product} in Usage</span>
    </span>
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
