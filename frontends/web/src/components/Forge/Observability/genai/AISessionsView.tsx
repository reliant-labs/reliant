// Copyright (c) 2026 Reliant Labs

/**
 * AI sessions: the scope's GenAI traffic grouped by conversation
 * (gen_ai.conversation.id) or by user (user.id), the group seen last first,
 * with each one's agent turns, model and tool calls, tokens, reported cost
 * and failed steps (ObservabilityService.ListAISessions; aiSessions.ts).
 *
 * A session opens its traces: the Traces view narrowed to the session's
 * conversation and to traces with a GenAI span, where each trace opens on
 * its AI steps and scores. A user opens their sessions.
 *
 * Everything a reader narrows by is in the URL: the grouping (`aiBy`), only
 * groups with a failed AI step (`errors`), the attribute filters (`f`), and
 * the PAGE (`cursor`, the trail of page tokens, as on Sessions). A filter
 * change starts again from the first page: a token is only valid with the
 * filters that issued it.
 */

import { ChevronLeft, ChevronRight, Waypoints } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Card from "@/components/forge-ui/card";
import DataTable, { type DataTableColumn } from "@/components/forge-ui/data_table";
import Status from "@/components/forge-ui/status";
import { isUnimplemented, useAISessions } from "@/hooks/genai-queries";
import { cn } from "@/lib/utils";
import type { ObsScope } from "@/services/controlPlane/observability/types";
import type { RangePreset } from "@/services/controlPlane/observability/window";

import { SEGMENTED, segmentTone } from "../../controlStyles";
import { formatAgo, formatCount } from "../format";
import { filterParam, filterTokensOf, type FilterToken, formatFilterToken } from "../obsFilters";
import type { AIGrouping, ObsNavigate } from "../obsSearch";
import { ObsAsOf, ObsError, ObsLoadingRows, ObsNoData } from "../ObsStates";
import { aiKeyToken, aiTraceTokens, costIsPartial, type AISessionRow } from "./aiSessions";
import { formatUsd } from "./genaiTrace";

export interface AISessionsViewProps {
  scope: ObsScope;
  subject: string;
  range: RangePreset;
  by: AIGrouping | undefined;
  failedOnly: boolean;
  /** The URL's attribute filters, kept when a row drills in. */
  filters: readonly FilterToken[];
  /** The page-token trail (the URL's `cursor`). */
  cursor: readonly string[];
  navigate: ObsNavigate;
}

/** What a filter change also resets: the page (its token belongs to the old filters). */
const FIRST_PAGE = { cursor: undefined } as const;

export function AISessionsView({ scope, subject, range, by, failedOnly, filters, cursor, navigate }: AISessionsViewProps) {
  const pageToken = cursor.length ? cursor[cursor.length - 1] : undefined;
  const sessions = useAISessions(scope, { range, by, failedOnly, pageToken });
  const rows = sessions.data?.rows ?? [];
  const page = cursor.length + 1;
  const filtered = failedOnly || filters.length > 0;
  const what = by === "users" ? "AI users" : "AI sessions";

  /** The URL's filters plus `tokens`, without repeats. */
  const withFilters = (tokens: string[]) => filterParam(filterTokensOf([...filters.map(formatFilterToken), ...tokens]));
  const openTraces = (key: string) =>
    navigate({ view: "traces", f: withFilters(aiTraceTokens(by, key)), aiBy: undefined, cursor: undefined, errors: undefined, trace: undefined, span: undefined, q: undefined });
  const openUserSessions = (userId: string) => navigate({ aiBy: undefined, f: withFilters([aiKeyToken("users", userId)]), ...FIRST_PAGE });

  return (
    <div className="space-y-3" data-testid="obs-ai-sessions" data-by={by ?? "sessions"}>
      <div className="flex flex-wrap items-center gap-2">
        <div role="group" aria-label="Group by" className={SEGMENTED}>
          {(
            [
              [undefined, "Sessions"],
              ["users", "Users"],
            ] as const
          ).map(([value, label]) => (
            <button
              key={label}
              type="button"
              aria-pressed={by === value}
              onClick={() => navigate({ aiBy: value, ...FIRST_PAGE }, { replace: true })}
              className={chip(by === value)}
              data-testid={`obs-ai-by-${value ?? "sessions"}`}
            >
              {label}
            </button>
          ))}
        </div>
        <div role="group" aria-label="Only" className={SEGMENTED}>
          <button
            type="button"
            aria-pressed={failedOnly}
            onClick={() => navigate({ errors: failedOnly ? undefined : true, ...FIRST_PAGE }, { replace: true })}
            className={chip(failedOnly)}
            data-testid="obs-ai-failed-only"
          >
            With failures
          </button>
        </div>
      </div>

      {sessions.data && <ObsAsOf updatedAt={sessions.dataUpdatedAt} />}
      {sessions.isLoading ? (
        <Card padding="none">
          <ObsLoadingRows testId="obs-ai-sessions-loading" />
        </Card>
      ) : sessions.error && !sessions.data ? (
        isUnimplemented(sessions.error) ? (
          <p
            role="status"
            data-testid="obs-ai-sessions-unsupported"
            className="rounded-lg border border-dashed border-border bg-surface-sunken px-4 py-5 text-sm text-ink-muted"
          >
            This control plane can&apos;t list AI sessions yet. Your AI traces are still in{" "}
            <button type="button" className="text-ink underline-offset-2 hover:underline" onClick={() => navigate({ view: "traces", aiBy: undefined, cursor: undefined })}>
              Traces
            </button>
            , where each one opens on its AI steps.
          </p>
        ) : (
          <ObsError error={sessions.error} subject={subject} onRetry={() => void sessions.refetch()} retrying={sessions.isFetching} />
        )
      ) : rows.length === 0 && page === 1 ? (
        <ObsNoData
          what={what}
          range={range}
          filtered={filtered}
          topic="ai"
          onWiden={() => navigate({ range: "7d", ...FIRST_PAGE })}
          onClearFilters={() => navigate({ errors: undefined, f: undefined, ...FIRST_PAGE })}
        />
      ) : (
        <Card padding="none" data-testid="obs-ai-sessions-list" aria-busy={sessions.isFetching || undefined}>
          {by === "users" ? (
            <UserTable rows={rows} onOpenSessions={openUserSessions} onOpenTraces={openTraces} />
          ) : (
            <SessionTable rows={rows} onOpenTraces={openTraces} />
          )}
          <nav aria-label={`${what} pages`} className="flex items-center justify-between gap-2 border-t border-border/60 px-4 py-2 text-xs text-ink-muted">
            <span data-testid="obs-ai-sessions-page">Page {page}</span>
            <span className="flex gap-2">
              <Button
                variant="ghost"
                size="sm"
                disabled={page === 1}
                onClick={() => navigate({ cursor: cursor.length > 1 ? cursor.slice(0, -1) : undefined })}
                leftIcon={<ChevronLeft className="h-3.5 w-3.5" />}
                data-testid="obs-ai-sessions-prev"
              >
                Newer
              </Button>
              <Button
                variant="ghost"
                size="sm"
                disabled={!sessions.data?.nextPageToken || sessions.isPlaceholderData}
                onClick={() => navigate({ cursor: [...cursor, sessions.data!.nextPageToken] })}
                rightIcon={<ChevronRight className="h-3.5 w-3.5" />}
                data-testid="obs-ai-sessions-next"
              >
                Older
              </Button>
            </span>
          </nav>
        </Card>
      )}
    </div>
  );
}

function chip(active: boolean) {
  return cn("rounded-md px-2.5 py-1 text-xs transition-colors focus:outline-none focus-visible:ring-2 focus-visible:ring-ring", segmentTone(active));
}

type Row = { row: AISessionRow };

const OPEN_BUTTON =
  "block max-w-full truncate text-left font-mono font-medium text-ink underline-offset-2 hover:underline focus:outline-none focus-visible:ring-2 focus-visible:ring-ring";

function Tokens({ row }: { row: AISessionRow }) {
  return (
    <span
      title={`${row.inputTokens} in (${row.cacheReadTokens} from cache, ${row.cacheWriteTokens} written to cache), ${row.outputTokens} out (${row.reasoningTokens} reasoning)`}
    >
      {formatCount(row.inputTokens + row.outputTokens)}
    </span>
  );
}

function Cost({ row }: { row: AISessionRow }) {
  if (row.costUsd === undefined) {
    return (
      <span className="text-ink-muted" title="No model call in this group reported a cost">
        not reported
      </span>
    );
  }
  const partial = costIsPartial(row);
  return (
    <span title={partial ? `Reported by ${row.costCalls} of ${row.modelCalls} model calls: the figure covers part of the spend` : "The cost the model calls reported"}>
      {formatUsd(row.costUsd)}
      {partial && <span className="ml-1 text-ink-muted">partial</span>}
    </span>
  );
}

function Failed({ row }: { row: AISessionRow }) {
  return row.failed > 0 ? <Status tone="danger" label={formatCount(row.failed)} /> : <Status tone="neutral" label="none" />;
}

function Models({ row }: { row: AISessionRow }) {
  if (row.models.length === 0) return <span className="text-ink-muted">—</span>;
  const more = row.modelCount - row.models.length;
  return (
    <span className="block truncate font-mono text-xs" title={row.models.join(", ")}>
      {row.models.join(", ")}
      {more > 0 && <span className="text-ink-muted"> +{more}</span>}
    </span>
  );
}

function SessionTable({ rows, onOpenTraces }: { rows: AISessionRow[]; onOpenTraces: (key: string) => void }) {
  const now = Date.now();
  if (rows.length === 0) return <p className="px-4 py-6 text-sm text-ink-muted">No more sessions in this window.</p>;
  const columns: DataTableColumn<Row>[] = [
    {
      key: "session",
      header: "Session",
      interactive: true,
      className: "max-w-[18rem]",
      render: (_, { row }) => (
        <>
          <button type="button" onClick={() => onOpenTraces(row.key)} className={OPEN_BUTTON} title={`Open the traces of conversation ${row.key}`} data-testid={`obs-ai-session-open-${row.key}`}>
            {row.key}
          </button>
          <span className="mt-0.5 flex flex-wrap items-center gap-x-2 text-xs font-normal text-ink-muted">
            {row.users > 1 ? <span>{formatCount(row.users)} users</span> : row.userId ? <span className="text-ink">{row.userId}</span> : <span>no user id</span>}
            {row.lastSeenMs !== undefined && <span>{formatAgo(row.lastSeenMs, now)}</span>}
          </span>
        </>
      ),
    },
    { key: "traces", header: "Traces", numeric: true, render: (_, { row }) => formatCount(row.traces) },
    { key: "turns", header: "Agent turns", numeric: true, render: (_, { row }) => formatCount(row.agentTurns) },
    { key: "model", header: "Model calls", numeric: true, render: (_, { row }) => formatCount(row.modelCalls) },
    { key: "tool", header: "Tool calls", numeric: true, render: (_, { row }) => formatCount(row.toolCalls) },
    { key: "tokens", header: "Tokens", numeric: true, render: (_, { row }) => <Tokens row={row} /> },
    { key: "cost", header: "Cost", numeric: true, render: (_, { row }) => <Cost row={row} /> },
    { key: "failed", header: "Failed", render: (_, { row }) => <Failed row={row} /> },
    { key: "models", header: "Models", className: "max-w-[12rem]", render: (_, { row }) => <Models row={row} /> },
  ];
  return (
    <DataTable<Row>
      flush
      stacked
      ariaLabel="AI sessions in scope, the one seen last first"
      columns={columns}
      data={rows.map((row) => ({ row }))}
      getRowKey={({ row }) => row.key}
      getRowProps={({ row }) => ({ className: "align-top hover:bg-ink/5", "data-testid": `obs-ai-session-${row.key}` })}
    />
  );
}

function UserTable({
  rows,
  onOpenSessions,
  onOpenTraces,
}: {
  rows: AISessionRow[];
  onOpenSessions: (userId: string) => void;
  onOpenTraces: (userId: string) => void;
}) {
  const now = Date.now();
  if (rows.length === 0) return <p className="px-4 py-6 text-sm text-ink-muted">No more users in this window.</p>;
  const columns: DataTableColumn<Row>[] = [
    {
      key: "user",
      header: "User",
      interactive: true,
      className: "max-w-[18rem]",
      render: (_, { row }) => (
        <>
          <button type="button" onClick={() => onOpenSessions(row.key)} className={OPEN_BUTTON} title={`Open ${row.key}'s sessions`} data-testid={`obs-ai-user-open-${row.key}`}>
            {row.key}
          </button>
          <span className="mt-0.5 flex flex-wrap items-center gap-x-2 text-xs font-normal text-ink-muted">
            {row.lastSeenMs !== undefined && <span>{formatAgo(row.lastSeenMs, now)}</span>}
          </span>
        </>
      ),
    },
    { key: "sessions", header: "Sessions", numeric: true, render: (_, { row }) => formatCount(row.conversations) },
    { key: "traces", header: "Traces", numeric: true, render: (_, { row }) => formatCount(row.traces) },
    { key: "turns", header: "Agent turns", numeric: true, render: (_, { row }) => formatCount(row.agentTurns) },
    { key: "model", header: "Model calls", numeric: true, render: (_, { row }) => formatCount(row.modelCalls) },
    { key: "tokens", header: "Tokens", numeric: true, render: (_, { row }) => <Tokens row={row} /> },
    { key: "cost", header: "Cost", numeric: true, render: (_, { row }) => <Cost row={row} /> },
    { key: "failed", header: "Failed", render: (_, { row }) => <Failed row={row} /> },
    {
      key: "open",
      header: "Traces",
      srHeader: true,
      interactive: true,
      render: (_, { row }) => (
        <Button variant="ghost" size="xs" onClick={() => onOpenTraces(row.key)} leftIcon={<Waypoints className="h-3 w-3" />} data-testid={`obs-ai-user-traces-${row.key}`}>
          Traces
        </Button>
      ),
    },
  ];
  return (
    <DataTable<Row>
      flush
      stacked
      ariaLabel="Users of AI features in scope, the one seen last first"
      columns={columns}
      data={rows.map((row) => ({ row }))}
      getRowKey={({ row }) => row.key}
      getRowProps={({ row }) => ({ className: "align-top hover:bg-ink/5", "data-testid": `obs-ai-user-${row.key}` })}
    />
  );
}
