// Copyright (c) 2026 Reliant Labs

/**
 * Review queues: the annotation queues the caller reviews (their inbox,
 * ListAnnotationQueues with `reviewing`), each with its progress; opening
 * one (the URL's `queue`) takes the next item for them (NextAnnotationItem,
 * which holds it for the queue's lease) and shows its target in the GenAI
 * lens beside the queue's instructions and rubric (ReviewItemPane). Submit
 * scores the item and Skip leaves it to the other reviewers
 * (DecideAnnotationItem); either takes the next item, until none is left.
 *
 * It is a signed-in person's view: taking and deciding items refuse a
 * machine credential (`reviewer_only`), since a review is a person's judgment.
 *
 * What the server refuses, it refuses with a reason (annotationQueues.ts
 * REVIEW_REFUSALS): each reads as one plain sentence here, with the way on
 * (back to the inbox, or the next item), never a retry of the same refusal.
 * A control plane without the queue rpcs (an older release) answers
 * Unimplemented: the inbox says so once and never asks again.
 */

import { useEffect, useRef, type ReactNode } from "react";
import { ArrowLeft, ChevronRight, ClipboardCheck, Inbox, Lock } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Card from "@/components/forge-ui/card";
import { isUnimplemented, useReviewDecide, useReviewNext, useReviewQueues } from "@/hooks/genai-queries";
import { obsErrorMessage } from "@/services/controlPlane/observability/errors";
import type { ObsScope } from "@/services/controlPlane/observability/types";

import type { ObsNavigate } from "../obsSearch";
import { ObsError, ObsLoadingRows, StateFrame } from "../ObsStates";
import { progressText, reviewRefusalOf, SCORED, SKIPPED, toQueueCounts, toReviewItem, type AnnotationValueInit, type ReviewQueue } from "./annotationQueues";
import { ReviewItemPane } from "./ReviewItemPane";

export interface ReviewInboxViewProps {
  scope: ObsScope;
  subject: string;
  /** The queue open for review (the URL's `queue`). Absent: the inbox. */
  queueId: string | undefined;
  navigate: ObsNavigate;
}

export function ReviewInboxView({ scope, subject, queueId, navigate }: ReviewInboxViewProps) {
  const queues = useReviewQueues(scope);
  const list = queues.data ?? [];
  const toInbox = () => navigate({ queue: undefined });

  let body: ReactNode;
  if (queues.isLoading) {
    body = (
      <Card padding="none">
        <ObsLoadingRows testId="obs-review-loading" rows={3} />
      </Card>
    );
  } else if (queues.error && !queues.data) {
    body = isUnimplemented(queues.error) ? (
      <StateFrame testId="obs-review-unsupported" icon={<ClipboardCheck className="h-4 w-4" />} title="This control plane can't list annotation queues">
        <p>Review queues need a newer control plane. Your AI traces are still in Traces and AI sessions.</p>
      </StateFrame>
    ) : (
      <ObsError error={queues.error} subject={subject} onRetry={() => void queues.refetch()} retrying={queues.isFetching} />
    );
  } else if (queueId) {
    const queue = list.find((q) => q.id === queueId);
    body = queue ? (
      <ReviewSession key={queue.id} scope={scope} queue={queue} onBack={toInbox} navigate={navigate} />
    ) : (
      <StateFrame
        testId="obs-review-queue-missing"
        icon={<Inbox className="h-4 w-4" />}
        title="This queue isn't in your review inbox"
        actions={<BackButton onClick={toInbox} />}
      >
        <p>It may be archived, in another environment than the one in scope, or you may no longer be one of its reviewers.</p>
      </StateFrame>
    );
  } else if (list.length === 0) {
    body = (
      <StateFrame testId="obs-review-empty" icon={<Inbox className="h-4 w-4" />} title="No queues to review">
        <p>When a queue&apos;s manager names you among its reviewers, the queue appears here with the AI traces and conversations it asks you to score.</p>
      </StateFrame>
    );
  } else {
    body = <QueueList queues={list} onOpen={(id) => navigate({ queue: id })} busy={queues.isFetching} />;
  }

  return (
    <div className="space-y-3" data-testid="obs-review">
      {body}
    </div>
  );
}

function BackButton({ onClick }: { onClick: () => void }) {
  return (
    <Button variant="ghost" size="sm" onClick={onClick} leftIcon={<ArrowLeft className="h-3.5 w-3.5" />} data-testid="obs-review-back">
      All queues
    </Button>
  );
}

function QueueList({ queues, onOpen, busy }: { queues: readonly ReviewQueue[]; onOpen: (id: string) => void; busy: boolean }) {
  return (
    <Card padding="none" data-testid="obs-review-queues" aria-busy={busy || undefined}>
      <ul className="divide-y divide-border-subtle">
        {queues.map((queue) => (
          <li key={queue.id}>
            <button
              type="button"
              onClick={() => onOpen(queue.id)}
              className="flex w-full items-center gap-3 px-4 py-3 text-left hover:bg-ink/5 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring"
              data-testid={`obs-review-queue-${queue.id}`}
            >
              <span className="min-w-0 flex-1 space-y-0.5">
                <span className="block truncate text-ui font-medium text-ink underline-offset-2 hover:underline">{queue.name}</span>
                {queue.description && <span className="block truncate text-meta text-ink-muted">{queue.description}</span>}
              </span>
              <span className="shrink-0 text-right">
                <span className="block text-ui tabular-nums text-ink" data-testid="obs-review-queue-left">
                  {queue.counts.pending} left
                </span>
                <span className="block text-meta tabular-nums text-ink-muted">
                  {queue.counts.done} of {queue.counts.total} done
                </span>
              </span>
              <ChevronRight className="h-4 w-4 shrink-0 text-ink-muted" aria-hidden="true" />
            </button>
          </li>
        ))}
      </ul>
    </Card>
  );
}

/** One queue open for review: the item the caller holds, until none is left. */
function ReviewSession({ scope, queue, onBack, navigate }: { scope: ObsScope; queue: ReviewQueue; onBack: () => void; navigate: ObsNavigate }) {
  const next = useReviewNext();
  const decide = useReviewDecide();
  const { mutate: askNext } = next;
  const { reset: resetDecide } = decide;
  const take = () => {
    resetDecide();
    askNext({ orgId: scope.orgId, queueId: queue.id });
  };
  // One take when the queue opens; every later one is a person's submit, skip or "next item".
  const asked = useRef(false);
  useEffect(() => {
    if (asked.current) return;
    asked.current = true;
    resetDecide();
    askNext({ orgId: scope.orgId, queueId: queue.id });
  }, [askNext, resetDecide, scope.orgId, queue.id]);

  const counts = next.data?.counts ? toQueueCounts(next.data.counts) : queue.counts;
  const item = next.data?.item ? toReviewItem(next.data.item) : undefined;

  const decideItem = (outcome: typeof SCORED | typeof SKIPPED, values: AnnotationValueInit[], comment: string) => {
    if (!item) return;
    decide.mutate({ orgId: scope.orgId, queueId: queue.id, itemId: item.id, outcome, values, comment }, { onSuccess: take });
  };

  let body: ReactNode;
  if (next.isIdle || next.isPending) {
    body = (
      <Card padding="none">
        <ObsLoadingRows testId="obs-review-taking" rows={4} />
      </Card>
    );
  } else if (next.error) {
    body = <TakeFailure error={next.error} onBack={onBack} onRetry={take} />;
  } else if (!item) {
    body = (
      <StateFrame testId="obs-review-done" icon={<ClipboardCheck className="h-4 w-4" />} title={`Nothing left for you in ${queue.name}`} actions={<BackButton onClick={onBack} />}>
        <p>
          Every item is scored, held by another reviewer, or one you have already decided. {progressText(counts)}.
        </p>
      </StateFrame>
    );
  } else {
    body = (
      <ReviewItemPane
        key={item.id}
        scope={scope}
        queue={queue}
        item={item}
        navigate={navigate}
        deciding={decide.isPending}
        decision={decide.error ? <DecideFailure error={decide.error} onBack={onBack} onNext={take} /> : null}
        onSubmit={(values, comment) => decideItem(SCORED, values, comment)}
        onSkip={(comment) => decideItem(SKIPPED, [], comment)}
      />
    );
  }

  return (
    <div className="space-y-3" data-testid="obs-review-session" data-queue={queue.id}>
      <div className="flex flex-wrap items-center gap-2">
        <BackButton onClick={onBack} />
        <h3 className="truncate text-ui font-semibold text-ink" data-testid="obs-review-queue-name">
          {queue.name}
        </h3>
        <span className="text-meta tabular-nums text-ink-muted" data-testid="obs-review-progress">
          {progressText(counts)}
        </span>
      </div>
      {body}
    </div>
  );
}

/** Why the next item could not be taken. */
function TakeFailure({ error, onBack, onRetry }: { error: unknown; onBack: () => void; onRetry: () => void }) {
  if (isUnimplemented(error)) {
    return (
      <StateFrame testId="obs-review-take-unsupported" icon={<ClipboardCheck className="h-4 w-4" />} title="This control plane can't hand out review items" actions={<BackButton onClick={onBack} />}>
        <p>Reviewing needs a newer control plane.</p>
      </StateFrame>
    );
  }
  const refusal = reviewRefusalOf(error);
  if (refusal) {
    return (
      <StateFrame
        testId="obs-review-refused"
        icon={<Lock className="h-4 w-4" />}
        title={refusal.message}
        actions={
          refusal.scope === "queue" ? (
            <BackButton onClick={onBack} />
          ) : (
            <Button variant="outline" size="sm" onClick={onRetry} data-testid="obs-review-next">
              Next item
            </Button>
          )
        }
      />
    );
  }
  return (
    <StateFrame
      testId="obs-review-take-error"
      tone="error"
      icon={<Lock className="h-4 w-4" />}
      title="The next item could not be taken"
      actions={
        <Button variant="outline" size="sm" onClick={onRetry} data-testid="obs-review-retry">
          Try again
        </Button>
      }
    >
      <p className="break-words">{obsErrorMessage(error)}</p>
    </StateFrame>
  );
}

/** Why a submit or skip was refused, beside the form: the way on, never a retry of the same refusal. */
function DecideFailure({ error, onBack, onNext }: { error: unknown; onBack: () => void; onNext: () => void }) {
  if (isUnimplemented(error)) {
    return (
      <p role="alert" className="text-meta text-danger-ink" data-testid="obs-review-decide-unsupported">
        This control plane can&apos;t record review decisions.
      </p>
    );
  }
  const refusal = reviewRefusalOf(error);
  if (refusal) {
    return (
      <div role="alert" className="space-y-2" data-testid="obs-review-decide-refused" data-reason={refusal.reason}>
        <p className="text-meta text-ink">{refusal.message}</p>
        {refusal.scope === "item" && (
          <Button variant="outline" size="sm" onClick={onNext} data-testid="obs-review-decide-next">
            Next item
          </Button>
        )}
        {refusal.scope === "queue" && <BackButton onClick={onBack} />}
      </div>
    );
  }
  return (
    <p role="alert" className="break-words text-meta text-danger-ink" data-testid="obs-review-decide-error">
      Your decision was not recorded: {obsErrorMessage(error)}
    </p>
  );
}
