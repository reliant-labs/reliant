// Copyright (c) 2026 Reliant Labs

/**
 * The chat's Trace tab (dev-docs/design/agent-analytics.md §2): what the
 * chat's runs did, step by step, and what each model call cost, from
 * ChatTraceService.GetChatTrace.
 *
 * - Steps: the chat's spans in the GenAI steps lens, the same component the
 *   observability console's trace view uses (Forge/Observability/genai).
 *   Selecting a step shows that span's metadata attributes.
 * - Model calls: one row per provider request (llm_call_usage), with its
 *   cost on its basis: reported, estimated (labelled so), unpriced, or
 *   unknown. Never $0 for an unknown, and the totals never add reported and
 *   estimated together.
 * - Completeness: a PARTIAL answer says why, in words, never an empty chart.
 * - A viewer of a shared chat gets the viewer's shape: no cost, and the tab
 *   says so.
 * - No scores: the lens shows them only when its host reads them, and this
 *   host does not. ScoresService.ListScores reads the caller's org's own
 *   telemetry tenant, while a chat's spans, and the thumbs its replies get
 *   (messageFeedback.ts, the ai_feedback event), are in Reliant's own store,
 *   which this tab reaches only through GetChatTrace. Scores come here when
 *   GetChatTrace carries them.
 *
 * Metadata only: no prompt, reply or tool argument is read or shown.
 */

import { useMemo, useState } from "react";
import { Code, ConnectError } from "@connectrpc/connect";
import { timestampMs, type Timestamp } from "@bufbuild/protobuf/wkt";
import { Activity, AlertTriangle, Loader2, RefreshCw, X } from "lucide-react";

import {
  ChatTraceCompleteness,
  ChatTracePartialReason,
  type ChatModelCall,
  type ChatTraceTotals,
  type GetChatTraceResponse,
} from "@/gen/reliant/v1/chat_trace_pb";
import { useGetChatTrace } from "@/hooks/chat-trace-service-hooks_gen";
import { cn } from "@/lib/utils";
import type { Span } from "@/services/controlPlane/observability/types";

import { AttributeTable } from "../../Forge/Observability/AttributeTable";
import { formatCount, formatDuration, formatTimestamp } from "../../Forge/Observability/format";
import { GenAISteps } from "../../Forge/Observability/genai/GenAISteps";
import { SidebarEmptyState } from "../../RightSidebar/shared";
import { chatTraceSpansToSpans } from "./chatTraceSpans";
import { callCostLabel, partialReasonText, totalCostLines } from "./chatTraceView";

function msOf(ts: Timestamp | undefined): number | undefined {
  return ts ? timestampMs(ts) : undefined;
}

const sectionLabel = "text-ui font-medium text-muted-foreground";

export function ChatTracePanel({ chatId }: { chatId?: string | null }) {
  if (!chatId) {
    return (
      <SidebarEmptyState
        icon={Activity}
        title="No chat selected"
        description="Select a chat to see its steps, model calls and cost"
        className="h-full"
      />
    );
  }
  // Keyed by chat, so a selected step never carries over to another chat.
  return <ChatTraceBody key={chatId} chatId={chatId} />;
}

function ChatTraceBody({ chatId }: { chatId: string }) {
  // The app's query defaults already hold: fresh for 30s, and NotFound (no
  // such chat, or not yours to read) is an answer, never retried.
  const query = useGetChatTrace({ chatId });
  const data = query.data;
  const spans = useMemo(() => (data ? chatTraceSpansToSpans(data.spans) : []), [data]);
  const [selectedSpanId, setSelectedSpanId] = useState<string | undefined>();
  const selected = selectedSpanId ? spans.find((s) => s.spanId === selectedSpanId) : undefined;

  if (query.isPending) {
    return (
      <div role="status" className="flex h-full items-center justify-center gap-2 text-ui text-muted-foreground" data-testid="chat-trace-loading">
        <Loader2 className="size-4 animate-spin motion-reduce:animate-none" aria-hidden />
        Loading trace…
      </div>
    );
  }

  if (query.error || !data) {
    const notFound = query.error ? ConnectError.from(query.error).code === Code.NotFound : false;
    return (
      <div className="p-3" data-testid="chat-trace-error">
        <div role="alert" className="space-y-2 rounded-xl border border-border bg-card p-3 text-ui">
          <p className="text-foreground">
            {notFound ? "This chat's trace is not available to you." : "Couldn't load this chat's trace."}
          </p>
          {!notFound && query.error && (
            <p className="text-meta text-muted-foreground">{ConnectError.from(query.error).rawMessage}</p>
          )}
          {!notFound && (
            <button
              type="button"
              onClick={() => void query.refetch()}
              className="inline-flex items-center gap-1.5 rounded-md border border-border px-2.5 py-1 text-ui text-foreground hover:bg-foreground/5 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            >
              <RefreshCw className="size-3.5" aria-hidden />
              Try again
            </button>
          )}
        </div>
      </div>
    );
  }

  const asOf = msOf(data.asOf);
  const partial = data.completeness === ChatTraceCompleteness.PARTIAL;
  const nothing = spans.length === 0 && data.modelCalls.length === 0;

  return (
    <div className="flex h-full flex-col" data-testid="chat-trace-panel">
      <div className="flex shrink-0 items-center justify-between gap-2 border-b border-border-subtle px-3 py-1.5">
        <span className="text-meta text-muted-foreground">
          {asOf !== undefined ? `As of ${formatTimestamp(asOf)}` : "Trace"}
        </span>
        <button
          type="button"
          onClick={() => void query.refetch()}
          disabled={query.isFetching}
          aria-label="Refresh trace"
          title="Refresh"
          className="inline-flex size-7 items-center justify-center rounded-md text-muted-foreground hover:bg-foreground/5 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50"
        >
          <RefreshCw className={cn("size-3.5", query.isFetching && "animate-spin motion-reduce:animate-none")} aria-hidden />
        </button>
      </div>

      <div className="flex-1 space-y-4 overflow-y-auto p-3">
        {data.viewer && (
          <p className="rounded-xl border border-border bg-card p-3 text-ui text-muted-foreground" data-testid="chat-trace-viewer">
            This chat was shared with you: you see its steps, timings, models and token counts. Cost, and who paid,
            are shown to the chat's owner only.
          </p>
        )}

        {partial && <PartialNotice data={data} />}

        {nothing && !partial ? (
          <SidebarEmptyState
            icon={Activity}
            title="Nothing recorded yet"
            description="Steps and model calls appear here once the agent has worked in this chat"
            size="sm"
          />
        ) : (
          <>
            <section aria-label="Steps" className="space-y-2">
              <h3 className={sectionLabel}>Steps</h3>
              {spans.length > 0 ? (
                // The lens speaks forge-ui's vocabulary, as in the console.
                <div className="forge-ui">
                  <GenAISteps
                    spans={spans}
                    selectedSpanId={selectedSpanId}
                    onSelect={(id) => setSelectedSpanId((prev) => (prev === id ? undefined : id))}
                  />
                </div>
              ) : (
                <p className="text-ui text-muted-foreground" data-testid="chat-trace-no-steps">
                  {partial ? "No steps to show: see above." : "No steps were recorded in this window."}
                </p>
              )}
              {selected && <StepDetail span={selected} onClose={() => setSelectedSpanId(undefined)} />}
            </section>

            <ModelCalls calls={data.modelCalls} totals={data.totals} viewer={data.viewer} />
          </>
        )}
      </div>
    </div>
  );
}

function PartialNotice({ data }: { data: GetChatTraceResponse }) {
  const reasons = data.partialReasons.length > 0 ? data.partialReasons : [ChatTracePartialReason.UNSPECIFIED];
  return (
    <div role="status" className="rounded-xl border border-border bg-card p-3" data-testid="chat-trace-partial">
      <p className="flex items-center gap-2 text-ui font-medium text-foreground">
        <AlertTriangle className="size-4 shrink-0 text-warning-ink" aria-hidden />
        Part of this trace is missing
      </p>
      <ul className="mt-1.5 list-disc space-y-1 pl-6 text-ui text-muted-foreground">
        {reasons.map((reason, i) => (
          <li key={`${reason}-${i}`} data-testid="chat-trace-partial-reason">
            {partialReasonText(reason)}
          </li>
        ))}
      </ul>
    </div>
  );
}

function StepDetail({ span, onClose }: { span: Span; onClose: () => void }) {
  return (
    <div className="space-y-2 rounded-xl border border-border bg-card p-3" data-testid="chat-trace-step-detail">
      <div className="flex items-start justify-between gap-2">
        <div className="min-w-0">
          <p className="truncate font-mono text-code text-foreground" title={span.name}>
            {span.name}
          </p>
          <p className="text-meta text-muted-foreground">
            {[span.kind, span.service, span.status, formatDuration(span.durationMs)].filter(Boolean).join(" · ")}
          </p>
        </div>
        <button
          type="button"
          onClick={onClose}
          aria-label="Close step details"
          className="inline-flex size-6 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-foreground/5 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          <X className="size-3.5" aria-hidden />
        </button>
      </div>
      <div className="forge-ui space-y-2">
        <AttributeTable title="Attributes" attributes={span.attributes} />
        {span.events.length > 0 && (
          <section aria-label="Events">
            <h4 className="mb-1 text-xs font-semibold text-ink-muted">Events</h4>
            <ul className="space-y-0.5 font-mono text-xs text-ink">
              {span.events.map((e, i) => (
                <li key={`${e.name}-${i}`}>
                  {e.name}{" "}
                  <span className="text-ink-muted">+{formatDuration(Math.max(0, e.timeMs - span.startMs))}</span>
                </li>
              ))}
            </ul>
          </section>
        )}
      </div>
    </div>
  );
}

function ModelCalls({ calls, totals, viewer }: { calls: ChatModelCall[]; totals: ChatTraceTotals | undefined; viewer: boolean }) {
  return (
    <section aria-label="Model calls" className="space-y-2">
      <h3 className={sectionLabel}>Model calls</h3>
      {totals && <Totals totals={totals} viewer={viewer} />}
      {calls.length === 0 ? (
        <p className="text-ui text-muted-foreground" data-testid="chat-trace-no-calls">
          No model calls in this window.
        </p>
      ) : (
        <ol className="rounded-xl border border-border bg-card" data-testid="chat-trace-calls">
          {calls.map((call, i) => (
            <ModelCallRow key={`${call.id || "call"}-${call.attempt}-${i}`} call={call} viewer={viewer} />
          ))}
        </ol>
      )}
    </section>
  );
}

function Totals({ totals, viewer }: { totals: ChatTraceTotals; viewer: boolean }) {
  const costLines = viewer ? [] : totalCostLines(totals);
  const errors = Number(totals.errorCalls);
  return (
    <dl className="grid grid-cols-[max-content_minmax(0,1fr)] gap-x-3 gap-y-1 text-ui" data-testid="chat-trace-totals">
      <dt className="text-muted-foreground">Calls</dt>
      <dd className="tabular-nums text-foreground">
        {formatCount(Number(totals.calls))}
        {errors > 0 && <span className="text-muted-foreground">, {formatCount(errors)} failed</span>}
      </dd>
      <dt className="text-muted-foreground">Tokens</dt>
      <dd
        className="tabular-nums text-foreground"
        title={`${totals.cacheReadTokens} read from cache, ${totals.cacheWriteTokens} written to cache`}
      >
        {formatCount(Number(totals.inputTokens))} in · {formatCount(Number(totals.outputTokens))} out
        {totals.cacheReadTokens > 0n && (
          <span className="text-muted-foreground"> · {formatCount(Number(totals.cacheReadTokens))} cached</span>
        )}
      </dd>
      <dt className="text-muted-foreground">Model time</dt>
      <dd className="tabular-nums text-foreground">{formatDuration(Number(totals.latencyMsTotal))}</dd>
      {!viewer && (
        <>
          <dt className="text-muted-foreground">Cost</dt>
          <dd className="space-y-0.5" data-testid="chat-trace-total-cost">
            {costLines.length === 0 ? (
              <span className="text-muted-foreground">none recorded</span>
            ) : (
              costLines.map((line) => (
                <div key={line.key} data-testid={`chat-trace-cost-${line.key}`} className="tabular-nums">
                  <span className="text-muted-foreground">{line.label}</span>{" "}
                  {line.amount && <span className="text-foreground">{line.amount}</span>}{" "}
                  <span className="text-muted-foreground">
                    ({formatCount(line.calls)} {line.calls === 1 ? "call" : "calls"})
                  </span>
                </div>
              ))
            )}
          </dd>
        </>
      )}
    </dl>
  );
}

function ModelCallRow({ call, viewer }: { call: ChatModelCall; viewer: boolean }) {
  const when = msOf(call.time);
  const cost = viewer ? undefined : callCostLabel(call);
  const failed = call.outcome === "error";
  return (
    <li className="space-y-0.5 border-b border-border-subtle px-3 py-2 last:border-b-0" data-testid="chat-trace-call">
      <div className="flex items-center gap-2 text-ui">
        <span
          aria-hidden
          className={cn(
            "size-2 shrink-0 rounded-full",
            failed ? "bg-destructive" : call.outcome === "success" ? "bg-success" : "bg-muted-foreground",
          )}
        />
        <span className="min-w-0 flex-1 truncate font-mono text-code text-foreground" title={call.provider ? `${call.provider} ${call.model}` : call.model}>
          {call.model || "unknown model"}
        </span>
        <span className="shrink-0 text-meta text-muted-foreground" data-testid="chat-trace-call-outcome">
          {failed ? call.errorClass || "error" : call.outcome || "outcome not recorded"}
        </span>
      </div>
      <div className="flex flex-wrap gap-x-2 text-meta text-muted-foreground tabular-nums">
        {when !== undefined && <span>{formatTimestamp(when)}</span>}
        {call.purpose && <span>{call.purpose}</span>}
        {call.attempt > 1 && <span>attempt {call.attempt}</span>}
        <span title={`${call.cacheReadTokens} read from cache, ${call.cacheWriteTokens} written to cache`}>
          {formatCount(Number(call.inputTokens))} in · {formatCount(Number(call.outputTokens))} out
        </span>
        <span title="Latency">{formatDuration(Number(call.latencyMs))}</span>
        {call.ttftMs !== undefined && <span title="Time to first token">TTFT {formatDuration(Number(call.ttftMs))}</span>}
        {cost && (
          <span title={cost.title} data-testid="chat-trace-call-cost" className={cn(cost.priced && "text-foreground")}>
            {cost.text}
          </span>
        )}
      </div>
    </li>
  );
}
