// Copyright (c) 2026 Reliant Labs

/**
 * Scores in the GenAI lens (scores.ts): a step's chips, and the Scores list
 * under the steps. Each score says what was judged, its value, who or what
 * judged it (an end user's thumbs, an LLM judge, a code evaluator, a
 * reviewer, the API), and the comment that came with it; a score of a step
 * selects that step.
 *
 * A control plane without ScoresService (an older release) is not an error to
 * show on every AI trace: the list is left out. A read that failed for
 * another reason says so in one line, and never hides the steps.
 */

import { Circle, Code, Plug, Scale, ThumbsDown, ThumbsUp, UserCheck } from "lucide-react";

import { cn } from "@/lib/utils";

import { formatTimestamp } from "../format";
import { SCORE_SOURCE_LABEL, type ScoreView, type TraceScores } from "./scores";

/** What the host knows of the trace's scores. */
export type LensScores =
  | { state: "loading" }
  | { state: "ready"; scores: TraceScores }
  /** The control plane has no ScoresService (an older release). */
  | { state: "unsupported" }
  | { state: "failed"; message: string };

/** The most chips a step shows; the rest are a count. */
const MAX_CHIPS = 2;

function ScoreIcon({ score, className }: { score: ScoreView; className?: string }) {
  const cls = cn("h-3 w-3 shrink-0", className);
  if (score.source === "user_feedback" && score.kind === "boolean" && score.value !== undefined) {
    return score.value >= 1 ? <ThumbsUp className={cls} aria-hidden="true" /> : <ThumbsDown className={cls} aria-hidden="true" />;
  }
  switch (score.source) {
    case "llm_judge":
      return <Scale className={cls} aria-hidden="true" />;
    case "code":
      return <Code className={cls} aria-hidden="true" />;
    case "human":
      return <UserCheck className={cls} aria-hidden="true" />;
    case "api":
      return <Plug className={cls} aria-hidden="true" />;
    default:
      return <Circle className={cls} aria-hidden="true" />;
  }
}

/** "helpfulness 0.82", or the thumbs alone for an end user's thumbs. */
function chipText(score: ScoreView): string {
  if (score.source === "user_feedback" && score.kind === "boolean") return score.display;
  return `${score.name} ${score.display}`;
}

function chipTitle(score: ScoreView): string {
  return [`${score.name}: ${score.display}`, SCORE_SOURCE_LABEL[score.source], score.author && `by ${score.author}`, score.comment].filter(Boolean).join(" · ");
}

/** A step's scores, compact, inside its row. */
export function ScoreChips({ scores }: { scores: readonly ScoreView[] }) {
  const shown = scores.slice(0, MAX_CHIPS);
  const rest = scores.length - shown.length;
  return (
    <span className="flex shrink-0 items-center gap-1" data-testid="genai-step-scores">
      {shown.map((score) => (
        <span
          key={score.id || `${score.name}-${score.source}-${score.author}`}
          className="inline-flex max-w-[10rem] items-center gap-1 rounded border border-border px-1 text-ink-muted"
          title={chipTitle(score)}
          data-testid="genai-step-score"
        >
          <ScoreIcon score={score} />
          <span className="truncate">{chipText(score)}</span>
        </span>
      ))}
      {rest > 0 && (
        <span className="text-ink-muted" title={`${rest} more: see Scores below`}>
          +{rest}
        </span>
      )}
    </span>
  );
}

function targetText(score: ScoreView): string {
  switch (score.target) {
    case "trace":
      return "This trace";
    case "conversation":
      return "This conversation";
    case "response":
      return `Response ${score.responseId}`;
    case "sample":
      return `Eval sample ${score.sampleId}`;
    default:
      return `Span ${score.spanId}`;
  }
}

function ScoreRow({
  score,
  stepLabel,
  onSelectSpan,
}: {
  score: ScoreView;
  stepLabel: string | undefined;
  onSelectSpan: (spanId: string) => void;
}) {
  return (
    <li className="space-y-0.5 px-3 py-2" data-testid="genai-score" data-source={score.source}>
      <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
        <ScoreIcon score={score} className="h-3.5 w-3.5 text-ink-muted" />
        <span className="font-medium text-ink">{score.name}</span>
        <span className={cn("text-ink", score.kind === "text" ? "" : "tabular-nums")} data-testid="genai-score-value">
          {score.display}
        </span>
        <span className="text-ink-muted" data-testid="genai-score-source">
          {SCORE_SOURCE_LABEL[score.source]}
        </span>
        {score.author && (
          <span className="truncate text-ink-muted" data-testid="genai-score-author">
            by <span className="font-mono">{score.author}</span>
          </span>
        )}
      </div>
      <div className="flex flex-wrap items-center gap-x-2 text-ink-muted">
        {score.target === "span" && stepLabel !== undefined ? (
          <button
            type="button"
            onClick={() => onSelectSpan(score.spanId)}
            className="underline-offset-2 hover:text-ink hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            data-testid="genai-score-target"
          >
            Step <span className="font-mono">{stepLabel}</span>
          </button>
        ) : (
          <span data-testid="genai-score-target">{targetText(score)}</span>
        )}
        {score.timeMs !== undefined && <span>{formatTimestamp(score.timeMs)}</span>}
      </div>
      {score.comment && (
        <p className="whitespace-pre-wrap break-words text-ink-muted" data-testid="genai-score-comment">
          {score.comment}
        </p>
      )}
    </li>
  );
}

/** Every score of the trace and its conversation, under the steps. */
export function ScoresSection({
  scores,
  stepLabels,
  onSelectSpan,
}: {
  scores: LensScores;
  /** Each step's label, by span id: a step's score names the step. */
  stepLabels: ReadonlyMap<string, string>;
  onSelectSpan: (spanId: string) => void;
}) {
  if (scores.state === "unsupported") return null;
  const list = scores.state === "ready" ? scores.scores.all : [];
  return (
    <section aria-label="Scores" className="space-y-1.5 text-xs" data-testid="genai-scores">
      <h4 className="font-semibold text-ink-muted">
        Scores
        {list.length > 0 && <span className="ml-1 font-normal tabular-nums">({list.length})</span>}
      </h4>
      {scores.state === "loading" ? (
        <p className="text-ink-muted" data-testid="genai-scores-loading">
          Reading scores…
        </p>
      ) : scores.state === "failed" ? (
        <p className="text-ink-muted" data-testid="genai-scores-failed">
          Scores could not be read{scores.message ? `: ${scores.message}` : "."}
        </p>
      ) : list.length === 0 ? (
        <p className="text-ink-muted" data-testid="genai-scores-empty">
          No scores yet. End-user feedback, evaluations and reviews of this trace or its conversation appear here.
        </p>
      ) : (
        <>
          <ol className="divide-y divide-border/60 rounded-lg border border-border">
            {list.map((score, i) => (
              <ScoreRow
                key={`${score.id || score.name}-${i}`}
                score={score}
                stepLabel={score.target === "span" ? stepLabels.get(score.spanId) : undefined}
                onSelectSpan={onSelectSpan}
              />
            ))}
          </ol>
          {scores.state === "ready" && scores.scores.truncated && (
            <p className="text-ink-muted" data-testid="genai-scores-truncated">
              Showing the first {list.length} scores.
            </p>
          )}
        </>
      )}
    </section>
  );
}
