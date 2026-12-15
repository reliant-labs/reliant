/**
 * Thumbs up / down on an agent reply, sent as the `ai_feedback` product event
 * (forge `pkg/observe/genai/scores.go` is the contract; dev-docs/product-events.md).
 * control-plane's scores views materialise each event into a `user_feedback`
 * score on the conversation, so the reply's rating shows beside its trace.
 *
 * The score targets the conversation, not a span: the web has no trace or span
 * id for a message. `conversation_id` is the message's own chat, the id every
 * GenAI span of the run that wrote it carries as `gen_ai.conversation.id`
 * (internal/telemetry/ai_spans.go); a sub-agent's turns are threads of the same
 * chat, and a branch shows its parent's messages with the parent's chat id.
 * `score_id` is the message id, so rating the same reply again (the other
 * thumb) replaces the score rather than adding one.
 *
 * The choice is held for the page's lifetime, keyed by message id, so a row
 * that scrolls out and back in keeps its highlight. There is no read of past
 * ratings: after a reload the thumbs start unselected.
 */

import { useCallback, useSyncExternalStore } from "react";
import { trackEvent } from "../../lib/analytics";

/** 1 is thumbs up, 0 thumbs down: the contract's boolean score. */
export type MessageFeedbackValue = 0 | 1;

export const AI_FEEDBACK_EVENT = "ai_feedback";

const chosen = new Map<string, MessageFeedbackValue>();
const listeners = new Set<() => void>();

function subscribe(listener: () => void): () => void {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

/** The ids a rating is sent with: the reply and where it was written. */
export interface FeedbackTarget {
  messageId: string;
  conversationId: string;
  threadId?: string;
}

/**
 * Rate a reply. Choosing the value it already has sends nothing; choosing the
 * other one sends it again under the same score id, which edits the score.
 */
export function rateMessage(target: FeedbackTarget, value: MessageFeedbackValue): void {
  if (chosen.get(target.messageId) === value) return;
  chosen.set(target.messageId, value);
  for (const listener of listeners) listener();
  trackEvent(AI_FEEDBACK_EVENT, {
    conversation_id: target.conversationId,
    value,
    score_id: target.messageId,
    message_id: target.messageId,
    ...(target.threadId ? { thread_id: target.threadId } : {}),
  });
}

/** The reply's current rating, and the function that changes it. */
export function useMessageFeedback(target: FeedbackTarget): {
  value: MessageFeedbackValue | undefined;
  rate: (value: MessageFeedbackValue) => void;
} {
  const { messageId, conversationId, threadId } = target;
  const value = useSyncExternalStore(subscribe, () => chosen.get(messageId));
  const rate = useCallback(
    (next: MessageFeedbackValue) => rateMessage({ messageId, conversationId, threadId }, next),
    [messageId, conversationId, threadId],
  );
  return { value, rate };
}

/** Forget every rating. Tests only. */
export function resetMessageFeedbackForTests(): void {
  chosen.clear();
  for (const listener of listeners) listener();
}
