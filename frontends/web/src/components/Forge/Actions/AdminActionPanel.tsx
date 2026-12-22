// Copyright (c) 2026 Reliant Labs

/**
 * One admin action: its help, what running it asks for, the form drawn from
 * its request's JSON Schema, the confirmation, and what the run came to,
 * then this action's recent runs.
 *
 * The flow, in order:
 *   1. the form, checked field by field (adminActionForm.ts) — the server
 *      checks again, this only puts the problem beside its field;
 *   2. the confirmation (AdminActionConfirmDialog): the reason and the typed
 *      environment name the server will require;
 *   3. InvokeAdminAction with the release the form was built from and one
 *      idempotency key per attempt (a retry of a dropped attempt answers the
 *      same run instead of running twice);
 *   4. the result (AdminRunResult): the run's status and, when it succeeded
 *      now, the redacted response, with Load more for a read that pages.
 *
 * Free of routing: the page passes the environment, the procedure and the
 * hrefs (AdminActionsPages.tsx), the tests a fake AdminActionsService.
 */

import { useMemo, useRef, useState } from "react";
import { ArrowLeft, Lock, SearchX, TriangleAlert } from "lucide-react";

import AlertBanner from "@/components/forge-ui/alert_banner";
import Button from "@/components/forge-ui/button";
import Card from "@/components/forge-ui/card";
import Link from "@/components/forge-ui/link";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import { ProtoFieldRenderer } from "@/components/workflow/ProtoFieldRenderer";
import { useAdminActionsListing, useRunAdminAction } from "@/hooks/admin-action-queries";
import type { AdminActionView, AdminInvokeInput, AdminInvokeResult } from "@/services/controlPlane/adminActions/adminActionsApi";
import type { ProtoFieldSchema } from "@/types/workflowFieldSchema";

import "@/components/workflow/config/config-panel.css";

import { StateFrame } from "../Observability/ObsStates";
import { ActionPolicyTags, type AdminActionHrefs } from "./AdminActionBits";
import { AdminActionConfirmDialog, type ConfirmAnswers } from "./AdminActionConfirmDialog";
import { adminActionForm, formErrors, initialValues, newIdempotencyKey, requestJson } from "./adminActionForm";
import { invokeFailure, serviceName, whyNotText, type InvokeFailure } from "./adminActionsModel";
import { prefilledFromRow } from "./rowActionsModel";
import type { AdminEnv } from "./AdminActionsList";
import { AdminActionsError, AdminActionsOff } from "./AdminActionsStates";
import { AdminRequestField } from "./AdminRequestField";
import { AdminRunResult, type ResultPaging } from "./AdminRunResult";
import { AdminRunsList } from "./AdminRunsList";
import { canLoadMore, nextPageRequest, nextPageToken } from "./result/resultPages";

/** The dry-run switch, as a field of the form: not part of the request, sent as InvokeAdminActionRequest.dry_run. */
const DRY_RUN_FIELD: ProtoFieldSchema = {
  key: "admin-action-dry-run",
  label: "Dry run",
  description: "The app reports what it would do and changes nothing.",
  widget: "checkbox",
  valueKind: "boolean",
};

export function AdminActionPanel({ env, procedure, hrefs }: { env: AdminEnv; procedure: string; hrefs: AdminActionHrefs }) {
  const listing = useAdminActionsListing(env.id);
  // The outcome of the last attempt outlives the form: a refusal that says the
  // release changed re-reads the actions, which draws a new form.
  const [outcome, setOutcome] = useState<Outcome>(null);
  if (listing.isPending) {
    return (
      <Card padding="none" aria-label="Loading" aria-busy="true">
        <SkeletonLoader variant="table-row" count={4} />
      </Card>
    );
  }
  if (listing.isError) {
    return <AdminActionsError error={listing.error} subject="admin actions" onRetry={() => void listing.refetch()} retrying={listing.isFetching} />;
  }
  if (!listing.data.enabled) return <AdminActionsOff env={env.name} />;
  const action = listing.data.actions.find((candidate) => candidate.procedure === procedure);
  if (!action) {
    return (
      <StateFrame
        icon={<SearchX className="h-4 w-4" />}
        title={`${env.name}'s running release has no action ${procedure}`}
        testId="admin-action-not-found"
        actions={
          <Button variant="outline" size="sm" href={hrefs.list()} data-testid="admin-action-not-found-back">
            All admin actions
          </Button>
        }
      >
        <p>It may have been removed or renamed in a later release, or it belongs to another environment&apos;s release.</p>
      </StateFrame>
    );
  }
  return (
    <AdminActionForm
      // A new release (or a changed schema) is a new form: nothing typed for the old one is sent to the new one.
      key={`${listing.data.releaseId}/${action.schemaDigest}`}
      env={env}
      action={action}
      releaseId={listing.data.releaseId}
      hrefs={hrefs}
      outcome={outcome}
      onOutcome={(next) => {
        setOutcome(next);
        if (outcomeIsStale(next)) void listing.refetch();
      }}
    />
  );
}

/**
 * What the last attempt came to: the run, what was sent for it and the
 * response of every page loaded since, or why it was refused.
 */
export type AdminActionOutcome =
  | { kind: "result"; result: AdminInvokeResult; sent: AdminInvokeInput; pages: string[]; /** Why the last further page asked for didn't load. */ pageFailure?: InvokeFailure }
  | { kind: "failure"; failure: InvokeFailure }
  | null;
type Outcome = AdminActionOutcome;

/** Whether the attempt found the actions stale: whoever holds the outcome reads them again. */
export function outcomeIsStale(outcome: AdminActionOutcome): boolean {
  return !!(outcome?.kind === "failure" ? outcome.failure : outcome?.pageFailure)?.refetch;
}

/**
 * An action's form, confirmation and result. On its page (AdminActionPanel)
 * it has the way back and the action's runs; `embedded` (a data-browser row's
 * dialog, RowActionDialog.tsx) it is only the action, and `row` is the
 * subject row it runs on: its `from_row` fields are filled from it, the
 * hidden ones left out of the form and listed as what the row gives.
 */
export function AdminActionForm({
  env,
  action,
  releaseId,
  hrefs,
  outcome,
  onOutcome,
  row,
  embedded = false,
}: {
  env: AdminEnv;
  action: AdminActionView;
  releaseId: string;
  /** The page's links; without them (embedded) there is no way back and no runs list. */
  hrefs?: AdminActionHrefs;
  outcome: Outcome;
  onOutcome: (outcome: Outcome) => void;
  row?: Record<string, unknown>;
  embedded?: boolean;
}) {
  const form = useMemo(() => adminActionForm(action, row), [action, row]);
  const [values, setValues] = useState<Record<string, unknown>>(() => initialValues(form, row));
  const fromRow = useMemo(() => (row ? prefilledFromRow(action, row) : []), [action, row]);
  const [touched, setTouched] = useState(false);
  const [dryRun, setDryRun] = useState(action.supportsDryRun);
  const [confirming, setConfirming] = useState(false);
  const runner = useRunAdminAction();
  // One key per attempt: the same body re-sent after a dropped answer is the same attempt.
  const attempt = useRef<{ body: string; dryRun: boolean; key: string } | null>(null);

  const errors = formErrors(form, values);
  const hasErrors = Object.keys(errors).length > 0;
  const body = requestJson(form, values);
  const blocked = !action.invocable;
  const why = blocked ? whyNotText(action.whyNot, env.name, action.roles) : "";

  const review = () => {
    setTouched(true);
    if (hasErrors || blocked || form.unrenderable) return;
    onOutcome(null);
    setConfirming(true);
  };

  const send = async (answers: ConfirmAnswers) => {
    if (!attempt.current || attempt.current.body !== body || attempt.current.dryRun !== dryRun) {
      attempt.current = { body, dryRun, key: newIdempotencyKey() };
    }
    try {
      const sent: AdminInvokeInput = {
        environmentId: env.id,
        procedure: action.procedure,
        requestJson: body,
        reason: answers.reason,
        idempotencyKey: attempt.current.key,
        confirmEnv: answers.confirmEnv,
        dryRun: action.supportsDryRun && dryRun,
        releaseId,
      };
      const answer = await runner.run(sent);
      onOutcome({ kind: "result", result: answer, sent, pages: [answer.responseJson] });
      setConfirming(false);
      // The attempt has its answer: the next run is a new one.
      attempt.current = null;
    } catch (error) {
      onOutcome({ kind: "failure", failure: invokeFailure(error, env.name) });
      setConfirming(false);
    }
  };

  const paging = useResultPaging(action, env.name, releaseId, outcome, onOutcome);

  const runLabel = dryRun && action.supportsDryRun ? "Review dry run" : action.requiresApproval ? "Review and request approval" : "Review and run";

  return (
    <div className="space-y-5 [&>*]:max-w-[var(--form-max)]" data-testid="admin-action-panel">
      {!embedded && hrefs && (
        <Link href={hrefs.list()} className="no-color inline-flex items-center gap-1 text-ui text-ink-muted hover:text-ink" data-testid="admin-action-back">
          <ArrowLeft className="h-3.5 w-3.5" aria-hidden="true" />
          Admin actions
        </Link>
      )}
      <header className="space-y-2">
        {!embedded && <h2 className="text-title text-ink">{action.label}</h2>}
        <p className="font-mono text-meta text-ink-muted">
          {serviceName(action.service)}.{action.method}
          {action.workload && <> · served by {action.workload}</>}
        </p>
        <ActionPolicyTags action={action} />
        {action.help && <p className="whitespace-pre-line text-ui text-ink" data-testid="admin-action-help">{action.help}</p>}
      </header>

      {fromRow.length > 0 && (
        <div className="space-y-1" data-testid="admin-action-from-row">
          <p className="text-meta text-ink-muted">From the row</p>
          <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-0.5 text-ui">
            {fromRow.map((entry) => (
              <div key={entry.field} className="contents">
                <dt className="font-mono text-ink-muted">{entry.field}</dt>
                <dd className="min-w-0 truncate font-mono text-ink" title={entry.value} data-testid={`admin-action-from-row-${entry.field}`}>
                  {entry.value}
                </dd>
              </div>
            ))}
          </dl>
        </div>
      )}

      {action.dangerous && (
        <p className="flex items-start gap-2 text-ui text-danger-ink" data-testid="admin-action-dangerous">
          <TriangleAlert className="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
          <span>Dangerous: its effect may not be undoable. You&apos;ll type {env.name} to confirm.</span>
        </p>
      )}
      {blocked && (
        <p className="flex items-start gap-2 rounded-md border border-border bg-surface-sunken px-3 py-2 text-ui text-ink" data-testid="admin-action-blocked">
          <Lock className="mt-0.5 h-4 w-4 shrink-0 text-ink-muted" aria-hidden="true" />
          <span>{why}</span>
        </p>
      )}

      <Card>
        <form
          className="cpv2-scope space-y-4"
          noValidate
          onSubmit={(event) => {
            event.preventDefault();
            review();
          }}
          data-testid="admin-action-form"
        >
          {form.unrenderable ? (
            <p className="text-ui text-ink-muted" data-testid="admin-action-unrenderable">
              This action&apos;s request schema is missing from its release, so the form can&apos;t be drawn. Run it with{" "}
              <code className="font-mono text-ink">forge admin call</code>.
            </p>
          ) : form.fields.length === 0 ? (
            <p className="text-ui text-ink-muted" data-testid="admin-action-no-fields">
              It takes no input.
            </p>
          ) : (
            form.fields.map((field) => (
              <div key={field.name}>
                <AdminRequestField field={field} value={values[field.name]} onChange={(next) => setValues((current) => ({ ...current, [field.name]: next }))} disabled={blocked} />
                {touched && errors[field.name] && (
                  <p role="alert" className="cpv2-field-error !mt-1" data-testid={`admin-action-field-error-${field.name}`}>
                    {errors[field.name]}
                  </p>
                )}
              </div>
            ))
          )}
          {action.supportsDryRun && (
            // Drawn by the same renderer as the request's own fields, so it reads as one of the form's options.
            <div className="border-t border-border-subtle pt-3" data-testid="admin-action-dry-run">
              <ProtoFieldRenderer schema={DRY_RUN_FIELD} value={dryRun} onChange={(next) => setDryRun(next === true)} disabled={blocked} hideCELToggle />
            </div>
          )}
          <div className="flex flex-wrap items-center gap-3 pt-1">
            <Button
              type="submit"
              variant={action.dangerous && !(dryRun && action.supportsDryRun) ? "danger" : "primary"}
              disabled={blocked || form.unrenderable}
              data-testid="admin-action-review"
            >
              {runLabel}
            </Button>
            {touched && hasErrors && <span className="text-meta text-danger-ink">Fix the fields above first.</span>}
          </div>
        </form>
      </Card>

      {outcome?.kind === "failure" && (
        <AlertBanner variant="error" title={outcome.failure.title} message={outcome.failure.detail} data-testid="admin-action-failure" />
      )}
      {outcome?.kind === "result" && (
        // The form is a reading width; its result is a page's.
        <div className="!max-w-none">
          {/* A new run is a new result: its columns, order and open sections start over. */}
          <AdminRunResult key={outcome.result.run?.id} action={action} result={outcome.result} env={env.name} pages={outcome.pages} paging={paging} />
        </div>
      )}

      {!embedded && hrefs && (
        <section className="space-y-2" aria-labelledby="admin-action-runs-heading">
          <h3 id="admin-action-runs-heading" className="text-section text-ink">
            Recent runs
          </h3>
          <AdminRunsList env={env} hrefs={hrefs} procedure={action.procedure} />
        </section>
      )}

      {confirming && (
        <AdminActionConfirmDialog
          open
          action={action}
          env={env.name}
          dryRun={action.supportsDryRun && dryRun}
          requestJson={body}
          pending={runner.isPending}
          onConfirm={(answers) => void send(answers)}
          onCancel={() => setConfirming(false)}
        />
      )}
    </div>
  );
}

/**
 * Load more of a paged result: the same request with the next page's token,
 * as another run of the action under the first one's reason and confirmation.
 * A page token belongs to the release that answered it, so paging ends when
 * another one is running. Undefined for an action that does not page.
 */
function useResultPaging(action: AdminActionView, env: string, releaseId: string, outcome: Outcome, onOutcome: (outcome: Outcome) => void): ResultPaging | undefined {
  const runner = useRunAdminAction();
  // As for the first run: a dropped page asked for again is the same attempt.
  const attempt = useRef<{ token: string; key: string } | null>(null);
  const latest = useRef(outcome);
  latest.current = outcome;
  const token = useMemo(() => (outcome?.kind === "result" ? nextPageToken(outcome.pages.map(parsedPage)) : ""), [outcome]);
  if (outcome?.kind !== "result" || !canLoadMore(action)) return undefined;

  const onLoadMore = async () => {
    if (!token || runner.isPending) return;
    if (attempt.current?.token !== token) attempt.current = { token, key: newIdempotencyKey() };
    const settle = (next: { pages: string[] } | { pageFailure: InvokeFailure }) => {
      // Another run was started meanwhile: this page is not its result's.
      if (latest.current === outcome) onOutcome({ ...outcome, pageFailure: undefined, ...next });
    };
    try {
      const answer = await runner.run({ ...outcome.sent, requestJson: nextPageRequest(action, outcome.sent.requestJson, token), idempotencyKey: attempt.current.key });
      attempt.current = null;
      if (answer.run && answer.run.status !== "succeeded") {
        settle({ pageFailure: { title: "The next page didn't load", detail: answer.run.errorMessage || "The app answered with an error.", refetch: false } });
      } else if (!answer.responseJson) {
        // A repeated attempt answers its run, but a response is never stored to be answered twice.
        settle({ pageFailure: { title: "The next page ran, but its answer was lost on the way", detail: "Load more runs it again.", refetch: false } });
      } else {
        settle({ pages: [...outcome.pages, answer.responseJson] });
      }
    } catch (error) {
      settle({ pageFailure: invokeFailure(error, env) });
    }
  };
  return {
    more: !!token,
    releaseChanged: outcome.sent.releaseId !== releaseId,
    loading: runner.isPending,
    failure: outcome.pageFailure ?? null,
    reason: outcome.sent.reason,
    onLoadMore: () => void onLoadMore(),
  };
}

function parsedPage(text: string): unknown {
  try {
    return JSON.parse(text);
  } catch {
    return undefined;
  }
}
