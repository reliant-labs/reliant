// Copyright (c) 2025 Reliant Labs

/**
 * The composer of a chat member at reply or manage, in someone else's chat
 * (control-plane docs/design/chat-collaboration.md §2.1, §5.2, §14).
 *
 * A member's message is delivered to the OWNER's agent, on the owner's
 * machine, with the owner's access, so this composer says so in one line, and
 * it sends text only: no attachments (no button, no paste, no drop), no model,
 * mode, preset, workflow or parameter picker, at manage too. The request
 * carries the text, the client id and the thread in view, nothing else
 * (chatStore.sendAsMember), so the server never refuses it for carrying the
 * owner's settings.
 *
 * A blocking question the agent asked in the thread in view takes the box's
 * place, as in the owner's composer, and is answered as the member.
 *
 * Every refusal keeps what was typed (lib/memberReplies). A NOT_FOUND means
 * the member's access went away: the chat is re-read, and the chat view
 * swaps this composer for the read-only notice without a reload.
 */

import { useCallback, useEffect, useImperativeHandle, useMemo, useRef, useState } from "react";

import type { Chat } from "@/api/client";
import { chatKeys } from "@/hooks/chat-queries";
import { answerQuestion, usePendingQuestions } from "@/hooks/question-queries";
import { questionServiceKeys } from "@/hooks/question-service-hooks_gen";
import { useOrgMemberDisplayNames } from "@/hooks/sharing-queries";
import { sendWithDaemonWait } from "@/lib/daemon-retry";
import { memberRefusal } from "@/lib/memberReplies";
import { newClientMessageId } from "@/lib/pendingSends";
import { questionForThread } from "@/lib/pendingQuestions";
import { queryClient } from "@/lib/query-client";
import { useActiveOrgStore } from "@/store/activeOrgStore";
import { useChatStore } from "@/store/chatStore";

import { askUserQuestionItems, isTaskAskUserMetadata } from "./askUserUtils";
import { ComposerActionSlot } from "./ChatActionButtons";
import { ChatTextArea } from "./ChatTextArea";
import { ComposerFrame } from "./ComposerFrame";
import { QuestionPrompt, type QuestionAnswer } from "./QuestionPrompt";
import { TaskPrompt } from "./TaskPrompt";
import { useQuoteTarget } from "./quoteTarget";
import { useCoarsePointer } from "./useCoarsePointer";
import { detectPlatform } from "../../lib/keyboard/platform";

// A member attaches nothing (§6.4): a file dropped here is neither uploaded
// nor left to the browser, which would open it in place of the app.
const REFUSE_FILE_DROPS = {
  onDragOver: (event: React.DragEvent) => {
    if (event.dataTransfer?.types?.includes("Files")) event.preventDefault();
  },
  onDrop: (event: React.DragEvent) => {
    if (event.dataTransfer?.types?.includes("Files")) event.preventDefault();
  },
};

// What a member typed, per chat, while they move around the app.
const drafts = new Map<string, string>();

/** The line under the box: whose agent this reaches, in the owner's name when the roster has it. */
export function memberDisclosure(ownerName: string | undefined): string {
  return ownerName
    ? `Your messages go to ${ownerName}'s agent and run on their machine with their access.`
    : "Your messages go to the owner's agent and run on their machine with their access.";
}

export interface MemberComposerProps {
  chat: Chat;
  /** The thread in view; a side thread's id sends there, else the main thread. */
  selectedThreadId?: string | null;
  /** Called once a message is accepted (the timeline scrolls to it). */
  onSent?: () => void;
  textareaRef?: React.Ref<HTMLTextAreaElement>;
}

export function MemberComposer({ chat, selectedThreadId, onSent, textareaRef }: MemberComposerProps) {
  const chatId = chat.id;
  const names = useOrgMemberDisplayNames(chat.orgId ?? null);
  const ownerName = names.get(chat.userId);
  const me = useActiveOrgStore((state) => state.userId);

  const [draft, setDraftState] = useState(() => drafts.get(chatId) ?? "");
  const setDraft = useCallback(
    (text: string) => {
      if (text) drafts.set(chatId, text);
      else drafts.delete(chatId);
      setDraftState(text);
    },
    [chatId],
  );
  const [error, setError] = useState("");
  const [sending, setSending] = useState(false);
  const inFlight = useRef(false);
  // The id of a send that failed, kept while its text is unchanged: sending
  // the same text again is the same message, so one the server did take
  // (its answer lost on the way back) is not queued twice (§6.3).
  const lastFailed = useRef<{ text: string; id: string } | null>(null);

  const targetThread = selectedThreadId && selectedThreadId !== chatId ? selectedThreadId : undefined;

  // The question the thread in view is parked on (never "the chat's newest").
  const { data: pending } = usePendingQuestions(chatId);
  const question = useMemo(
    () => questionForThread(pending?.questions, chatId, selectedThreadId, chat.workflowId),
    [pending, chatId, selectedThreadId, chat.workflowId],
  );
  const items = useMemo(() => askUserQuestionItems(question?.metadata), [question?.metadata]);
  const isTask = useMemo(() => isTaskAskUserMetadata(question?.metadata), [question?.metadata]);
  const [composeDuring, setComposeDuring] = useState<string | null>(null);
  const showQuestion = !!question && !!items && composeDuring !== question.questionId;
  const boxRef = useRef<HTMLTextAreaElement>(null);
  // Every render: the box comes and goes with a question.
  useImperativeHandle(textareaRef, () => boxRef.current!);
  useQuoteTarget({
    chatId,
    textarea: boxRef,
    text: draft,
    write: (text) => {
      if (showQuestion) setComposeDuring(question.questionId);
      setDraft(text);
    },
  });
  // QuestionPrompt locks itself once submitted; a new key re-arms it after a refusal.
  const [attempt, setAttempt] = useState(0);
  const [answerError, setAnswerError] = useState("");
  useEffect(() => setAnswerError(""), [question?.questionId]);

  const followRefusal = useCallback(
    (accessLost: boolean, questionTaken: boolean) => {
      if (accessLost) void queryClient.invalidateQueries({ queryKey: chatKeys.detail(chatId) });
      if (questionTaken) void queryClient.invalidateQueries({ queryKey: questionServiceKeys.all });
    },
    [chatId],
  );

  const send = useCallback(async () => {
    const text = draft.trim();
    if (!text || inFlight.current) return;
    inFlight.current = true;
    setSending(true);
    setError("");
    const clientMessageId = lastFailed.current?.text === text ? lastFailed.current.id : newClientMessageId();
    try {
      // A machine still waking is waited for, under one id, so the retries are one message.
      await sendWithDaemonWait({
        action: () =>
          useChatStore.getState().sendAsMember(chatId, text, {
            targetThread,
            clientMessageId,
            authorUserId: me ?? undefined,
          }),
      });
      // Clear only what was sent: text typed meanwhile stays.
      setDraftState((current) => {
        const next = current.trim() === text ? "" : current;
        if (next) drafts.set(chatId, next);
        else drafts.delete(chatId);
        return next;
      });
      lastFailed.current = null;
      onSent?.();
    } catch (err) {
      lastFailed.current = { text, id: clientMessageId };
      const refusal = memberRefusal(err, "message");
      setError(refusal.text);
      followRefusal(refusal.accessLost, false);
    } finally {
      inFlight.current = false;
      setSending(false);
    }
  }, [draft, chatId, targetThread, me, onSent, followRefusal]);

  const answer = useCallback(
    async (reply: { answers: QuestionAnswer[] }) => {
      if (!question) return;
      setAnswerError("");
      try {
        await answerQuestion(chatId, question.questionId, reply);
      } catch (err) {
        const refusal = memberRefusal(err, "answer");
        setAnswerError(refusal.text);
        followRefusal(refusal.accessLost, refusal.questionTaken);
        setAttempt((n) => n + 1);
      }
    },
    [chatId, question, followRefusal],
  );

  const coarsePointer = useCoarsePointer();
  const { isMac } = detectPlatform();
  const sendKeyHint = coarsePointer ? (isMac ? "⌘↵" : "Ctrl+Enter") : "Enter";
  const hasText = draft.trim().length > 0;

  return (
    <div data-testid="member-composer">
      <ComposerFrame pendingQuestion={showQuestion} dragHandlers={REFUSE_FILE_DROPS}>
        {showQuestion && items ? (
          <>
            {isTask ? (
              <TaskPrompt key={attempt} tasks={items.map((item) => item.question)} onSubmit={(a) => void answer(a)} />
            ) : (
              <QuestionPrompt key={attempt} questions={items} onSubmit={(a) => void answer(a)} />
            )}
            {answerError && (
              <p role="alert" className="px-2 pb-1 text-ui text-destructive-ink" data-testid="member-answer-error">
                {answerError}
              </p>
            )}
            <div className="flex justify-end px-2 pb-1">
              <button
                type="button"
                onClick={() => setComposeDuring(question?.questionId ?? null)}
                className="inline-flex min-h-8 items-center rounded-md px-2 text-meta font-medium text-muted-foreground hover:bg-foreground/5 hover:text-foreground focus:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              >
                Send a message instead
              </button>
            </div>
          </>
        ) : (
          <>
          {question && items && (
            <div className="flex items-center justify-between gap-2 px-2 pt-2 text-meta text-warning-ink">
              <span>
                {isTask ? "The agent is waiting for a to-do to be marked done." : "The agent is waiting on an answer to a question."}
              </span>
              <button
                type="button"
                onClick={() => setComposeDuring(null)}
                className="inline-flex min-h-8 shrink-0 items-center rounded-md px-2 font-medium hover:bg-warning/10 focus:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              >
                {isTask ? "Mark it" : "Answer it"}
              </button>
            </div>
          )}
          <div className="flex items-end gap-1">
            <div className="min-w-0 flex-1">
              <ChatTextArea
                ref={boxRef}
                value={draft}
                onChange={setDraft}
                onSend={() => void send()}
                isolated
                chatId={chatId}
                placeholder="Message the agent"
              />
            </div>
            <ComposerActionSlot
              onSend={() => void send()}
              isStreaming={false}
              hasContent={hasText}
              hasText={hasText}
              disabled={sending}
              sendKeyHint={sendKeyHint}
            />
          </div>
          </>
        )}
      </ComposerFrame>
      <div className="px-[var(--chat-gutter)]">
        <div className="mx-auto max-w-[var(--chat-column)] px-1 pb-2">
          {error && (
            <p role="alert" className="pb-1 text-ui text-destructive-ink" data-testid="member-send-error">
              {error}
            </p>
          )}
          <p className="text-meta text-muted-foreground" data-testid="member-composer-disclosure">
            {memberDisclosure(ownerName)}
          </p>
        </div>
      </div>
    </div>
  );
}
