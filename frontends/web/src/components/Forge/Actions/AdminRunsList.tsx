// Copyright (c) 2026 Reliant Labs

/**
 * An environment's admin action runs, newest first: who ran what, why, and
 * how it ended, including runs still waiting for approval. Narrowed to one
 * action on its page, and by status. Pages follow the server's cursor: each
 * page is its own read, so a new run (which invalidates every read) shows at
 * the top without losing the pages below.
 */

import { useState } from "react";
import { History } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Card from "@/components/forge-ui/card";
import Link from "@/components/forge-ui/link";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import { useAdminActionRuns } from "@/hooks/admin-action-queries";
import { ADMIN_RUN_STATUSES, type AdminRunStatus, type AdminRunView } from "@/services/controlPlane/adminActions/adminActionsApi";

import { StateFrame } from "../Observability/ObsStates";
import { formatAgo, formatIn } from "../Observability/format";
import { RunStatus, type AdminActionHrefs } from "./AdminActionBits";
import type { AdminEnv } from "./AdminActionsList";
import { approvalProgress, RUN_STATUS_LABELS } from "./adminActionsModel";
import { AdminActionsError } from "./AdminActionsStates";

/** The status filters a person picks from: everything, or one status. */
const FILTERS: readonly ("all" | AdminRunStatus)[] = ["all", ...ADMIN_RUN_STATUSES];

export function AdminRunsList({
  env,
  hrefs,
  procedure,
  status: controlledStatus,
  onStatus,
}: {
  env: AdminEnv;
  hrefs: AdminActionHrefs;
  /** Only this action's runs (its page). */
  procedure?: string;
  /** The status filter, when the page keeps it in the URL. */
  status?: AdminRunStatus;
  onStatus?: (status: AdminRunStatus | undefined) => void;
}) {
  const [ownStatus, setOwnStatus] = useState<AdminRunStatus | undefined>(undefined);
  const status = onStatus ? controlledStatus : ownStatus;
  const setStatus = onStatus ?? setOwnStatus;
  const filter = { procedure, statuses: status ? [status] : [] };
  // The cursors of the pages past the first, in order.
  const [more, setMore] = useState<string[]>([]);
  const first = useAdminActionRuns(env.id, filter);
  const filterKey = JSON.stringify([env.id, procedure, status]);
  const [shownFor, setShownFor] = useState(filterKey);
  if (shownFor !== filterKey) {
    // A new filter starts from its first page.
    setShownFor(filterKey);
    setMore([]);
  }
  return (
    <div className="space-y-3" data-testid="admin-runs">
      <label className="flex items-center gap-2 text-ui text-ink-muted">
        Status
        <select
          value={status ?? "all"}
          onChange={(event) => setStatus(event.target.value === "all" ? undefined : (event.target.value as AdminRunStatus))}
          className="h-8 rounded-md border border-border bg-surface px-2 text-ui text-ink focus-visible:ring-2 focus-visible:ring-ring"
          data-testid="admin-runs-filter"
        >
          {FILTERS.map((option) => (
            <option key={option} value={option}>
              {option === "all" ? "All" : RUN_STATUS_LABELS[option]}
            </option>
          ))}
        </select>
      </label>
      {first.isPending ? (
        <Card padding="none" aria-label="Loading" aria-busy="true">
          <SkeletonLoader variant="table-row" count={3} />
        </Card>
      ) : first.isError ? (
        <AdminActionsError error={first.error} subject="admin action runs" onRetry={() => void first.refetch()} retrying={first.isFetching} />
      ) : first.data.runs.length === 0 ? (
        <StateFrame icon={<History className="h-4 w-4" />} title={status ? `No ${RUN_STATUS_LABELS[status].toLowerCase()} runs` : "No runs yet"} testId="admin-runs-empty">
          <p>{procedure ? "Runs of this action" : `Runs of ${env.name}'s actions`} are listed here, newest first, with who ran them and why.</p>
        </StateFrame>
      ) : (
        <Card padding="none">
          <div className="overflow-x-auto">
            <table className="w-full text-left text-ui" data-testid="admin-runs-table">
              <thead className="text-meta text-ink-muted">
                <tr className="border-b border-border-subtle">
                  <th scope="col" className="px-4 py-2 font-medium">Status</th>
                  {!procedure && <th scope="col" className="px-4 py-2 font-medium">Action</th>}
                  <th scope="col" className="px-4 py-2 font-medium">Who</th>
                  <th scope="col" className="px-4 py-2 font-medium">Reason</th>
                  <th scope="col" className="px-4 py-2 font-medium">When</th>
                </tr>
              </thead>
              <RunRows runs={first.data.runs} hrefs={hrefs} withAction={!procedure} />
              {more.map((cursor, index) => (
                <RunsPage
                  key={cursor}
                  env={env}
                  filter={filter}
                  cursor={cursor}
                  hrefs={hrefs}
                  withAction={!procedure}
                  last={index === more.length - 1}
                  onMore={(next) => setMore((pages) => [...pages, next])}
                />
              ))}
            </table>
          </div>
          {more.length === 0 && first.data.nextCursor && (
            <MoreButton onClick={() => setMore([first.data.nextCursor])} />
          )}
        </Card>
      )}
    </div>
  );
}

function MoreButton({ onClick, loading }: { onClick: () => void; loading?: boolean }) {
  return (
    <div className="border-t border-border-subtle px-4 py-2">
      <Button variant="ghost" size="sm" onClick={onClick} loading={loading} data-testid="admin-runs-more">
        Load more runs
      </Button>
    </div>
  );
}

/** One page past the first; the last one offers the next. */
function RunsPage({
  env,
  filter,
  cursor,
  hrefs,
  withAction,
  last,
  onMore,
}: {
  env: AdminEnv;
  filter: { procedure?: string; statuses: AdminRunStatus[] };
  cursor: string;
  hrefs: AdminActionHrefs;
  withAction: boolean;
  last: boolean;
  onMore: (cursor: string) => void;
}) {
  const page = useAdminActionRuns(env.id, filter, cursor);
  const cols = withAction ? 5 : 4;
  if (page.isPending || page.isError) {
    return (
      <tbody>
        <tr>
          <td colSpan={cols} className="px-4 py-2 text-meta text-ink-muted">
            {page.isPending ? "Loading…" : "These runs couldn't be read."}
          </td>
        </tr>
      </tbody>
    );
  }
  return (
    <>
      <RunRows runs={page.data.runs} hrefs={hrefs} withAction={withAction} />
      {last && page.data.nextCursor && (
        <tbody>
          <tr>
            <td colSpan={cols} className="p-0">
              <MoreButton onClick={() => onMore(page.data.nextCursor)} />
            </td>
          </tr>
        </tbody>
      )}
    </>
  );
}

function RunRows({ runs, hrefs, withAction }: { runs: AdminRunView[]; hrefs: AdminActionHrefs; withAction: boolean }) {
  return (
    <tbody className="divide-y divide-border-subtle">
      {runs.map((run) => (
        <tr key={run.id} className="align-top" data-testid={`admin-run-row-${run.id}`}>
          <td className="px-4 py-2.5">
            <RunStatus status={run.status} />
            <RunDetail run={run} />
          </td>
          {withAction && (
            <td className="px-4 py-2.5">
              <Link href={hrefs.action(run.procedure)} className="no-color text-ink underline-offset-4 hover:underline">
                {run.label}
              </Link>
              {run.dryRun && <span className="ml-1.5 text-meta text-ink-muted">dry run</span>}
            </td>
          )}
          <td className="px-4 py-2.5">
            <span className="text-ink">{run.actor.name || run.actor.id || "Unknown"}</span>
            <span className="block text-meta text-ink-muted">via {run.via}</span>
          </td>
          <td className="max-w-[28rem] px-4 py-2.5 text-ink-muted">{run.reason || <span className="italic">none given</span>}</td>
          <td className="whitespace-nowrap px-4 py-2.5 text-meta text-ink-muted" title={run.createdAtMs ? new Date(run.createdAtMs).toLocaleString() : undefined}>
            {run.createdAtMs ? formatAgo(run.createdAtMs) : ""}
          </td>
        </tr>
      ))}
    </tbody>
  );
}

/** Under the status: the approvals a waiting run needs, or how a failed one failed. */
function RunDetail({ run }: { run: AdminRunView }) {
  if (run.status === "pending_approval" && run.approval) {
    const expires = run.approval.expiresAtMs ? `, expires ${formatIn(run.approval.expiresAtMs)}` : "";
    return (
      <span className="mt-0.5 block text-meta text-ink-muted" data-testid={`admin-run-approval-${run.id}`}>
        {approvalProgress(run.approval)}
        {expires}
      </span>
    );
  }
  if (run.status === "failed" && (run.connectCode || run.errorMessage)) {
    return (
      <span className="mt-0.5 block max-w-[20rem] truncate text-meta text-ink-muted" title={run.errorMessage}>
        {[run.connectCode, run.errorMessage].filter(Boolean).join(": ")}
      </span>
    );
  }
  if (run.status === "unreported") return <span className="mt-0.5 block text-meta text-ink-muted">The CLI never reported how it ended.</span>;
  return null;
}
