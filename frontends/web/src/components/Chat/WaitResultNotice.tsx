// Copyright (c) 2026 Reliant Labs

/**
 * A wait's result in the transcript (AgentMessageKind.WAIT_RESULT): the
 * condition the agent waited on held, or the wait timed out (or could not be
 * checked), and the chat resumed with this message. The server writes it
 * into the waiting thread's own mailbox, so it keeps role USER for the model;
 * it is neither the person's message nor another agent's, and renders as a
 * system notice: "Wait resolved · PR reliant-labs/reliant#1234 merged (merge
 * commit 3f9c2ab) — waited 1d 3h", then the note the agent left itself.
 *
 * The outcome comes from the stored wait when WaitService answers (matched by
 * the message it was delivered as), else from the body's first words — so it
 * reads right on a server that does not serve WaitService. A body this page
 * cannot place still shows, as "Wait result". The full body is one click away.
 */

import { memo, useMemo, useState } from "react";
import { AlertTriangle, CheckCircle2, ChevronRight, CircleSlash, Hourglass, TimerOff, XCircle } from "lucide-react";

import { ContentBlockType } from "@/gen/reliant/v1/chat_pb";
import type { Message } from "@/api/client";
import { useChatWaits } from "@/hooks/wait-queries";
import { cn } from "@/lib/utils";
import {
  degradedCopy,
  resumeNoteFromBody,
  waitResultStatusFromBody,
  waitResultSummary,
  type WaitResultStatus,
  type WaitView,
} from "@/lib/waits";

function textOf(message: Message): string {
  return (message.contentBlocks || [])
    .filter((block) => block.type === ContentBlockType.TEXT)
    .map((block) => block.content || "")
    .join("")
    .trim();
}

const HEADINGS: Record<WaitResultStatus, string> = {
  met: "Wait resolved",
  timed_out: "Wait timed out",
  failed: "Wait could not be checked",
  cancelled: "Wait cancelled",
  unknown: "Wait result",
};

/** The outcome, from the stored wait when there is one, else from the body. */
export function waitResultStatus(wait: WaitView | undefined, body: string): WaitResultStatus {
  if (wait) {
    if (wait.phase === "cancelled") return "cancelled";
    const outcome = wait.outcome ?? (wait.phase === "met" || wait.phase === "timed_out" || wait.phase === "failed" ? wait.phase : undefined);
    if (outcome) return outcome;
  }
  return waitResultStatusFromBody(body);
}

function StatusIcon({ status }: { status: WaitResultStatus }) {
  const cls = "size-4 shrink-0";
  switch (status) {
    case "met":
      return <CheckCircle2 className={cn(cls, "text-success-ink")} aria-hidden />;
    case "timed_out":
      return <TimerOff className={cls} aria-hidden />;
    case "failed":
      return <XCircle className={cn(cls, "text-destructive-ink")} aria-hidden />;
    case "cancelled":
      return <CircleSlash className={cls} aria-hidden />;
    default:
      return <Hourglass className={cls} aria-hidden />;
  }
}

interface WaitResultNoticeProps {
  message: Message;
  chatId?: string | null;
}

export const WaitResultNotice = memo(function WaitResultNotice({ message, chatId }: WaitResultNoticeProps) {
  const body = useMemo(() => textOf(message), [message]);
  const { waits } = useChatWaits(chatId ?? undefined);
  const wait = waits.find((w) => w.deliveredMessageId === message.id);
  const status = waitResultStatus(wait, body);
  const summary = waitResultSummary(body) || message.sender?.subject || wait?.title || "";
  const note = wait?.resumeNote || resumeNoteFromBody(body);
  // A timed-out wait whose checks had stopped: the timeout may not mean the
  // condition never held.
  const degraded = status === "timed_out" && wait?.degraded ? degradedCopy(wait.degraded) : "";
  const [expanded, setExpanded] = useState(false);

  return (
    <div data-testid="wait-result-notice" data-status={status} className="message-content w-full min-w-0">
      <div className="min-w-0 text-muted-foreground">
        <button
          type="button"
          onClick={() => setExpanded((value) => !value)}
          className="flex min-h-7 w-full min-w-0 items-center gap-2 rounded-md text-left text-ui transition-colors hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring touch:min-h-[44px]"
          aria-expanded={expanded}
          title={expanded ? "Hide the result" : "Show the result"}
        >
          <StatusIcon status={status} />
          <span className="shrink-0 font-medium text-foreground" data-testid="wait-result-heading">
            {HEADINGS[status]}
          </span>
          {summary && (
            <span className="min-w-0 truncate" data-testid="wait-result-summary">
              · {summary}
            </span>
          )}
          <ChevronRight
            className={cn("size-3.5 shrink-0 opacity-70 transition-transform", expanded && "rotate-90")}
            aria-hidden
          />
        </button>
        {note && (
          <p className="ml-6 min-w-0 break-words text-ui" data-testid="wait-result-note">
            <span className="text-foreground/80">Resuming with the agent&apos;s note: </span>
            {note}
          </p>
        )}
        {degraded && (
          <p className="ml-6 mt-0.5 flex items-center gap-1.5 text-ui text-warning-ink" data-testid="wait-result-degraded">
            <AlertTriangle className="h-3.5 w-3.5 shrink-0" aria-hidden />
            Checks had stopped before the deadline. {degraded}.
          </p>
        )}
        {expanded && body && (
          <div
            data-testid="wait-result-body"
            className="mb-3 ml-2 mt-1 min-w-0 whitespace-pre-wrap break-words border-l border-border-subtle pl-4 text-ui"
          >
            {body}
          </div>
        )}
      </div>
    </div>
  );
});
