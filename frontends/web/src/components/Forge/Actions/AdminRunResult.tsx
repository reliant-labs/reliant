// Copyright (c) 2026 Reliant Labs

/**
 * What a run came to: its status, and for a run that succeeded in this call,
 * the app's response, laid out from the action's response schema
 * (result/ResultView.tsx). The response is never stored, so this is the only
 * place it is seen; leaving the page drops it.
 *
 * Redaction. The app clears its `debug_redact` and
 * `(forge.v1.admin_field).redact` fields and the control plane clears them
 * again from the manifest's `x-forge-redact` marks, so they arrive absent.
 * The view reads the same marks from the response schema and shows each as
 * "Redacted", so a person never mistakes a withheld value for a missing one.
 *
 * Paging. Each further page is one more run, with the reason given for the
 * first; the footer says so before it is asked for.
 */

import { useMemo } from "react";
import { Clock } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Card from "@/components/forge-ui/card";
import type { AdminActionView, AdminInvokeResult } from "@/services/controlPlane/adminActions/adminActionsApi";

import { RunStatus } from "./AdminActionBits";
import { approvalProgress, type InvokeFailure } from "./adminActionsModel";
import { ResultBoundary, ResultText } from "./result/ResultBoundary";
import { mergePages } from "./result/resultPages";
import { ResultView, type ResultRows } from "./result/ResultView";

export interface ResultPaging {
  /** The app has another page. */
  more: boolean;
  /** Another release runs now: its app may not know this answer's page token. */
  releaseChanged: boolean;
  loading: boolean;
  /** Why the last page asked for didn't load. */
  failure: InvokeFailure | null;
  /** The reason every page's run carries, "" when none was given. */
  reason: string;
  onLoadMore: () => void;
}

export function AdminRunResult({
  action,
  result,
  env,
  pages = [result.responseJson],
  paging,
  rows,
}: {
  action: AdminActionView;
  result: AdminInvokeResult;
  env: string;
  /** The response JSON of every page loaded, the run's own first. */
  pages?: readonly string[];
  /** For an action that pages (result/resultPages.ts canLoadMore). */
  paging?: ResultPaging;
  /** Opens a row of a list whose items are rows of a subject. */
  rows?: ResultRows;
}) {
  const run = result.run;
  const parsed = useMemo(() => parsePages(pages), [pages]);
  const answered = run?.status === "succeeded" && !!pages[0];
  const failed = run && (run.status === "failed" || run.status === "unreported");
  const said = run?.status === "pending_approval" || failed || (run?.status === "succeeded" && !answered);
  return (
    <div className="space-y-4" data-testid="admin-run-result">
      <Card padding="none" aria-live="polite">
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 px-4 py-3">
          {run ? <RunStatus status={run.status} /> : <span className="text-ui text-ink">Sent</span>}
          {run?.dryRun && <span className="rounded-md border border-border px-1.5 py-0.5 text-meta text-ink-muted">Dry run</span>}
          {run && <span className="font-mono text-meta text-ink-muted" data-testid="admin-run-result-id">Run {run.id}</span>}
          {answered && <span className="ml-auto text-meta text-ink-muted">The response is shown once and never stored.</span>}
        </div>
        {said && (
          <div className="border-t border-border-subtle px-4 py-3 text-ui">
            {run?.status === "pending_approval" && (
              <p className="flex items-start gap-2 text-ink" data-testid="admin-run-result-pending">
                <Clock className="mt-0.5 h-4 w-4 shrink-0 text-warning-ink" aria-hidden="true" />
                <span>
                  Waiting for approval{run.approval ? ` (${approvalProgress(run.approval)})` : ""}. It runs on {env} once approved; follow it in Runs.
                </span>
              </p>
            )}
            {failed && (
              <p className="text-ink" data-testid="admin-run-result-error">
                {run.connectCode && <span className="font-mono text-danger-ink">{run.connectCode}: </span>}
                {run.errorMessage || "The app answered with an error."}
              </p>
            )}
            {run?.status === "succeeded" && <p className="text-ink-muted">The app answered with no fields.</p>}
          </div>
        )}
      </Card>
      {answered &&
        (parsed ? (
          <ResultBoundary text={pages.join("\n")}>
            <ResultView schema={action.responseSchema} response={parsed} name={action.method} rows={rows} footer={paging && <PagingFooter label={action.label} pages={pages.length} paging={paging} />} />
          </ResultBoundary>
        ) : (
          <ResultText text={pages.join("\n")} />
        ))}
    </div>
  );
}

function PagingFooter({ label, pages, paging }: { label: string; pages: number; paging: ResultPaging }) {
  const ran = `${pages} ${pages === 1 ? "page" : "pages"} loaded`;
  return (
    <div className="space-y-2 border-t border-border-subtle px-4 py-2.5 first:border-t-0" data-testid="admin-result-paging">
      {paging.failure && !paging.releaseChanged && (
        <p role="alert" className="text-ui text-danger-ink" data-testid="admin-result-paging-error">
          {paging.failure.title}. {paging.failure.detail}
        </p>
      )}
      <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
        <p className="min-w-0 flex-1 text-meta text-ink-muted [overflow-wrap:anywhere]">
          {!paging.more ? (
            `${ran}, the last one included.`
          ) : paging.releaseChanged ? (
            `${ran}. There is more, but another release is running now: run ${label} again to see it.`
          ) : (
            <>
              {ran}; sorting and the CSV cover these rows. Load more runs {label} again, {paging.reason ? <>recorded with the same reason: “{paging.reason}”</> : "recorded with no reason, like the first"}.
            </>
          )}
        </p>
        {paging.more && !paging.releaseChanged && (
          <Button variant="outline" size="sm" onClick={paging.onLoadMore} loading={paging.loading} data-testid="admin-result-load-more">
            Load more
          </Button>
        )}
      </div>
    </div>
  );
}

/** The pages as one response object, or undefined when any is not one. */
function parsePages(pages: readonly string[]): object | undefined {
  try {
    const response = mergePages(pages.map((page) => JSON.parse(page) as unknown));
    return response && typeof response === "object" && !Array.isArray(response) ? response : undefined;
  } catch {
    return undefined;
  }
}
