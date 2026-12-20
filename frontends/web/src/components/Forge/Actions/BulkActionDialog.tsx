// Copyright (c) 2026 Reliant Labs

/**
 * One admin action over a saved view's rows, as one batch
 * (InvokeAdminActionBatch), in this order:
 *
 *   1. the action: those whose subject is the view's table, each with how
 *      many rows it runs on at once (its bulk_max_rows, already the smallest
 *      of the rpc's, the environment's and 1000). A dangerous action never
 *      runs in bulk, and one with no cap is not bulk-runnable: both are
 *      listed, disabled, saying why;
 *   2. the rows: the view's filters and sort, every column, read up to one
 *      past the cap (useBrowseRows; audited reads, like the grid's). A view
 *      over the cap is refused here, before anything is sent: narrow it;
 *   3. the values every row shares (the fields no row fills), then the
 *      requests: one per row, its `from_row` fields from that row. A row
 *      missing a prefilled column is skipped and listed, never sent blank;
 *   4. a dry run first when the action supports one (required: the real run
 *      waits for a finished dry run of exactly these requests); otherwise the
 *      requests themselves are the preview;
 *   5. the confirmation (reason, typed environment name) and the batch,
 *      then each row's run as it goes, read again until nothing moves
 *      without a person (useAdminBatchRuns).
 *
 * Each attempt has one idempotency key per row, so re-sending a batch whose
 * answer was lost answers the same runs; a dry run and the real run never
 * share keys.
 */

import { useEffect, useMemo, useRef, useState } from "react";
import { TriangleAlert } from "lucide-react";

import AlertBanner from "@/components/forge-ui/alert_banner";
import Button from "@/components/forge-ui/button";
import Modal from "@/components/forge-ui/modal";
import ProgressBar from "@/components/forge-ui/progress_bar";
import { ProtoFieldRenderer } from "@/components/workflow/ProtoFieldRenderer";
import { useAdminBatchRuns, useRunAdminActionBatch } from "@/hooks/admin-action-queries";
import { cn } from "@/lib/utils";
import type { AdminActionView, AdminBatchResult, AdminRunView } from "@/services/controlPlane/adminActions/adminActionsApi";
import type { DataAccessConfirmation, DbTable } from "@/services/controlPlane/observability/appDatabaseApi";

import "@/components/workflow/config/config-panel.css";

import { qualifiedName, rowLabel, rowRecord } from "../Data/dataLinks-model";
import { DataError, DataLoading } from "../Data/DataStates";
import { browseRequestOf, type DataSearch } from "../Data/dataUrl-model";
import { useBrowseRows } from "../Data/useDataBrowser";
import { RunStatus } from "./AdminActionBits";
import { AdminActionConfirmDialog, type ConfirmAnswers } from "./AdminActionConfirmDialog";
import { adminActionForm, formErrors, initialValues, newIdempotencyKey, type AdminForm } from "./adminActionForm";
import { approvalProgress, type InvokeFailure } from "./adminActionsModel";
import { batchFailure, batchProgress, batchSettled, bulkCap, bulkCheck, bulkPlan, rowObject, runsByKey, type BulkItem } from "./rowActionsModel";

export interface BulkActionDialogProps {
  env: { id: string; name: string };
  database: string;
  table: DbTable;
  /** The saved view as it stands: its filters and sort choose the rows. */
  search: DataSearch;
  access?: DataAccessConfirmation;
  /** The actions whose subject is the table. */
  actions: readonly AdminActionView[];
  /** The release the actions were read from. */
  releaseId: string;
  onClose: () => void;
}

export function BulkActionDialog({ env, database, table, search, access, actions, releaseId, onClose }: BulkActionDialogProps) {
  const firstRunnable = actions.find((action) => bulkCheck(action, null, false, env.name).ok);
  const [procedure, setProcedure] = useState(firstRunnable?.procedure ?? "");
  const action = actions.find((candidate) => candidate.procedure === procedure) ?? null;
  return (
    <Modal
      open
      onClose={onClose}
      size="xl"
      title="Run an action on this view's rows"
      description={
        <>
          <span className="font-mono">{qualifiedName(table)}</span> in {env.name}, with the view&apos;s filters
        </>
      }
    >
      <div className="space-y-5" data-testid="bulk-action-dialog">
        <fieldset className="space-y-1.5">
          <legend className="mb-1 text-ui font-medium text-ink">Action</legend>
          {actions.map((candidate) => {
            const check = bulkCheck(candidate, null, false, env.name);
            return (
              <label
                key={candidate.procedure}
                className={cn("flex items-start gap-2 rounded-md px-2 py-1.5 text-ui", check.ok ? "cursor-pointer hover:bg-ink/5" : "cursor-not-allowed")}
                data-testid={`bulk-action-option-${candidate.method}`}
              >
                <input
                  type="radio"
                  name="bulk-action"
                  className="mt-1"
                  value={candidate.procedure}
                  checked={procedure === candidate.procedure}
                  disabled={!check.ok}
                  onChange={() => setProcedure(candidate.procedure)}
                />
                <span className="min-w-0">
                  <span className={cn("block", check.ok ? "text-ink" : "text-ink-muted", candidate.dangerous && "text-danger-ink")}>{candidate.label}</span>
                  <span className="block text-meta text-ink-muted" data-testid={`bulk-action-cap-${candidate.method}`}>
                    {check.ok ? `Up to ${check.cap.toLocaleString("en-US")} ${check.cap === 1 ? "row" : "rows"} at once` : check.text}
                  </span>
                </span>
              </label>
            );
          })}
        </fieldset>
        {action && (
          <BulkRows
            key={`${action.procedure}/${releaseId}/${action.schemaDigest}`}
            env={env}
            database={database}
            table={table}
            search={search}
            access={access}
            action={action}
            releaseId={releaseId}
            onClose={onClose}
          />
        )}
      </div>
    </Modal>
  );
}

/** Step 2: the view's rows, read up to one past the action's cap. */
function BulkRows({ env, database, table, search, access, action, releaseId, onClose }: Omit<BulkActionDialogProps, "actions"> & { action: AdminActionView }) {
  const cap = bulkCap(action);
  const input = useMemo(
    () => ({ ...browseRequestOf(search, table, { environmentId: env.id, database, count: "none", ...(access ? { access } : {}) }), columns: [], offset: 0 }),
    [search, table, env.id, database, access]
  );
  const read = useBrowseRows(input, cap);
  const rows = useMemo(() => (read.data ? read.data.rows.map((row, index) => rowObject(rowRecord(read.data!.columns, row), read.data!.columns.filter((_, i) => read.data!.truncatedCells[index]?.includes(i)).map((column) => column.name))) : []), [read.data]);
  if (read.error) {
    return <DataError error={read.error} env={env.name} subject={qualifiedName(table)} onRetry={() => void read.refetch()} retrying={read.isFetching} testId="bulk-rows-error" />;
  }
  if (!read.data) return <DataLoading rows={4} testId="bulk-rows-loading" label="Reading the view's rows" />;
  const check = bulkCheck(action, rows.length, read.data.more, env.name);
  if (!check.ok) {
    return (
      <p className="flex items-start gap-2 rounded-md border border-border bg-surface-sunken px-3 py-2 text-ui text-ink" data-testid="bulk-refused" data-refusal={check.refusal}>
        <TriangleAlert className="mt-0.5 h-4 w-4 shrink-0 text-warning-ink" aria-hidden="true" />
        <span>{check.text}</span>
      </p>
    );
  }
  return <BulkRun env={env} table={table} action={action} releaseId={releaseId} rows={rows} cap={cap} onClose={onClose} />;
}

interface SentBatch {
  dryRun: boolean;
  /** The requests it was built from, joined: a finished dry run admits the real run of exactly these. */
  signature: string;
  result: AdminBatchResult;
  items: BulkItem[];
}

/** Steps 3 to 5: the shared values, the requests, the dry run, the batch and its progress. */
function BulkRun({
  env,
  table,
  action,
  releaseId,
  rows,
  cap,
  onClose,
}: {
  env: { id: string; name: string };
  table: DbTable;
  action: AdminActionView;
  releaseId: string;
  rows: Record<string, unknown>[];
  cap: number;
  onClose: () => void;
}) {
  // The fields every row shares: those no row fills. A field a row fills is that row's, never typed once for all.
  const shared: AdminForm = useMemo(() => {
    const form = adminActionForm(action, rows[0]);
    return { ...form, fields: form.fields.filter((field) => !field.fromRow) };
  }, [action, rows]);
  const [values, setValues] = useState<Record<string, unknown>>(() => initialValues(shared));
  const [touched, setTouched] = useState(false);
  const errors = formErrors(shared, values);
  const hasErrors = Object.keys(errors).length > 0;
  // Keys are given per attempt, at send: these are the requests only.
  const plan = useMemo(() => bulkPlan(action, rows, values, () => ""), [action, rows, values]);
  const signature = plan.items.map((item) => item.requestJson).join("\n");
  const [dryRunFor, setDryRunFor] = useState<string | null>(null);
  const [confirming, setConfirming] = useState<{ dryRun: boolean } | null>(null);
  const [sent, setSent] = useState<SentBatch | null>(null);
  const [failure, setFailure] = useState<InvokeFailure | null>(null);
  const [lastReason, setLastReason] = useState("");
  const runner = useRunAdminActionBatch();
  const attempt = useRef<{ signature: string; dryRun: boolean; items: BulkItem[] } | null>(null);
  const needsDryRun = action.supportsDryRun && dryRunFor !== signature;
  const label = (index: number) => rowName(table, rows[index]!, index);

  const review = (dryRun: boolean) => {
    setTouched(true);
    if (hasErrors || plan.items.length === 0 || shared.unrenderable) return;
    setFailure(null);
    setConfirming({ dryRun });
  };

  const send = async (answers: ConfirmAnswers, dryRun: boolean) => {
    if (!attempt.current || attempt.current.signature !== signature || attempt.current.dryRun !== dryRun) {
      attempt.current = { signature, dryRun, items: plan.items.map((item) => ({ ...item, idempotencyKey: newIdempotencyKey() })) };
    }
    const items = attempt.current.items;
    try {
      const result = await runner.run({
        environmentId: env.id,
        procedure: action.procedure,
        items,
        reason: answers.reason,
        confirmEnv: answers.confirmEnv,
        dryRun,
        releaseId,
      });
      setSent({ dryRun, signature, result, items });
      setLastReason(answers.reason);
      attempt.current = null;
    } catch (error) {
      setFailure(batchFailure(error, env.name));
    }
    setConfirming(null);
  };

  if (sent && !sent.dryRun) {
    return <BatchProgressView env={env} action={action} sent={sent} label={label} onClose={onClose} />;
  }

  const first = plan.items[0];
  return (
    <div className="space-y-4" data-testid="bulk-run">
      <p className="text-ui text-ink" data-testid="bulk-row-count">
        {rows.length.toLocaleString("en-US")} {rows.length === 1 ? "row" : "rows"} in this view, of at most {cap.toLocaleString("en-US")} at once.
      </p>

      {shared.unrenderable ? (
        <p className="text-ui text-ink-muted" data-testid="bulk-unrenderable">
          This action&apos;s request schema is missing from its release, so its requests can&apos;t be built here.
        </p>
      ) : (
        shared.fields.length > 0 && (
          <div className="cpv2-scope space-y-3" data-testid="bulk-shared-fields">
            <p className="text-meta text-ink-muted">The same for every row</p>
            {shared.fields.map((field) => (
              <div key={field.name}>
                <ProtoFieldRenderer
                  schema={field.schema}
                  value={values[field.name]}
                  onChange={(next) => setValues((current) => ({ ...current, [field.name]: next }))}
                  hideCELToggle
                />
                {touched && errors[field.name] && (
                  <p role="alert" className="cpv2-field-error !mt-1" data-testid={`bulk-field-error-${field.name}`}>
                    {errors[field.name]}
                  </p>
                )}
              </div>
            ))}
          </div>
        )
      )}

      {plan.skipped.length > 0 && (
        <div className="space-y-1 text-ui" data-testid="bulk-skipped">
          <p className="text-ink">
            {plan.skipped.length.toLocaleString("en-US")} {plan.skipped.length === 1 ? "row is" : "rows are"} skipped: the action fills a field from a column that is empty, missing or truncated there.
          </p>
          <ul className="max-h-24 overflow-auto text-meta text-ink-muted">
            {plan.skipped.slice(0, 50).map((skip) => (
              <li key={skip.index}>
                {label(skip.index)}: no {skip.missing.join(", ")}
              </li>
            ))}
          </ul>
        </div>
      )}

      {first && (
        <details className="text-meta text-ink-muted" data-testid="bulk-preview">
          <summary className="cursor-pointer text-ui text-ink">
            The {plan.items.length.toLocaleString("en-US")} {plan.items.length === 1 ? "request" : "requests"}
          </summary>
          <ol className="mt-2 max-h-56 space-y-1 overflow-auto rounded-md border border-border bg-surface-sunken px-3 py-2 font-mono text-code text-ink">
            {plan.items.slice(0, 100).map((item) => (
              <li key={item.index} className="break-all">
                <span className="text-ink-muted">{label(item.index)} </span>
                {item.requestJson}
              </li>
            ))}
            {plan.items.length > 100 && <li className="text-ink-muted">and {(plan.items.length - 100).toLocaleString("en-US")} more</li>}
          </ol>
        </details>
      )}

      {sent?.dryRun && sent.signature === signature && <BatchProgressView env={env} action={action} sent={sent} label={label} onDryRunDone={() => setDryRunFor(sent.signature)} />}

      {failure && <AlertBanner variant="error" title={failure.title} message={failure.detail} data-testid="bulk-failure" />}

      <div className="flex flex-wrap items-center gap-2">
        {action.supportsDryRun && (
          <Button variant={needsDryRun ? "primary" : "outline"} onClick={() => review(true)} disabled={plan.items.length === 0 || shared.unrenderable} data-testid="bulk-dry-run">
            Dry run on {plan.items.length.toLocaleString("en-US")} {plan.items.length === 1 ? "row" : "rows"}
          </Button>
        )}
        <Button
          variant={needsDryRun ? "outline" : "primary"}
          onClick={() => review(false)}
          disabled={needsDryRun || plan.items.length === 0 || shared.unrenderable}
          data-testid="bulk-run-button"
        >
          {action.requiresApproval ? "Request approval for" : "Run on"} {plan.items.length.toLocaleString("en-US")} {plan.items.length === 1 ? "row" : "rows"}
        </Button>
        {needsDryRun && (
          <span className="text-meta text-ink-muted" data-testid="bulk-dry-run-first">
            Dry run these requests first: the run waits for one that finished.
          </span>
        )}
        {touched && hasErrors && <span className="text-meta text-danger-ink">Fix the fields above first.</span>}
      </div>

      {confirming && first && (
        <AdminActionConfirmDialog
          open
          action={action}
          env={env.name}
          dryRun={confirming.dryRun}
          requestJson={first.requestJson}
          count={plan.items.length}
          initialReason={lastReason}
          pending={runner.isPending}
          onConfirm={(answers) => void send(answers, confirming.dryRun)}
          onCancel={() => setConfirming(null)}
        />
      )}
    </div>
  );
}

/** A row's name in the lists: its key (`id 1042`), else its place in the view. */
function rowName(table: DbTable, row: Record<string, unknown>, index: number): string {
  if (table.primaryKey.length === 0) return `Row ${index + 1}`;
  return rowLabel(
    table,
    table.primaryKey.map((column) => {
      const value = row[column];
      return typeof value === "string" ? value : JSON.stringify(value ?? null);
    })
  );
}

/** A sent batch: its progress, then each row's run, read again until nothing moves without a person. */
function BatchProgressView({
  env,
  action,
  sent,
  label,
  onClose,
  onDryRunDone,
}: {
  env: { id: string; name: string };
  action: AdminActionView;
  sent: SentBatch;
  label: (index: number) => string;
  onClose?: () => void;
  onDryRunDone?: () => void;
}) {
  const total = sent.items.length;
  const read = useAdminBatchRuns(env.id, sent.result.batchId, (runs) => batchSettled(runs, total));
  // The batch's own answer covers the runs until the first read arrives.
  const runs: readonly AdminRunView[] = read.data && read.data.length > 0 ? read.data : sent.result.runs;
  const progress = batchProgress(runs, total);
  const byKey = useMemo(() => runsByKey(runs), [runs]);
  const waiting = runs.find((run) => run.status === "pending_approval");
  useEffect(() => {
    if (sent.dryRun && progress.done) onDryRunDone?.();
  }, [sent.dryRun, progress.done, onDryRunDone]);
  const what = sent.dryRun ? "Dry run" : action.label;

  return (
    <section className="space-y-3" aria-labelledby={`bulk-progress-${sent.result.batchId}`} data-testid={sent.dryRun ? "bulk-dry-run-progress" : "bulk-progress"}>
      <h3 id={`bulk-progress-${sent.result.batchId}`} className="text-section text-ink">
        {progress.done ? `${what} finished` : waiting ? `${what} is waiting for approval` : `${what} running`}
      </h3>
      <ProgressBar value={progress.ended} max={total} ariaLabel={`${progress.ended} of ${total} runs ended`} />
      <p className="text-ui text-ink" role="status" data-testid="bulk-progress-counts">
        {progress.ended.toLocaleString("en-US")} of {total.toLocaleString("en-US")} ended: {progress.succeeded.toLocaleString("en-US")} succeeded,{" "}
        {progress.failed.toLocaleString("en-US")} failed
        {progress.stopped > 0 && <>, {progress.stopped.toLocaleString("en-US")} declined, expired or withdrawn</>}
        {progress.inFlight > 0 && <>; {progress.inFlight.toLocaleString("en-US")} to go</>}
      </p>
      {waiting?.approval && (
        <p className="text-ui text-ink-muted" data-testid="bulk-waiting-approval">
          One approval covers the whole batch ({approvalProgress(waiting.approval)}). Approvers decide it under Admin actions, Waiting for approval; you can&apos;t approve your own.
        </p>
      )}
      <div className="max-h-64 overflow-auto rounded-md border border-border">
        <table className="w-full text-left text-ui" data-testid="bulk-progress-rows">
          <thead className="sticky top-0 bg-surface text-meta text-ink-muted">
            <tr className="border-b border-border-subtle">
              <th scope="col" className="px-3 py-1.5 font-medium">
                Row
              </th>
              <th scope="col" className="px-3 py-1.5 font-medium">
                Run
              </th>
            </tr>
          </thead>
          <tbody className="divide-y divide-border-subtle">
            {sent.items.map((item) => {
              const run = byKey.get(item.idempotencyKey);
              return (
                <tr key={item.idempotencyKey} data-testid={`bulk-row-${item.index}`}>
                  <td className="px-3 py-1.5 font-mono text-meta text-ink">{label(item.index)}</td>
                  <td className="px-3 py-1.5">
                    {run ? <RunStatus status={run.status} /> : <span className="text-meta text-ink-muted">Not read yet</span>}
                    {run?.status === "failed" && (run.connectCode || run.errorMessage) && (
                      <span className="block max-w-[28rem] truncate text-meta text-ink-muted" title={run.errorMessage}>
                        {[run.connectCode, run.errorMessage].filter(Boolean).join(": ")}
                      </span>
                    )}
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
      {onClose && batchSettled(runs, total) && (
        <div className="flex justify-end">
          <Button variant="outline" onClick={onClose} data-testid="bulk-close">
            Close
          </Button>
        </div>
      )}
    </section>
  );
}
