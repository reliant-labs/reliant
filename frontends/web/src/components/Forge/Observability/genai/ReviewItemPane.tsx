// Copyright (c) 2026 Reliant Labs

/**
 * One annotation item under review: its target in the GenAI lens, and the
 * queue's instructions and rubric beside it.
 *
 * The target is read as any trace or conversation is read in the console:
 * a trace through GetTrace in the queue's environment, its steps, tokens,
 * latency and scores in GenAISteps; a conversation by its scores, with its
 * traces one click away. Content (prompts, completions, tool I/O) is never in
 * a queue rpc: it is read only by GenAIMessages, from GenAIContentService
 * behind obs:content:read, and only once the reviewer selects a step — every
 * content read is audited, so opening an item reads none. Without the grant
 * the lens is metadata, and GenAIMessages says why.
 *
 * The rubric (annotationQueues.ts checkRubric) is the queue's criteria, one
 * control each: a number within the criterion's bounds, yes or no, one of
 * its labels, or text. A criterion left empty is not scored; at least one
 * must be. The comment is written on each score.
 */

import { useMemo, useState, type ReactNode } from "react";
import { ExternalLink, Waypoints } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Card from "@/components/forge-ui/card";
import Input from "@/components/forge-ui/input";
import Textarea from "@/components/forge-ui/textarea";
import { lensScoresOf, useConversationScores, useTraceScores } from "@/hooks/genai-queries";
import { useTrace } from "@/hooks/observability-queries";
import { cn } from "@/lib/utils";
import { keepsLastResult } from "@/services/controlPlane/observability/quota";
import type { ObsScope } from "@/services/controlPlane/observability/types";

import { SEGMENTED, segmentTone } from "../../controlStyles";
import { CommentBody } from "../Errors/CommentBody";
import { formatDuration } from "../format";
import { shortId } from "../LogsView";
import type { ObsNavigate } from "../obsSearch";
import { ObsError, ObsLoadingRows } from "../ObsStates";
import { aiKeyToken, aiTraceTokens } from "./aiSessions";
import { checkRubric, MAX_TEXT, rubricEntry, rubricError, type AnnotationValueInit, type Criterion, type ReviewItem, type ReviewQueue, type RubricInput } from "./annotationQueues";
import { GenAIMessages, isGenAISpan } from "./GenAIMessages";
import { GenAISteps } from "./GenAISteps";
import { hasGenAI } from "./genaiTrace";
import { ScoresSection } from "./ScoresList";

export interface ReviewItemPaneProps {
  scope: ObsScope;
  queue: ReviewQueue;
  item: ReviewItem;
  navigate: ObsNavigate;
  /** A submit or skip is in flight. */
  deciding: boolean;
  /** Why the last submit or skip was refused, shown beside the buttons. */
  decision: ReactNode;
  onSubmit: (values: AnnotationValueInit[], comment: string) => void;
  onSkip: (comment: string) => void;
}

export function ReviewItemPane({ scope, queue, item, navigate, deciding, decision, onSubmit, onSkip }: ReviewItemPaneProps) {
  // The target is in the queue's one environment: its trace, scores and content are read there.
  const targetScope = useMemo<ObsScope>(() => ({ orgId: scope.orgId, envIds: [queue.environmentId], filters: [] }), [scope.orgId, queue.environmentId]);
  const { traceId, conversationId } = item.target;

  return (
    <div className="grid grid-cols-[minmax(0,1fr)] gap-4 xl:grid-cols-[minmax(0,3fr)_minmax(20rem,1fr)]" data-testid="obs-review-item" data-item={item.id}>
      <Card padding="md" className="min-w-0">
        {traceId ? (
          <TraceTarget scope={targetScope} item={item} navigate={navigate} />
        ) : conversationId ? (
          <ConversationTarget scope={targetScope} conversationId={conversationId} navigate={navigate} />
        ) : (
          <p className="text-ui text-ink-muted" data-testid="obs-review-no-target">
            This item names no trace or conversation this console can open.
          </p>
        )}
      </Card>
      <Card padding="md" className="self-start">
        <div className="space-y-4">
          {item.sourceNote && (
            <p className="text-meta text-ink-muted" data-testid="obs-review-source-note">
              Added for <span className="font-mono text-ink">{item.sourceNote}</span>
            </p>
          )}
          {queue.instructions && (
            <section aria-label="Instructions" className="space-y-1" data-testid="obs-review-instructions">
              <h4 className="text-ui font-semibold text-ink">Instructions</h4>
              <CommentBody body={queue.instructions} />
            </section>
          )}
          <RubricForm criteria={queue.criteria} deciding={deciding} decision={decision} onSubmit={onSubmit} onSkip={onSkip} />
        </div>
      </Card>
    </div>
  );
}

/** Opens the conversation's AI session, leaving the queue (the hold stays). */
function openConversation(navigate: ObsNavigate, conversationId: string) {
  navigate({ view: "ai", aiBy: undefined, f: [aiKeyToken(undefined, conversationId)], trace: undefined, span: undefined, cursor: undefined, queue: undefined });
}

function TraceTarget({ scope, item, navigate }: { scope: ObsScope; item: ReviewItem; navigate: ObsNavigate }) {
  const { traceId, spanId } = item.target;
  const trace = useTrace(scope, traceId, "7d");
  const spans = useMemo(() => trace.data?.spans ?? [], [trace.data]);
  const genai = hasGenAI(spans);
  const scores = useTraceScores(scope, traceId, spans, genai);
  // Nothing is selected until the reviewer picks a step: selecting one reads its content, and that read is audited.
  const [selectedId, setSelectedId] = useState<string | undefined>(undefined);
  const selected = spans.find((span) => span.spanId === selectedId);
  const target = spanId ? spans.find((span) => span.spanId === spanId) : undefined;

  const openInTraces = (
    <Button
      variant="ghost"
      size="sm"
      onClick={() => navigate({ view: "traces", trace: traceId, span: spanId || undefined, q: undefined, f: undefined, cursor: undefined, queue: undefined })}
      leftIcon={<ExternalLink className="h-3.5 w-3.5" />}
      data-testid="obs-review-open-trace"
    >
      Open in Traces
    </Button>
  );

  if (trace.isLoading) return <ObsLoadingRows testId="obs-review-trace-loading" rows={6} />;
  if (trace.error && !keepsLastResult(trace.error, trace.data)) {
    return <ObsError error={trace.error} subject="this item's trace" onRetry={() => void trace.refetch()} retrying={trace.isFetching} />;
  }
  if (spans.length === 0) {
    return (
      <p role="status" className="text-ui text-ink-muted" data-testid="obs-review-trace-empty">
        No spans were found for trace <span className="font-mono text-ink">{shortId(traceId)}</span> in the last 7 days. It may be past retention or dropped by
        sampling: skip it, or score what the rubric can judge without it.
      </p>
    );
  }

  return (
    <div className="space-y-3" data-testid="obs-review-trace">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="flex flex-wrap items-center gap-2 text-ui text-ink">
          <Waypoints className="h-4 w-4 text-ink-muted" aria-hidden="true" />
          <span>
            Trace <span className="font-mono" title={traceId}>{shortId(traceId)}</span>
          </span>
          {target && (
            <button
              type="button"
              onClick={() => setSelectedId(target.spanId)}
              className="text-meta text-ink-muted underline-offset-2 hover:text-ink hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              data-testid="obs-review-target-step"
            >
              Judging the step <span className="font-mono">{target.name}</span>
            </button>
          )}
        </p>
        {openInTraces}
      </div>
      {genai ? (
        <GenAISteps
          spans={spans}
          selectedSpanId={selected?.spanId}
          onSelect={setSelectedId}
          scores={lensScoresOf(scores)}
          onOpenConversation={(id) => openConversation(navigate, id)}
        />
      ) : (
        <p className="text-ui text-ink-muted" data-testid="obs-review-no-steps">
          This trace has no AI steps. Open it in Traces to see its waterfall.
        </p>
      )}
      {selected && isGenAISpan(selected) ? (
        <section aria-label="Selected step" className="space-y-2 border-t border-border-subtle pt-3" data-testid="obs-review-step">
          <p className="text-meta text-ink-muted">
            <span className="font-mono text-ink">{selected.name}</span> · {selected.service} · {formatDuration(selected.durationMs)}
            {selected.status === "error" && <span className="text-danger-ink"> · failed</span>}
          </p>
          <GenAIMessages scope={scope} spans={spans} traceId={traceId} span={selected} />
        </section>
      ) : (
        genai && (
          <p className="text-meta text-ink-muted" data-testid="obs-review-select-step">
            Select a step to read its messages. Reading them needs obs:content:read in this environment, and every read is audited.
          </p>
        )
      )}
    </div>
  );
}

function ConversationTarget({ scope, conversationId, navigate }: { scope: ObsScope; conversationId: string; navigate: ObsNavigate }) {
  const scores = useConversationScores(scope, conversationId);
  return (
    <div className="space-y-3" data-testid="obs-review-conversation">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="text-ui text-ink">
          Conversation <span className="font-mono">{conversationId}</span>
        </p>
        <span className="flex flex-wrap gap-2">
          <Button variant="ghost" size="sm" onClick={() => openConversation(navigate, conversationId)} data-testid="obs-review-open-session">
            Open its AI session
          </Button>
          <Button
            variant="ghost"
            size="sm"
            onClick={() => navigate({ view: "traces", f: aiTraceTokens(undefined, conversationId), trace: undefined, span: undefined, cursor: undefined, queue: undefined })}
            leftIcon={<ExternalLink className="h-3.5 w-3.5" />}
            data-testid="obs-review-open-traces"
          >
            Open its traces
          </Button>
        </span>
      </div>
      <p className="text-meta text-ink-muted">
        A conversation&apos;s messages are read one trace at a time: open its traces and select a step to read them (obs:content:read, audited). Your
        hold on this item stays while you do.
      </p>
      <ScoresSection scores={lensScoresOf(scores)} stepLabels={NO_STEPS} onSelectSpan={() => undefined} />
    </div>
  );
}

const NO_STEPS: ReadonlyMap<string, string> = new Map();

// ── The rubric ──────────────────────────────────────────────────────────────

function RubricForm({
  criteria,
  deciding,
  decision,
  onSubmit,
  onSkip,
}: {
  criteria: readonly Criterion[];
  deciding: boolean;
  decision: ReactNode;
  onSubmit: (values: AnnotationValueInit[], comment: string) => void;
  onSkip: (comment: string) => void;
}) {
  const [input, setInput] = useState<RubricInput>({});
  const [comment, setComment] = useState("");
  const [attempted, setAttempted] = useState(false);
  const check = checkRubric(criteria, input);
  const shown = attempted ? check : undefined;
  const set = (name: string, value: string) => setInput((prev) => ({ ...prev, [name]: value }));

  const submit = () => {
    setAttempted(true);
    if (Object.keys(check.errors).length > 0 || check.formError) return;
    onSubmit(check.values, comment.trim());
  };

  return (
    <form
      // checkRubric owns validation: a native min/max refusal would stop the submit before it, and its inline error never shows.
      noValidate
      aria-label="Rubric"
      className="space-y-4"
      data-testid="obs-review-rubric"
      onSubmit={(event) => {
        event.preventDefault();
        submit();
      }}
    >
      {criteria.map((criterion) => (
        <CriterionField key={criterion.name} criterion={criterion} value={rubricEntry(input, criterion.name)} error={rubricError(shown, criterion.name)} onChange={(v) => set(criterion.name, v)} />
      ))}
      <div className="space-y-1">
        <label htmlFor="obs-review-comment" className="block text-ui font-medium text-ink">
          Comment <span className="font-normal text-ink-muted">(optional)</span>
        </label>
        <Textarea
          id="obs-review-comment"
          textareaSize="sm"
          value={comment}
          maxLength={MAX_TEXT}
          onChange={(event) => setComment(event.target.value)}
          data-testid="obs-review-comment"
        />
        <p className="text-meta text-ink-muted">Written on each score. Keep prompt and completion content out of it.</p>
      </div>
      {shown?.formError && (
        <p role="alert" className="text-meta text-danger-ink" data-testid="obs-review-form-error">
          {shown.formError}
        </p>
      )}
      {decision}
      <div className="flex flex-wrap gap-2">
        <Button type="submit" variant="primary" size="sm" loading={deciding} disabled={deciding} data-testid="obs-review-submit">
          Submit scores
        </Button>
        <Button type="button" variant="outline" size="sm" disabled={deciding} onClick={() => onSkip(comment.trim())} data-testid="obs-review-skip">
          Skip
        </Button>
      </div>
    </form>
  );
}

function CriterionField({ criterion, value, error, onChange }: { criterion: Criterion; value: string; error: string | undefined; onChange: (value: string) => void }) {
  const id = `obs-review-criterion-${criterion.name}`;
  const hint =
    criterion.kind === "numeric" && (criterion.min !== undefined || criterion.max !== undefined)
      ? `${criterion.min ?? "…"} to ${criterion.max ?? "…"}`
      : undefined;

  let control: ReactNode;
  switch (criterion.kind) {
    case "numeric":
      control = (
        <Input
          id={id}
          type="number"
          inputMode="decimal"
          step="any"
          inputSize="sm"
          min={criterion.min}
          max={criterion.max}
          value={value}
          invalid={!!error}
          onChange={(event) => onChange(event.target.value)}
          className="w-32"
          data-testid={`${id}-input`}
        />
      );
      break;
    case "boolean":
      control = (
        <Choices
          labelledBy={`${id}-label`}
          options={[
            ["1", "Yes"],
            ["0", "No"],
          ]}
          value={value}
          onChange={onChange}
          testId={id}
        />
      );
      break;
    case "categorical":
      control = <Choices labelledBy={`${id}-label`} options={criterion.categories.map((c) => [c, c] as const)} value={value} onChange={onChange} testId={id} />;
      break;
    case "text":
      control = (
        <Textarea id={id} textareaSize="sm" value={value} maxLength={MAX_TEXT} invalid={!!error} onChange={(event) => onChange(event.target.value)} data-testid={`${id}-input`} />
      );
      break;
    default:
      control = <p className="text-meta text-ink-muted">This console can&apos;t score this kind of criterion; leave it to a newer console.</p>;
  }

  return (
    <div className="space-y-1" data-testid={id} data-kind={criterion.kind}>
      <label id={`${id}-label`} htmlFor={criterion.kind === "numeric" || criterion.kind === "text" ? id : undefined} className="block text-ui font-medium text-ink">
        {criterion.name}
        {hint && <span className="ml-1.5 font-normal tabular-nums text-ink-muted">{hint}</span>}
      </label>
      {criterion.description && <p className="text-meta text-ink-muted">{criterion.description}</p>}
      {control}
      {error && (
        <p className="text-meta text-danger-ink" data-testid={`${id}-error`}>
          {error}
        </p>
      )}
    </div>
  );
}

/** One of a few values, or none: pressing the chosen one again clears it. */
function Choices({
  labelledBy,
  options,
  value,
  onChange,
  testId,
}: {
  labelledBy: string;
  options: readonly (readonly [string, string])[];
  value: string;
  onChange: (value: string) => void;
  testId: string;
}) {
  return (
    <div role="group" aria-labelledby={labelledBy} className={cn(SEGMENTED, "flex-wrap")}>
      {options.map(([v, label]) => (
        <button
          key={v}
          type="button"
          aria-pressed={value === v}
          onClick={() => onChange(value === v ? "" : v)}
          className={cn("rounded-md px-2.5 py-1 text-meta transition-colors focus:outline-none focus-visible:ring-2 focus-visible:ring-ring", segmentTone(value === v))}
          data-testid={`${testId}-choice-${v}`}
        >
          {label}
        </button>
      ))}
    </div>
  );
}
