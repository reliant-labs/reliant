// Copyright (c) 2026 Reliant Labs

/**
 * Restore a database to a point in time, AS A NEW DATABASE (restoreModel.ts):
 * pick the moment (the latest archived write, any moment in the restorable
 * window, or a base backup), name the copy, and send
 * DeployService.RestoreManagedDatabase. The app keeps using the source; the
 * dialog says so before anything is sent, and again once it is.
 *
 * The server asks for a step-up (a one-time code, purpose DATABASE_RESTORE)
 * before every restore, protected environment or not. The request is
 * validated first, so the code is only asked for a restore that would be
 * accepted; the step-up panel then takes the dialog's place (one modal,
 * never two stacked) and the restore is sent again once the code is
 * confirmed (useStepUpGate).
 */

import { useId, useMemo, useState } from "react";
import { Info } from "lucide-react";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";

import Button from "@/components/forge-ui/button";
import { FormError, FormField } from "@/components/forge-ui/form";
import Input from "@/components/forge-ui/input";
import Label from "@/components/forge-ui/label";
import Modal from "@/components/forge-ui/modal";
import type { DatabaseRestore } from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import { StepUpPurpose } from "@/gen/controlplane/services/secret_store/v1/secret_store_pb";
import { useRestoreManagedDatabase } from "@/hooks/controlplane/deploy-service-hooks_gen";
import { formatAbsoluteTime } from "@/lib/relativeTime";
import { orgRequest } from "@/lib/orgScope";
import { cn } from "@/lib/utils";
import { isStepUpRequired } from "@/services/forge/stepUp";

import { refusalText } from "../../orgAuthority";
import { StepUpPanel } from "../../Secrets/StepUpDialog";
import { isStepUpCancelled, useStepUpGate } from "../../Secrets/useStepUpGate";
import { formatBytes } from "../../Observability/format";
import { BACKUP_KIND_LABEL, type BackupsView } from "./backupsModel";
import {
  RESTORE_NEEDS_ADMIN,
  defaultRestoreName,
  localTimeZone,
  pickedMoment,
  pointIsRecent,
  pointProblem,
  restorableBackups,
  targetNameProblem,
  toLocalInputValue,
  type RestorePoint,
} from "./restoreModel";
import { RestoreWindowBar } from "./RestoreWindowBar";

const HOUR_MS = 60 * 60 * 1000;

/** The database a restore starts from, and where it lives. */
export interface RestoreSource {
  orgId: string | null;
  /** The forge project (app). */
  project: string;
  environment: string;
  /** The environment's id: the step-up is the environment's. */
  environmentId: string;
  /** The declared database restored from. */
  database: string;
  /** The source's volume size (GiB): the copy is made the same size. Null when not reported. */
  storageGib: number | null;
  /** Every name the copy cannot take: the environment's databases and its restores' copies. */
  taken: ReadonlySet<string>;
}

export interface RestoreDialogProps {
  open: boolean;
  onClose: () => void;
  source: RestoreSource;
  view: BackupsView;
  /** Overridable for tests and the preview harness. */
  now?: () => number;
}

export function RestoreDialog({ open, onClose, source, view, now = Date.now }: RestoreDialogProps) {
  // Mounted only while open: every opening starts from the defaults, and the
  // step-up gate (with any held restore) goes away with the dialog.
  return open ? <RestoreDialogOpen onClose={onClose} source={source} view={view} now={now} /> : null;
}

function RestoreDialogOpen({ onClose, source, view, now }: { onClose: () => void; source: RestoreSource; view: BackupsView; now: () => number }) {
  const opened = useMemo(() => now(), [now]);
  const gate = useStepUpGate(source.environmentId, { purpose: StepUpPurpose.DATABASE_RESTORE });
  const restore = useRestoreManagedDatabase();
  const backups = useMemo(() => restorableBackups(view.rows, view.window), [view.rows, view.window]);

  const [kind, setKind] = useState<RestorePoint["kind"]>("latest");
  // The picker opens an hour back (inside the window), the commonest "undo what just happened".
  const [timeValue, setTimeValue] = useState(() => {
    const earliest = view.window ? Date.parse(view.window.earliest) : opened;
    return toLocalInputValue(Math.max(earliest, opened - HOUR_MS));
  });
  const [backupAt, setBackupAt] = useState<string>(backups[0]?.at ?? "");
  const [name, setName] = useState(() => defaultRestoreName(source.database, opened));
  const [error, setError] = useState<unknown>(null);
  const [done, setDone] = useState<DatabaseRestore | null>(null);

  const point: RestorePoint =
    kind === "latest" ? { kind } : kind === "time" ? { kind, at: pickedMoment(timeValue, view.window) } : { kind, at: Date.parse(backupAt) };
  const clock = now();
  const pointError = pointProblem(point, view.window, clock);
  const nameError = targetNameProblem(name, source.taken);
  const pending = restore.isPending || gate.state.phase === "retrying";

  async function submit() {
    if (pointError || nameError || pending) return;
    setError(null);
    const request = orgRequest(
      {
        project: source.project,
        environment: source.environment,
        sourceDatabase: source.database,
        targetDatabase: name,
        ...(point.kind === "latest" ? {} : { pointInTime: timestampFromMs(point.at) }),
      },
      source.orgId,
    );
    try {
      const res = await gate.run(() => restore.mutateAsync(request));
      setDone(res.restore ?? null);
    } catch (err) {
      if (!isStepUpCancelled(err)) setError(err);
    }
  }

  const stepping = gate.isOpen;
  const title = stepping ? "Confirm it's you" : done ? `Restoring ${done.targetDatabase || name}` : `Restore ${source.database}`;
  return (
    <Modal
      open
      onClose={() => {
        if (stepping) gate.cancel();
        else if (!pending) onClose();
      }}
      size="lg"
      title={title}
      // A misclick outside must not throw away a half-filled form or a code.
      closeOnOverlay={false}
      footer={
        stepping ? undefined : done ? (
          <Button variant="primary" size="sm" onClick={onClose} data-testid="restore-done-close">
            Close
          </Button>
        ) : (
          <>
            <Button variant="outline" size="sm" onClick={onClose} disabled={pending}>
              Cancel
            </Button>
            <Button
              variant="primary"
              size="sm"
              onClick={() => void submit()}
              disabled={!!pointError || !!nameError}
              loading={pending}
              data-testid="restore-submit"
            >
              Restore to a new database
            </Button>
          </>
        )
      }
    >
      {stepping && <StepUpPanel gate={gate} env={source.environment} />}
      {done ? (
        <RestoreSent restore={done} source={source.database} />
      ) : (
        <form
          className={cn("space-y-5 text-ui text-ink", stepping && "hidden")}
          data-testid="restore-dialog"
          onSubmit={(event) => {
            event.preventDefault();
            void submit();
          }}
        >
          <Separate source={source.database} />
          <PointPicker
            view={view}
            kind={kind}
            onKind={setKind}
            timeValue={timeValue}
            onTime={setTimeValue}
            backups={backups}
            backupAt={backupAt}
            onBackup={setBackupAt}
            error={pointError}
            recent={!pointError && pointIsRecent(point, clock)}
            now={clock}
          />
          <FormField className="space-y-1.5">
            <Label>Name of the new database</Label>
            <Input
              value={name}
              onChange={(event) => setName(event.target.value.trim())}
              invalid={!!nameError}
              autoComplete="off"
              spellCheck={false}
              className="font-mono"
              data-testid="restore-name"
            />
            {nameError ? (
              <FormError message={nameError} />
            ) : (
              <p className="text-meta text-ink-muted">
                {source.storageGib
                  ? `A database of its own, ${source.storageGib} GiB like ${source.database}. It bills like any database while it exists.`
                  : "A database of its own. It bills like any database while it exists."}
              </p>
            )}
          </FormField>
          {error !== null && !isStepUpRequired(error) && (
            <p role="alert" className="text-ui text-danger-ink" data-testid="restore-error">
              {refusalText(error, RESTORE_NEEDS_ADMIN)}
            </p>
          )}
          {/* Enter in the name field submits; the footer holds the visible button. */}
          <button type="submit" hidden aria-hidden="true" tabIndex={-1} />
        </form>
      )}
    </Modal>
  );
}

/** What a restore does, before it is asked for: a separate copy; the app is untouched. */
function Separate({ source }: { source: string }) {
  return (
    <div className="flex gap-2.5 rounded-md border border-border/60 bg-surface-sunken px-3 py-2.5" data-testid="restore-separate">
      <Info className="mt-0.5 size-3.5 shrink-0 text-ink-muted" aria-hidden="true" />
      <p className="text-ui text-ink-muted">
        This creates a <span className="text-ink">separate copy</span> of <span className="font-mono text-ink">{source}</span> as it was at the
        moment you pick. <span className="font-mono text-ink">{source}</span> is not changed, and your app keeps using it until you adopt the copy
        into the app. A copy you don&apos;t adopt is discarded 14 days after it is ready.
      </p>
    </div>
  );
}

function PointPicker({
  view,
  kind,
  onKind,
  timeValue,
  onTime,
  backups,
  backupAt,
  onBackup,
  error,
  recent,
  now,
}: {
  view: BackupsView;
  kind: RestorePoint["kind"];
  onKind: (kind: RestorePoint["kind"]) => void;
  timeValue: string;
  onTime: (value: string) => void;
  backups: ReturnType<typeof restorableBackups>;
  backupAt: string;
  onBackup: (at: string) => void;
  error: string | null;
  recent: boolean;
  now: number;
}) {
  const id = useId();
  const span = view.window;
  const options: { kind: RestorePoint["kind"]; label: string; detail: string }[] = [
    { kind: "latest", label: "The latest point", detail: span?.latestIsNow === false ? "The newest write that reached the backup store." : "Now, less any writes not archived yet." },
    ...(span ? [{ kind: "time" as const, label: "A moment", detail: "Any moment in the restorable window." }] : []),
    ...(backups.length > 0 ? [{ kind: "backup" as const, label: "A backup", detail: "The moment a base backup finished." }] : []),
  ];
  return (
    <fieldset className="space-y-3" data-testid="restore-point">
      <legend className="mb-2 text-ui font-medium text-ink">Restore to</legend>
      {span && <RestoreWindowBar view={view} />}
      <div className="space-y-2" role="radiogroup">
        {options.map((option) => (
          <label key={option.kind} className="flex cursor-pointer items-start gap-2.5" data-testid={`restore-point-${option.kind}`}>
            <input
              type="radio"
              name={`${id}-point`}
              value={option.kind}
              checked={kind === option.kind}
              onChange={() => onKind(option.kind)}
              className="mt-1 accent-primary focus-visible:ring-2 focus-visible:ring-ring"
            />
            <span className="min-w-0">
              <span className="block text-ui text-ink">{option.label}</span>
              <span className="block text-meta text-ink-muted">{option.detail}</span>
            </span>
          </label>
        ))}
      </div>
      {kind === "time" && span && (
        <div className="space-y-1.5 pl-6">
          <Input
            type="datetime-local"
            aria-label="Moment to restore to"
            value={timeValue}
            min={toLocalInputValue(Date.parse(span.earliest))}
            max={toLocalInputValue(span.latestIsNow ? now : Date.parse(span.latest))}
            step={60}
            onChange={(event) => onTime(event.target.value)}
            invalid={!!error}
            className="w-auto tabular-nums"
            data-testid="restore-time"
          />
          <p className="text-meta text-ink-muted">
            From {formatAbsoluteTime(span.earliest)} to {span.latestIsNow ? "now" : formatAbsoluteTime(span.latest)}. Times are in {localTimeZone()}.
          </p>
        </div>
      )}
      {kind === "backup" && backups.length > 0 && (
        <div className="pl-6">
          <select
            aria-label="Backup to restore to"
            value={backupAt}
            onChange={(event) => onBackup(event.target.value)}
            className="h-8 rounded-md border border-border bg-surface px-2.5 text-ui text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            data-testid="restore-backup"
          >
            {backups.map((row) => (
              <option key={row.at} value={row.at}>
                {formatAbsoluteTime(row.at)} · {BACKUP_KIND_LABEL[row.kind]}
                {row.sizeBytes !== null ? ` · ${formatBytes(row.sizeBytes)}` : ""}
              </option>
            ))}
          </select>
        </div>
      )}
      {error ? (
        <FormError message={error} />
      ) : (
        recent && (
          <p className="text-meta text-ink-muted" data-testid="restore-recent">
            The last few minutes may not be archived yet: the copy stops at the newest write that was.
          </p>
        )
      )}
    </fieldset>
  );
}

/** After the restore was accepted: what happens next, and that the app is untouched. */
function RestoreSent({ restore, source }: { restore: DatabaseRestore; source: string }) {
  return (
    <div className="space-y-3 text-ui text-ink-muted" data-testid="restore-sent">
      <p>
        <span className="font-mono text-ink">{restore.targetDatabase}</span> is being restored from{" "}
        <span className="font-mono text-ink">{restore.sourceDatabase || source}</span>. It usually takes a few minutes, and shows under Restored copies
        on {source}&apos;s card, Ready when it is done.
      </p>
      <p>
        Your app keeps using <span className="font-mono text-ink">{restore.sourceDatabase || source}</span>. To make the copy part of the app, adopt it
        from that list once it is ready; otherwise it is discarded 14 days after.
      </p>
    </div>
  );
}
